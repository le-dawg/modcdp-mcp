package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMcpServerLifecycle(t *testing.T) {
	// 1. Setup mock broker socket
	testSockPath := fmt.Sprintf("/tmp/modcdp-test-mcpserver-%d.sock", time.Now().UnixNano())
	ln, err := net.Listen("unix", testSockPath)
	if err != nil {
		t.Fatalf("failed to listen on mock broker socket: %v", err)
	}
	defer ln.Close()

	// Mock broker responder
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				reader := bufio.NewReader(c)
				for {
					line, err := reader.ReadBytes('\n')
					line = bytes.TrimSpace(line)
					if len(line) == 0 {
						if err != nil {
							break
						}
						continue
					}
					var req map[string]interface{}
					_ = json.Unmarshal(line, &req)

					method, _ := req["method"].(string)
					var resp map[string]interface{}

					if method == "Mod.getActiveTab" {
						resp = map[string]interface{}{
							"result": map[string]interface{}{
								"id":       42,
								"title":    "Active Tab 42",
								"url":      "https://test.local",
								"windowId": 1,
								"active":   true,
							},
						}
					} else if method == "Mod.evaluate" {
						params, _ := req["params"].(map[string]interface{})
						expr, _ := params["expression"].(string)
						if strings.Contains(expr, "captureVisibleTab") {
							resp = map[string]interface{}{
								"result": map[string]interface{}{
									"format":  "png",
									"dataUrl": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
								},
							}
						} else {
							resp = map[string]interface{}{
								"result": "evaluated-ok",
							}
						}
					} else {
						resp = map[string]interface{}{
							"error": map[string]interface{}{
								"message": "unsupported method",
							},
						}
					}

					respBytes, _ := json.Marshal(resp)
					_, _ = c.Write(append(respBytes, '\n'))
				}
			}(conn)
		}
	}()

	// 2. Setup stdio pipes for MCP server
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()

	serverDone := make(chan error, 1)
	go func() {
		serverDone <- RunMcpServer(inReader, outWriter, testSockPath)
	}()

	clientReader := bufio.NewReader(outReader)

	sendRpc := func(req map[string]interface{}) map[string]interface{} {
		b, _ := json.Marshal(req)
		_, _ = inWriter.Write(append(b, '\n'))

		line, err := clientReader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("failed to read response: %v", err)
		}

		var res map[string]interface{}
		if err := json.Unmarshal(line, &res); err != nil {
			t.Fatalf("failed to unmarshal rpc response: %v", err)
		}
		return res
	}

	// 3. Test initialize
	initResp := sendRpc(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]interface{}{
			"protocolVersion": "2024-11-05",
		},
	})
	resMap, ok := initResp["result"].(map[string]interface{})
	if !ok || resMap["protocolVersion"] != "2024-11-05" {
		t.Errorf("unexpected initialize response: %v", initResp)
	}

	// 4. Test notification (initialized)
	notif := map[string]interface{}{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}
	notifBytes, _ := json.Marshal(notif)
	_, _ = inWriter.Write(append(notifBytes, '\n'))

	// 5. Test tools/list
	listResp := sendRpc(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	toolsList, ok := listResp["result"].(map[string]interface{})["tools"].([]interface{})
	if !ok || len(toolsList) != 6 {
		t.Errorf("expected 6 tools, got: %v", listResp)
	}

	// 6. Test tools/call: get_active_tab
	callResp := sendRpc(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      "get_active_tab",
			"arguments": map[string]interface{}{"browser": "main"},
		},
	})
	callContent := callResp["result"].(map[string]interface{})["content"].([]interface{})
	if len(callContent) != 1 || callContent[0].(map[string]interface{})["type"] != "text" {
		t.Fatalf("unexpected call response: %v", callResp)
	}
	var tabInfo map[string]interface{}
	_ = json.Unmarshal([]byte(callContent[0].(map[string]interface{})["text"].(string)), &tabInfo)
	if tabInfo["title"] != "Active Tab 42" {
		t.Errorf("expected title 'Active Tab 42', got %v", tabInfo["title"])
	}

	// 7. Test tools/call: capture_active_tab_screenshot (image response)
	shotResp := sendRpc(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      "capture_active_tab_screenshot",
			"arguments": map[string]interface{}{"format": "png"},
		},
	})
	shotContent := shotResp["result"].(map[string]interface{})["content"].([]interface{})
	if shotContent[0].(map[string]interface{})["type"] != "image" {
		t.Errorf("expected image content type, got %v", shotContent)
	}
	if shotContent[0].(map[string]interface{})["mimeType"] != "image/png" {
		t.Errorf("expected mimeType image/png, got %v", shotContent[0].(map[string]interface{})["mimeType"])
	}

	// 8. Close input to test graceful exit
	_ = inWriter.Close()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Errorf("server exited with error: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Errorf("timed out waiting for server to exit on stdin EOF")
	}
}

