package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

type JsonRpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

var imageRegex = regexp.MustCompile(`^data:([^;]+);base64,(.+)$`)

var nonFallbackErrorCodes = map[string]bool{
	"AMBIGUOUS_PROFILE":   true,
	"PROFILE_NOT_FOUND":   true,
	"BROWSER_UNAVAILABLE": true,
	"BROWSER_CONNECTING":  true,
	"SESSION_STALE":       true,
	"EVAL_TIMEOUT":        true,
}

func SendToBroker(sockPath string, req map[string]interface{}, retries int) (map[string]interface{}, error) {
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		if retries > 0 {
			// Auto-spawn broker in background
			exe, exeErr := os.Executable()
			if exeErr == nil {
				// Don't auto-spawn if running inside a test binary
				if !strings.HasSuffix(exe, ".test") {
					cmd := exec.Command(exe, "broker", "--socket-path="+sockPath)
					cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
					cmd.Stdin = nil
					cmd.Stdout = nil
					cmd.Stderr = nil
					_ = cmd.Start()
				}

				// Wait up to 2000ms for broker socket to be available
				for i := 0; i < 40; i++ {
					time.Sleep(50 * time.Millisecond)
					testConn, dialErr := net.Dial("unix", sockPath)
					if dialErr == nil {
						testConn.Close()
						break
					}
				}

				return SendToBroker(sockPath, req, retries-1)
			}
		}
		return nil, err
	}
	defer conn.Close()

	deadline := 30 * time.Second
	if rawTimeout, ok := req["timeoutMs"]; ok && rawTimeout != nil {
		if tm, err := parseNumber(rawTimeout); err == nil && tm > 0 {
			needed := time.Duration(tm)*time.Millisecond + 5*time.Second
			if needed > deadline {
				deadline = needed
			}
		}
	}
	_ = conn.SetDeadline(time.Now().Add(deadline))

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(reqBytes, '\n')); err != nil {
		return nil, err
	}

	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			if err != nil {
				return nil, err
			}
			continue
		}

		var resp map[string]interface{}
		if err := json.Unmarshal(line, &resp); err != nil {
			return nil, err
		}
		return resp, nil
	}
}

