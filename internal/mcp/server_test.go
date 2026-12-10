package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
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

					action, _ := req["action"].(string)
					method, _ := req["method"].(string)
					var resp map[string]interface{}

					if action == "list_profiles" {
						resp = map[string]interface{}{
							"profiles": []map[string]interface{}{
								{
									"slot_id":       "chrome:dabbido-everything-air",
									"profile_name":  "Dabbidō (everything AIR)",
									"email":         "fukksta69@gmail.com",
									"browser_brand": "chrome",
									"state":         "READY",
								},
							},
						}
					} else if method == "Mod.getActiveTab" {
						resp = map[string]interface{}{
							"resolved_slot_id": "chrome:dabbido-everything-air",
							"result": map[string]interface{}{
								"id":       42,
								"title":    "Active Tab 42",
								"url":      "https://test.local",
								"windowId": 1,
								"active":   true,
							},
						}
					} else if method == "Mod.captureActiveTabScreenshot" {
						resp = map[string]interface{}{
							"resolved_slot_id": "chrome:dabbido-everything-air",
							"result": map[string]interface{}{
								"format":  "png",
								"dataUrl": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
							},
						}
					} else if method == "Mod.focusTab" {
						// Simulate legacy extension without Mod.focusTab to test FallbackExpression slot pinning!
						resp = map[string]interface{}{
							"resolved_slot_id": "chrome:pinned-slot-id",
							"error": map[string]interface{}{
								"code":    -32601,
								"message": "Unknown method Mod.focusTab",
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
								"result": map[string]interface{}{
									"evaluated":      "ok",
									"pinned_browser": req["browser"],
								},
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
	if !ok || len(toolsList) != 12 {
		t.Errorf("expected 12 tools, got: %v", listResp)
	}

	// 5b. Test tools/call: list_profiles
	profResp := sendRpc(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      25,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      "list_profiles",
			"arguments": map[string]interface{}{},
		},
	})
	profContent := profResp["result"].(map[string]interface{})["content"].([]interface{})
	if !strings.Contains(profContent[0].(map[string]interface{})["text"].(string), "chrome:dabbido-everything-air") {
		t.Errorf("expected list_profiles to include chrome:dabbido-everything-air, got: %v", profResp)
	}

	// 5c. Test fallback slot pinning on focus_tab
	focusResp := sendRpc(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      26,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      "focus_tab",
			"arguments": map[string]interface{}{"tab_id": 42, "profile": "Dabbido AIR"},
		},
	})
	focusContent := focusResp["result"].(map[string]interface{})["content"].([]interface{})
	if !strings.Contains(focusContent[0].(map[string]interface{})["text"].(string), "chrome:pinned-slot-id") {
		t.Errorf("expected FallbackExpression to be pinned to resolved_slot_id 'chrome:pinned-slot-id', got: %v", focusResp)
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

func TestMcpServerFallbackGuardsAndJsonFormatting(t *testing.T) {
	testSockPath := fmt.Sprintf("/tmp/modcdp-test-mcpfb-%d.sock", time.Now().UnixNano())
	t.Cleanup(func() { _ = os.Remove(testSockPath) })

	ln, err := net.Listen("unix", testSockPath)
	if err != nil {
		t.Fatalf("failed to listen on mock broker: %v", err)
	}
	defer ln.Close()

	var mu sync.Mutex
	fallbackCalls := 0
	var lastFallbackBrowser string
	var lastRequest map[string]interface{}
	var nextPrimaryResp map[string]interface{}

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
							return
						}
						continue
					}
					var req map[string]interface{}
					_ = json.Unmarshal(line, &req)
					method, _ := req["method"].(string)

					var resp map[string]interface{}
					if method == "Mod.evaluate" {
						mu.Lock()
						fallbackCalls++
						lastFallbackBrowser, _ = req["browser"].(string)
						mu.Unlock()
						resp = map[string]interface{}{
							"result": map[string]interface{}{"fallback": true, "browser": req["browser"]},
						}
					} else {
						mu.Lock()
						lastRequest = req
						resp = nextPrimaryResp
						mu.Unlock()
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

	clientReader := bufio.NewReader(outReader)
	sendCall := func(id int, tool string, args map[string]interface{}) map[string]interface{} {
		req := map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name":      tool,
				"arguments": args,
			},
		}
		b, _ := json.Marshal(req)
		_, _ = inWriter.Write(append(b, '\n'))
		line, err := clientReader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("failed reading response: %v", err)
		}
		var res map[string]interface{}
		if err := json.Unmarshal(line, &res); err != nil {
			t.Fatalf("failed unmarshaling response: %v", err)
		}
		return res
	}

	// Non-fallback error codes (broker profile/availability/timeout + extension runtime error)
	noFallbackCases := []struct {
		name           string
		resp           map[string]interface{}
		expectTextPart string
	}{
		{
			name: "AMBIGUOUS_PROFILE",
			resp: map[string]interface{}{
				"error": map[string]interface{}{
					"code":    "AMBIGUOUS_PROFILE",
					"message": "AMBIGUOUS_PROFILE: query \"any\" matched 2 profiles",
				},
			},
			expectTextPart: "AMBIGUOUS_PROFILE",
		},
		{
			name: "PROFILE_NOT_FOUND",
			resp: map[string]interface{}{
				"error": map[string]interface{}{
					"code":    "PROFILE_NOT_FOUND",
					"message": "PROFILE_NOT_FOUND: no connected profile matched \"nope\"",
				},
			},
			expectTextPart: "PROFILE_NOT_FOUND",
		},
		{
			name: "BROWSER_UNAVAILABLE",
			resp: map[string]interface{}{
				"error": map[string]interface{}{
					"code":    "BROWSER_UNAVAILABLE",
					"message": "BROWSER_UNAVAILABLE: No browser extension is connected",
				},
			},
			expectTextPart: "BROWSER_UNAVAILABLE",
		},
		{
			name: "EVAL_TIMEOUT",
			resp: map[string]interface{}{
				"resolved_slot_id": "chrome:air",
				"error": map[string]interface{}{
					"code":    "EVAL_TIMEOUT",
					"message": "Command 'Mod.focusTab' timed out after 10000ms",
				},
			},
			expectTextPart: "EVAL_TIMEOUT",
		},
		{
			name: "RuntimeErrorNoTab",
			resp: map[string]interface{}{
				"resolved_slot_id": "chrome:air",
				"error": map[string]interface{}{
					"code":    float64(-32000),
					"message": "No tab with id: 999",
				},
			},
			expectTextPart: "No tab with id: 999",
		},
	}

	for i, tc := range noFallbackCases {
		mu.Lock()
		fallbackCalls = 0
		nextPrimaryResp = tc.resp
		mu.Unlock()

		res := sendCall(100+i, "focus_tab", map[string]interface{}{"tab_id": 999, "profile": "air"})
		resultMap := res["result"].(map[string]interface{})
		if resultMap["isError"] != true {
			t.Fatalf("%s: expected isError=true, got %+v", tc.name, res)
		}
		text := resultMap["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if !strings.Contains(text, tc.expectTextPart) {
			t.Errorf("%s: expected %q in error text, got %q", tc.name, tc.expectTextPart, text)
		}
		mu.Lock()
		calls := fallbackCalls
		mu.Unlock()
		if calls != 0 {
			t.Errorf("%s: fallback Mod.evaluate must NOT run, got %d calls", tc.name, calls)
		}
	}

	// Extension -32601 with empty resolved_slot_id falls back to cmd.Browser
	mu.Lock()
	fallbackCalls = 0
	lastFallbackBrowser = ""
	nextPrimaryResp = map[string]interface{}{
		"error": map[string]interface{}{
			"code":    float64(-32601),
			"message": "Unknown method Mod.focusTab",
		},
	}
	mu.Unlock()

	fbRes := sendCall(200, "focus_tab", map[string]interface{}{"tab_id": 42, "profile": "Dabbido AIR"})
	fbResultMap := fbRes["result"].(map[string]interface{})
	if fbResultMap["isError"] == true {
		t.Fatalf("expected fallback to succeed, got error: %+v", fbRes)
	}
	mu.Lock()
	if fallbackCalls != 1 || lastFallbackBrowser != "Dabbido AIR" {
		t.Errorf("expected 1 fallback call pinned to cmd.Browser='Dabbido AIR', got calls=%d browser=%q", fallbackCalls, lastFallbackBrowser)
	}
	mu.Unlock()

	// eval_in_tab returns clean formatted JSON
	mu.Lock()
	nextPrimaryResp = map[string]interface{}{
		"resolved_slot_id": "chrome:air",
		"result": map[string]interface{}{
			"result": "Example Title",
		},
	}
	mu.Unlock()
	evalRes := sendCall(201, "eval_in_tab", map[string]interface{}{"tab_id": 42, "expression": "document.title", "profile": "air"})
	evalText := evalRes["result"].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	var evalDecoded map[string]interface{}
	if err := json.Unmarshal([]byte(evalText), &evalDecoded); err != nil || evalDecoded["result"] != "Example Title" {
		t.Errorf("expected clean formatted JSON from eval_in_tab, got %q (err=%v)", evalText, err)
	}

	// navigate_tab forwards buffered timeoutMs to brokerReq
	navRes := sendCall(202, "navigate_tab", map[string]interface{}{"tab_id": 42, "url": "https://example.org", "profile": "air"})
	if navRes["result"].(map[string]interface{})["isError"] == true {
		t.Fatalf("navigate_tab unexpected error: %+v", navRes)
	}
	mu.Lock()
	forwardedTimeout := lastRequest["timeoutMs"]
	mu.Unlock()
	if forwardedTimeout != float64(17000) {
		t.Errorf("expected forwarded timeoutMs=17000 on navigate_tab, got %#v", forwardedTimeout)
	}

	_ = inWriter.Close()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Errorf("server exited with error: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Errorf("server did not exit cleanly")
	}
	_ = outWriter.Close()
}