func TestMcpServerConcurrentRequests(t *testing.T) {
	testSockPath := fmt.Sprintf("/tmp/modcdp-test-mcpload-%d.sock", time.Now().UnixNano())
	ln, err := net.Listen("unix", testSockPath)
	if err != nil {
		t.Fatalf("failed to listen on mock broker: %v", err)
	}
	defer ln.Close()

	// Mock broker responder that echoes id
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				reader := bufio.NewReader(c)
				for {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						return
					}
					var req map[string]interface{}
					_ = json.Unmarshal(line, &req)

					resp := map[string]interface{}{
						"result": map[string]interface{}{
							"tab_id": 999,
							"method": req["method"],
						},
					}
					b, _ := json.Marshal(resp)
					_, _ = c.Write(append(b, '\n'))
				}
			}(conn)
		}
	}()

	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()

	serverDone := make(chan error, 1)
	go func() {
		serverDone <- RunMcpServer(inReader, outWriter, testSockPath)
	}()

	const numCalls = 30
	var outMu sync.Mutex
	clientReader := bufio.NewReader(outReader)

	// Send 30 requests concurrently
	var wg sync.WaitGroup
	errCh := make(chan error, numCalls)

	// Reader goroutine collecting responses by ID
	responses := make(map[int]map[string]interface{})
	var respMu sync.Mutex
	readerDone := make(chan struct{})

	go func() {
		defer close(readerDone)
		for {
			line, err := clientReader.ReadBytes('\n')
			if err != nil {
				return
			}
			var res map[string]interface{}
			if err := json.Unmarshal(line, &res); err != nil {
				continue
			}
			if idFloat, ok := res["id"].(float64); ok {
				respMu.Lock()
				responses[int(idFloat)] = res
				respMu.Unlock()
			}
		}
	}()

	for i := 1; i <= numCalls; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			req := map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      id,
				"method":  "tools/call",
				"params": map[string]interface{}{
					"name":      "get_active_tab",
					"arguments": map[string]interface{}{"browser": "main"},
				},
			}
			data, _ := json.Marshal(req)
			outMu.Lock()
			_, err := inWriter.Write(append(data, '\n'))
			outMu.Unlock()
			if err != nil {
				errCh <- err
			}
		}(i)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("failed writing request: %v", err)
	}

	// Wait up to 2 seconds for all responses to arrive
	deadline := time.Now().Add(2 * time.Second)
	for {
		respMu.Lock()
		count := len(responses)
		respMu.Unlock()
		if count >= numCalls || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	respMu.Lock()
	finalCount := len(responses)
	respMu.Unlock()

	if finalCount != numCalls {
		t.Errorf("expected %d responses, got %d", numCalls, finalCount)
	}

	_ = inWriter.Close()
	select {
	case <-serverDone:
	case <-time.After(1 * time.Second):
		t.Errorf("server did not exit cleanly on stdin EOF")
	}
	_ = outWriter.Close()
	<-readerDone
}