func formatResult(v interface{}) string {
	if v == nil {
		return "null"
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func buildToolSuccessPayload(result interface{}) map[string]interface{} {
	if resMap, ok := result.(map[string]interface{}); ok && resMap != nil {
		if dataURL, ok := resMap["dataUrl"].(string); ok {
			if matches := imageRegex.FindStringSubmatch(dataURL); matches != nil {
				return map[string]interface{}{
					"content": []map[string]interface{}{
						{
							"type":     "image",
							"mimeType": matches[1],
							"data":     matches[2],
						},
					},
				}
			}
		}
	}
	return map[string]interface{}{
		"content": []map[string]interface{}{
			{
				"type": "text",
				"text": formatResult(result),
			},
		},
	}
}

func shouldTryFallback(errVal interface{}) bool {
	errMap, ok := errVal.(map[string]interface{})
	if !ok || errMap == nil {
		return false
	}
	if codeStr, ok := errMap["code"].(string); ok && nonFallbackErrorCodes[codeStr] {
		return false
	}
	msg, _ := errMap["message"].(string)
	for code := range nonFallbackErrorCodes {
		if strings.HasPrefix(msg, code) {
			return false
		}
	}
	if codeNum, err := parseNumber(errMap["code"]); err == nil && codeNum == -32601 {
		return true
	}
	lowerMsg := strings.ToLower(msg)
	return strings.Contains(lowerMsg, "unknown method") ||
		strings.Contains(lowerMsg, "method not found") ||
		strings.Contains(lowerMsg, "no service-worker command registered") ||
		strings.Contains(lowerMsg, "unsupported")
}

func formatBrokerError(errVal interface{}) string {
	errMap, ok := errVal.(map[string]interface{})
	if !ok {
		return fmt.Sprintf("%v", errVal)
	}
	msgStr, hasMsg := errMap["message"].(string)
	if !hasMsg {
		raw, _ := json.Marshal(errMap)
		return string(raw)
	}
	if codeStr, ok := errMap["code"].(string); ok && codeStr != "" && !strings.Contains(msgStr, codeStr) {
		return fmt.Sprintf("%s: %s", codeStr, msgStr)
	}
	return msgStr
}

func RunMcpServer(in io.Reader, out io.Writer, sockPath string) error {
	reader := bufio.NewReader(in)
	writer := bufio.NewWriter(out)
	var writeMu sync.Mutex
	var wg sync.WaitGroup

	sendResponse := func(id json.RawMessage, result interface{}) {
		resp := map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      id,
			"result":  result,
		}
		b, _ := json.Marshal(resp)
		writeMu.Lock()
		_, _ = writer.Write(append(b, '\n'))
		_ = writer.Flush()
		writeMu.Unlock()
	}

	sendError := func(id json.RawMessage, code int, message string, data interface{}) {
		errObj := map[string]interface{}{
			"code":    code,
			"message": message,
		}
		if data != nil {
			errObj["data"] = data
		}
		resp := map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   errObj,
		}
		b, _ := json.Marshal(resp)
		writeMu.Lock()
		_, _ = writer.Write(append(b, '\n'))
		_ = writer.Flush()
		writeMu.Unlock()
	}

	handleRequest := func(req JsonRpcRequest) {
		defer wg.Done()

		switch req.Method {
		case "initialize":
			sendResponse(req.ID, map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]interface{}{
					"tools": map[string]interface{}{},
				},
				"serverInfo": map[string]interface{}{
					"name":    "modcdp-mcp",
					"version": "0.2.0",
				},
			})

		case "tools/list":
			sendResponse(req.ID, map[string]interface{}{
				"tools": Tools,
			})

		case "tools/call":
			var callParams struct {
				Name      string                 `json:"name"`
				Arguments map[string]interface{} `json:"arguments"`
			}
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params, &callParams)
			}
			if callParams.Arguments == nil {
				callParams.Arguments = make(map[string]interface{})
			}

			cmd, err := BuildCommandForTool(callParams.Name, callParams.Arguments)
			if err != nil {
				sendError(req.ID, -32601, fmt.Sprintf("Tool error: %s", err.Error()), nil)
				return
			}

			var brokerReq map[string]interface{}
			if cmd.Action == "list_profiles" {
				brokerReq = map[string]interface{}{
					"action": "list_profiles",
				}
			} else {
				brokerReq = map[string]interface{}{
					"action":  "send",
					"browser": cmd.Browser,
					"method":  cmd.Method,
					"params":  cmd.Params,
				}
				if cmd.TimeoutMs > 0 {
					brokerReq["timeoutMs"] = cmd.TimeoutMs
				}
			}

			brokerRes, err := SendToBroker(sockPath, brokerReq, 2)
			if err != nil {
				sendResponse(req.ID, map[string]interface{}{
					"isError": true,
					"content": []map[string]interface{}{
						{
							"type": "text",
							"text": fmt.Sprintf("Execution failed: %s", err.Error()),
						},
					},
				})
				return
			}

			// Check if broker returned an error
			if errVal, exists := brokerRes["error"]; exists && errVal != nil {
				// Execute FallbackExpression only for missing/unsupported extension methods, pinned to resolved_slot_id.
				if cmd.FallbackExpression != "" && shouldTryFallback(errVal) {
					resolvedSlot, _ := brokerRes["resolved_slot_id"].(string)
					fallbackTarget := strings.TrimSpace(resolvedSlot)
					if fallbackTarget == "" {
						fallbackTarget = cmd.Browser
					}
					fallbackReq := map[string]interface{}{
						"action":  "send",
						"browser": fallbackTarget,
						"method":  "Mod.evaluate",
						"params": map[string]interface{}{
							"expression": cmd.FallbackExpression,
						},
					}
					fallbackRes, fbErr := SendToBroker(sockPath, fallbackReq, 1)
					if fbErr == nil && fallbackRes["error"] == nil {
						sendResponse(req.ID, buildToolSuccessPayload(fallbackRes["result"]))
						return
					}
				}

				sendResponse(req.ID, map[string]interface{}{
					"isError": true,
					"content": []map[string]interface{}{
						{
							"type": "text",
							"text": fmt.Sprintf("Broker error: %s", formatBrokerError(errVal)),
						},
					},
				})
				return
			}

			if cmd.Action == "list_profiles" {
				payload := interface{}(brokerRes)
				if _, hasProfiles := brokerRes["profiles"]; !hasProfiles {
					if resVal, hasRes := brokerRes["result"]; hasRes && resVal != nil {
						payload = resVal
					}
				}
				sendResponse(req.ID, buildToolSuccessPayload(payload))
				return
			}

			sendResponse(req.ID, buildToolSuccessPayload(brokerRes["result"]))

		default:
			sendError(req.ID, -32601, fmt.Sprintf("Method not found: %s", req.Method), nil)
		}
	}

	for {
		line, readErr := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var req JsonRpcRequest
			if err := json.Unmarshal(line, &req); err != nil {
				sendError(nil, -32700, "Parse error", nil)
				if readErr != nil {
					break
				}
				continue
			}

			// Handle notifications (no ID or null ID)
			if len(req.ID) == 0 || string(req.ID) == "null" {
				if req.Method == "notifications/initialized" {
					// initialized notification
				}
				if readErr != nil {
					break
				}
				continue
			}

			wg.Add(1)
			go handleRequest(req)
		}

		if readErr != nil {
			break
		}
	}

	wg.Wait()
	return nil
}
