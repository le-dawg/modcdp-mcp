package broker_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/dawgctor/modcdp-mcp/internal/broker"
)

func freeSock(t *testing.T) string {
	t.Helper()
	// macOS Unix socket paths are limited to 104 characters; t.TempDir() is too long.
	p := "/tmp/modcdp-test-" + strconv.FormatInt(time.Now().UnixNano()%100000, 10) + ".sock"
	t.Cleanup(func() { os.Remove(p) })
	return p
}

func startBroker(t *testing.T, mainPort, devPort int, sockPath string) *broker.Broker {
	t.Helper()
	b := broker.New(broker.Config{
		MainPort:   mainPort,
		DevPort:    devPort,
		SocketPath: sockPath,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	t.Cleanup(b.Stop)
	if err := b.Start(ctx); err != nil {
		t.Fatalf("broker.Start: %v", err)
	}
	time.Sleep(60 * time.Millisecond)
	return b
}

func ipcStatus(t *testing.T, sockPath string) map[string]interface{} {
	t.Helper()
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("ipc dial: %v", err)
	}
	defer conn.Close()
	req, _ := json.Marshal(map[string]interface{}{"action": "status"})
	conn.Write(append(req, '\n'))
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 4096)
	n, _ := conn.Read(buf)
	var resp map[string]interface{}
	json.Unmarshal(buf[:n], &resp)
	return resp
}

// Each test uses a distinct port range to avoid conflicts.

func TestDispatchBrowserUnavailableViaStatus(t *testing.T) {
	sock := freeSock(t)
	b := startBroker(t, 29392, 29393, sock)
	_ = b

	resp := ipcStatus(t, sock)
	mainMap, ok := resp["main"].(map[string]interface{})
	if !ok {
		t.Fatalf("status response missing 'main': %v", resp)
	}
	mainState := mainMap["state"].(string)
	if mainState != "DISCONNECTED" {
		t.Fatalf("expected DISCONNECTED, got %s", mainState)
	}
	devMap := resp["dev"].(map[string]interface{})
	devState := devMap["state"].(string)
	if devState != "DISCONNECTED" {
		t.Fatalf("expected DISCONNECTED for dev, got %s", devState)
	}
}

func TestOrphanSocketCleanup(t *testing.T) {
	sockPath := "/tmp/modcdp-orphan-" + strconv.FormatInt(time.Now().UnixNano()%100000, 10) + ".sock"
	t.Cleanup(func() { os.Remove(sockPath) })

	// Create a stale socket file by binding and immediately closing
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	l.Close() // leaves dead socket file on disk

	b := broker.New(broker.Config{
		MainPort:   29492,
		DevPort:    29493,
		SocketPath: sockPath,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer b.Stop()

	if err := b.Start(ctx); err != nil {
		t.Fatalf("Start failed on orphan socket: %v", err)
	}
	// Verify broker is listening on the socket
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("broker socket not accessible after orphan cleanup: %v", err)
	}
	conn.Close()
}

func TestBrokerStopCleansSocket(t *testing.T) {
	sockPath := "/tmp/modcdp-clean-" + strconv.FormatInt(time.Now().UnixNano()%100000, 10) + ".sock"
	t.Cleanup(func() { os.Remove(sockPath) })

	b := broker.New(broker.Config{
		MainPort:   29592,
		DevPort:    29593,
		SocketPath: sockPath,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	b.Stop()

	// After Stop, connecting to the socket should fail
	if conn, err := net.Dial("unix", sockPath); err == nil {
		conn.Close()
		t.Fatal("expected socket to be removed after Stop, but connection succeeded")
	}
}

func TestDuplicateInstanceRejected(t *testing.T) {
	sockPath := "/tmp/modcdp-dup-" + strconv.FormatInt(time.Now().UnixNano()%100000, 10) + ".sock"
	t.Cleanup(func() { os.Remove(sockPath) })

	// Start first broker
	b1 := broker.New(broker.Config{MainPort: 29692, DevPort: 29693, SocketPath: sockPath})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer b1.Stop()
	if err := b1.Start(ctx); err != nil {
		t.Fatalf("first broker Start: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	// Attempt to start a second broker on same socket — must fail
	b2 := broker.New(broker.Config{MainPort: 29792, DevPort: 29793, SocketPath: sockPath})
	if err := b2.Start(ctx); err == nil {
		b2.Stop()
		t.Fatal("expected second broker to fail due to duplicate socket, but it succeeded")
	}
}

func TestSocketPathAccessor(t *testing.T) {
	sockPath := t.TempDir() + "/accessor.sock"
	b := broker.New(broker.Config{MainPort: 29892, DevPort: 29893, SocketPath: sockPath})
	if b.SocketPath() != sockPath {
		t.Fatalf("SocketPath() = %q, want %q", b.SocketPath(), sockPath)
	}
	_ = strconv.Itoa(29892) // ensure strconv import used
}

func TestBrokerRFC6455PingPong(t *testing.T) {
	sock := freeSock(t)
	b := broker.New(broker.Config{
		MainPort:          29882,
		DevPort:           29883,
		SocketPath:        sock,
		HeartbeatInterval: 200 * time.Millisecond,
		HeartbeatEvictAge: 2 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	t.Cleanup(b.Stop)
	if err := b.Start(ctx); err != nil {
		t.Fatalf("broker.Start: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	wsURL := "ws://127.0.0.1:29882"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()

	// Channel to signal received ping from broker
	pingReceived := make(chan string, 10)
	conn.SetPingHandler(func(appData string) error {
		pingReceived <- appData
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
	})

	// Read messages in background so SetPingHandler is executed
	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	// Perform hello handshake
	hello := map[string]interface{}{
		"type":              "modcdp.reverse.hello",
		"browser_tag":       "main",
		"instance_id":       "uuid-ping-pong-test",
		"extension_version": "0.2.0",
		"session_nonce":     time.Now().UnixNano(),
	}
	if err := conn.WriteJSON(hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	// Verify status is READY
	resp := ipcStatus(t, sock)
	mainMap := resp["main"].(map[string]interface{})
	if mainMap["state"] != "READY" {
		t.Fatalf("expected state READY, got %v", mainMap["state"])
	}

	// Wait up to 2s for broker's ticker ping
	select {
	case tag := <-pingReceived:
		if tag != "main" {
			t.Fatalf("expected ping payload 'main', got %q", tag)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RFC 6455 ping from broker")
	}

	// Verify status remains READY
	respAfter := ipcStatus(t, sock)
	mainMapAfter := respAfter["main"].(map[string]interface{})
	if mainMapAfter["state"] != "READY" {
		t.Fatalf("expected state READY after ping/pong, got %v", mainMapAfter["state"])
	}
}

func TestBrokerOriginValidation(t *testing.T) {
	sock := freeSock(t)
	b := startBroker(t, 29872, 29873, sock)
	_ = b

	wsURL := "ws://127.0.0.1:29872"

	// 1. chrome-extension:// origin must succeed
	h1 := make(map[string][]string)
	h1["Origin"] = []string{"chrome-extension://mdedooklbnfejodmnhmkdpkaedafkehf"}
	conn1, _, err1 := websocket.DefaultDialer.Dial(wsURL, h1)
	if err1 != nil {
		t.Fatalf("expected chrome-extension origin to succeed, got %v", err1)
	}
	conn1.Close()

	// 2. Untrusted website origin must fail (HTTP 403 Forbidden)
	h2 := make(map[string][]string)
	h2["Origin"] = []string{"https://malicious-website.com"}
	_, resp2, err2 := websocket.DefaultDialer.Dial(wsURL, h2)
	if err2 == nil {
		t.Fatal("expected untrusted origin to be rejected, but connection succeeded")
	}
	if resp2 != nil && resp2.StatusCode != 403 {
		t.Fatalf("expected HTTP 403 Forbidden, got %d", resp2.StatusCode)
	}

	// 3. Domain suffix spoofing (e.g. http://127.0.0.1.evil.com) must be rejected
	h3 := make(map[string][]string)
	h3["Origin"] = []string{"http://127.0.0.1.evil.com"}
	_, resp3, err3 := websocket.DefaultDialer.Dial(wsURL, h3)
	if err3 == nil {
		t.Fatal("expected suffix-spoofed 127.0.0.1 origin to be rejected, but connection succeeded")
	}
	if resp3 != nil && resp3.StatusCode != 403 {
		t.Fatalf("expected HTTP 403 Forbidden for suffix spoofing, got %d", resp3.StatusCode)
	}

	// 4. Domain suffix spoofing (e.g. http://localhost.attacker.com) must be rejected
	h4 := make(map[string][]string)
	h4["Origin"] = []string{"http://localhost.attacker.com"}
	_, resp4, err4 := websocket.DefaultDialer.Dial(wsURL, h4)
	if err4 == nil {
		t.Fatal("expected suffix-spoofed localhost origin to be rejected, but connection succeeded")
	}
	if resp4 != nil && resp4.StatusCode != 403 {
		t.Fatalf("expected HTTP 403 Forbidden for suffix spoofing, got %d", resp4.StatusCode)
	}

	// 5. Unauthorized foreign extension ID (not CanonicalExtensionID) must be rejected
	h5 := make(map[string][]string)
	h5["Origin"] = []string{"chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	_, resp5, err5 := websocket.DefaultDialer.Dial(wsURL, h5)
	if err5 == nil {
		t.Fatal("expected unauthorized foreign extension origin to be rejected, but connection succeeded")
	}
	if resp5 != nil && resp5.StatusCode != 403 {
		t.Fatalf("expected HTTP 403 Forbidden for foreign extension, got %d", resp5.StatusCode)
	}
}

func ipcCall(t *testing.T, sockPath string, req map[string]interface{}) map[string]interface{} {
	t.Helper()
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("ipc dial: %v", err)
	}
	defer conn.Close()
	b, _ := json.Marshal(req)
	conn.Write(append(b, '\n'))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 65536)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("ipc read: %v", err)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(buf[:n], &resp); err != nil {
		t.Fatalf("ipc unmarshal (%s): %v", string(buf[:n]), err)
	}
	return resp
}

func TestBrokerMultiSlotConcurrencyAndDiscoveryFanOut(t *testing.T) {
	sock := freeSock(t)
	_ = startBroker(t, 29862, 29863, sock)
	wsURL := "ws://127.0.0.1:29862"

	connectProfile := func(instanceID, profileName, email string, tabs []map[string]interface{}) *websocket.Conn {
		c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial %s: %v", instanceID, err)
		}
		hello := map[string]interface{}{
			"type":          "modcdp.reverse.hello",
			"browser":       "main",
			"instance_id":   instanceID,
			"browser_brand": "chrome",
			"profile_name":  profileName,
			"email":         email,
			"session_nonce": time.Now().UnixNano(),
		}
		if err := c.WriteJSON(hello); err != nil {
			t.Fatalf("hello %s: %v", instanceID, err)
		}
		go func() {
			for {
				_, raw, err := c.ReadMessage()
				if err != nil {
					return
				}
				var msg map[string]interface{}
				if err := json.Unmarshal(raw, &msg); err != nil {
					continue
				}
				id, hasID := msg["id"]
				if !hasID {
					continue
				}
				method, _ := msg["method"].(string)
				switch method {
				case "Mod.findTabsByTitle":
					_ = c.WriteJSON(map[string]interface{}{
						"id":     id,
						"result": tabs,
					})
				case "Mod.getActiveTab":
					if len(tabs) > 0 {
						_ = c.WriteJSON(map[string]interface{}{
							"id":     id,
							"result": tabs[0],
						})
					}
				case "Mod.focusTab":
					_ = c.WriteJSON(map[string]interface{}{
						"id":     id,
						"result": map[string]interface{}{"focused": true, "instance": instanceID},
					})
				}
			}
		}()
		return c
	}

	c1 := connectProfile("uuid-air-1", "Dabbidō (everything AIR)", "fukksta69@gmail.com", []map[string]interface{}{
		{"id": 101, "title": "TradingView BTCUSDT", "url": "https://tradingview.com"},
	})
	defer c1.Close()

	c2 := connectProfile("uuid-bew-2", "Bewerbungen", "fukksta69@gmail.com", []map[string]interface{}{
		{"id": 202, "title": "LinkedIn Jobs", "url": "https://linkedin.com"},
	})
	defer c2.Close()

	c3 := connectProfile("uuid-phd-3", "PHD/Career Profile", "", []map[string]interface{}{
		{"id": 303, "title": "ArXiv Paper", "url": "https://arxiv.org"},
	})
	defer c3.Close()

	time.Sleep(80 * time.Millisecond)

	// 1. list_profiles must return all 3 simultaneously connected profiles on port 29862
	listResp := ipcCall(t, sock, map[string]interface{}{"action": "list_profiles"})
	profiles, ok := listResp["profiles"].([]interface{})
	if !ok || len(profiles) != 3 {
		t.Fatalf("expected 3 connected profiles in list_profiles, got: %v", listResp)
	}

	// 2. Discovery fan-out: Mod.findTabsByTitle with browser="any" aggregates tabs from all 3 profiles
	// and stamps each tab with its owning profile metadata.
	fanOutResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "send",
		"browser": "any",
		"method":  "Mod.findTabsByTitle",
		"params":  map[string]interface{}{"title_pattern": ".*"},
	})
	tabsList, ok := fanOutResp["result"].([]interface{})
	if !ok || len(tabsList) != 3 {
		t.Fatalf("expected 3 aggregated tabs from discovery fan-out, got: %v", fanOutResp)
	}
	for _, item := range tabsList {
		tabMap, _ := item.(map[string]interface{})
		profMap, hasProf := tabMap["profile"].(map[string]interface{})
		if !hasProf || profMap["slot_id"] == "" {
			t.Fatalf("expected each fan-out tab to be stamped with profile metadata, got: %v", tabMap)
		}
	}

	// 3. Action method with browser="any" when 3 profiles are connected must fail with AMBIGUOUS_PROFILE
	ambigResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "send",
		"browser": "any",
		"method":  "Mod.focusTab",
		"params":  map[string]interface{}{"tab_id": 101},
	})
	errObj, hasErr := ambigResp["error"].(map[string]interface{})
	if !hasErr || errObj["code"] != "AMBIGUOUS_PROFILE" {
		t.Fatalf("expected AMBIGUOUS_PROFILE error on action method with browser=any, got: %v", ambigResp)
	}

	// 4. Diacritic-insensitive targeting ("Dabbido AIR") routes uniquely to c1 and returns resolved_slot_id
	focusResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "send",
		"browser": "Dabbido AIR",
		"method":  "Mod.focusTab",
		"params":  map[string]interface{}{"tab_id": 101},
	})
	if focusResp["resolved_slot_id"] != "chrome:dabbido-everything-air" {
		t.Fatalf("expected resolved_slot_id=chrome:dabbido-everything-air, got: %v", focusResp)
	}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freeTCPPort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestBrokerFindTabsByTitleObjectWrapperFanOutAndSingleSlot(t *testing.T) {
	sock := freeSock(t)
	mainPort := freeTCPPort(t)
	devPort := freeTCPPort(t)
	_ = startBroker(t, mainPort, devPort, sock)
	wsURL := "ws://127.0.0.1:" + strconv.Itoa(mainPort)

	connectWrappedTabsProfile := func(instanceID, brand, profileName, email string, respPayload interface{}) *websocket.Conn {
		c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial %s: %v", instanceID, err)
		}
		hello := map[string]interface{}{
			"type":          "modcdp.reverse.hello",
			"browser":       "main",
			"instance_id":   instanceID,
			"browser_brand": brand,
			"profile_name":  profileName,
			"email":         email,
			"session_nonce": time.Now().UnixNano(),
		}
		if err := c.WriteJSON(hello); err != nil {
			t.Fatalf("hello %s: %v", instanceID, err)
		}
		go func() {
			for {
				_, raw, err := c.ReadMessage()
				if err != nil {
					return
				}
				var msg map[string]interface{}
				if err := json.Unmarshal(raw, &msg); err != nil {
					continue
				}
				id, hasID := msg["id"]
				if !hasID {
					continue
				}
				if method, _ := msg["method"].(string); method == "Mod.findTabsByTitle" {
					_ = c.WriteJSON(map[string]interface{}{
						"id":     id,
						"result": respPayload,
					})
				}
			}
		}()
		return c
	}

	c1 := connectWrappedTabsProfile(
		"uuid-wrap-air",
		"chrome",
		"Dabbidō (everything AIR)",
		"air@test.local",
		map[string]interface{}{
			"tabs": []map[string]interface{}{
				{"id": 101, "title": "GitHub PR #1", "url": "https://github.com/1", "windowId": 1, "active": true},
				{"id": 102, "title": "GitHub PR #2", "url": "https://github.com/2", "windowId": 1, "active": false},
			},
		},
	)
	defer c1.Close()

	c2 := connectWrappedTabsProfile(
		"uuid-wrap-edge",
		"edge",
		"Work Edge",
		"work@test.local",
		map[string]interface{}{
			"tabs": []map[string]interface{}{
				{"id": 201, "title": "GitHub Edge", "url": "https://github.com/edge", "windowId": 2, "active": true},
			},
		},
	)
	defer c2.Close()

	c3 := connectWrappedTabsProfile(
		"uuid-wrap-empty",
		"chrome",
		"Empty Profile",
		"empty@test.local",
		map[string]interface{}{
			"tabs": []map[string]interface{}{},
		},
	)
	defer c3.Close()

	time.Sleep(80 * time.Millisecond)

	// 1. Multi-slot fan-out must unwrap {"tabs": [...]} from each profile into a flat array of 3 stamped tabs
	fanOutResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "send",
		"browser": "any",
		"method":  "Mod.findTabsByTitle",
		"params":  map[string]interface{}{"title_pattern": "GitHub"},
	})
	tabsList, ok := fanOutResp["result"].([]interface{})
	if !ok || len(tabsList) != 3 {
		t.Fatalf("expected 3 unwrapped tabs from multi-slot {tabs: [...]} fan-out, got: %#v", fanOutResp)
	}
	seenSlots := map[string]int{}
	for _, item := range tabsList {
		tabMap, ok := item.(map[string]interface{})
		if !ok {
			t.Fatalf("expected tab object, got %T: %#v", item, item)
		}
		if _, hasNestedTabs := tabMap["tabs"]; hasNestedTabs {
			t.Fatalf("multi-slot fan-out failed to unwrap {tabs: [...]} wrapper: %#v", tabMap)
		}
		profMap, hasProf := tabMap["profile"].(map[string]interface{})
		if !hasProf || profMap["slot_id"] == "" {
			t.Fatalf("expected stamped profile on unwrapped tab, got: %#v", tabMap)
		}
		slotID, _ := profMap["slot_id"].(string)
		seenSlots[slotID]++
	}
	if seenSlots["chrome:dabbido-everything-air"] != 2 || seenSlots["edge:work-edge"] != 1 {
		t.Fatalf("unexpected per-profile tab distribution: %#v", seenSlots)
	}

	// 2. Single-slot discovery must preserve {"tabs": [...]} shape and stamp each inner tab (not the wrapper)
	singleResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "send",
		"browser": "Dabbido AIR",
		"method":  "Mod.findTabsByTitle",
		"params":  map[string]interface{}{"title_pattern": "GitHub"},
	})
	singleResMap, ok := singleResp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected single-slot result map {tabs: [...]}, got %T: %#v", singleResp["result"], singleResp)
	}
	if _, wrapperStamped := singleResMap["profile"]; wrapperStamped {
		t.Fatalf("outer {tabs} wrapper must NOT be stamped with profile: %#v", singleResMap)
	}
	innerTabs, ok := singleResMap["tabs"].([]interface{})
	if !ok || len(innerTabs) != 2 {
		t.Fatalf("expected 2 inner tabs in single-slot {tabs: [...]}, got: %#v", singleResMap)
	}
	for _, item := range innerTabs {
		tabMap, _ := item.(map[string]interface{})
		profMap, hasProf := tabMap["profile"].(map[string]interface{})
		if !hasProf || profMap["slot_id"] != "chrome:dabbido-everything-air" {
			t.Fatalf("expected inner tab stamped with chrome:dabbido-everything-air, got: %#v", tabMap)
		}
	}
}

func TestBrokerListProfilesLastActivityExtVersionAndOpenTabStamping(t *testing.T) {
	sock := freeSock(t)
	_ = startBroker(t, 29892, 29893, sock)
	wsURL := "ws://127.0.0.1:29892"

	c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer c.Close()

	hello := map[string]interface{}{
		"type":          "modcdp.reverse.hello",
		"browser":       "main",
		"instance_id":   "uuid-extver-1",
		"browser_brand": "chrome",
		"profile_name":  "Version Check Profile",
		"email":         "ver@test.local",
		"session_nonce": time.Now().UnixNano(),
		"ext_version":   "0.2.0-remediated",
		"build_hash":    "deadbeef",
	}
	if err := c.WriteJSON(hello); err != nil {
		t.Fatalf("hello failed: %v", err)
	}

	go func() {
		for {
			_, raw, err := c.ReadMessage()
			if err != nil {
				return
			}
			var msg map[string]interface{}
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}
			if msg["method"] == "Mod.openTab" {
				_ = c.WriteJSON(map[string]interface{}{
					"id": msg["id"],
					"result": map[string]interface{}{
						"id":        777,
						"tab_id":    777,
						"windowId":  9,
						"window_id": 9,
						"title":     "New Tab",
						"url":       "https://example.org",
						"active":    true,
					},
				})
			}
		}
	}()

	time.Sleep(60 * time.Millisecond)

	// 1. list_profiles must populate ext_version (from "ext_version" hello key) and RFC3339 last_activity
	listResp := ipcCall(t, sock, map[string]interface{}{"action": "list_profiles"})
	profiles, ok := listResp["profiles"].([]interface{})
	if !ok || len(profiles) != 1 {
		t.Fatalf("expected 1 profile in list_profiles, got: %v", listResp)
	}
	prof := profiles[0].(map[string]interface{})
	if prof["ext_version"] != "0.2.0-remediated" {
		t.Fatalf("expected ext_version='0.2.0-remediated' in list_profiles, got: %#v", prof)
	}
	lastActivityStr, _ := prof["last_activity"].(string)
	if _, err := time.Parse(time.RFC3339, lastActivityStr); err != nil {
		t.Fatalf("expected RFC3339 last_activity in list_profiles, got %q (err=%v)", lastActivityStr, err)
	}

	// 2. Mod.openTab response must be stamped with owning profile metadata + tab_id/window_id
	openResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "send",
		"browser": "Version Check",
		"method":  "Mod.openTab",
		"params":  map[string]interface{}{"url": "https://example.org"},
	})
	openResult, ok := openResp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected open_tab result map, got: %#v", openResp)
	}
	stampedProfile, hasProf := openResult["profile"].(map[string]interface{})
	if !hasProf || stampedProfile["slot_id"] != "chrome:version-check-profile" {
		t.Fatalf("expected Mod.openTab result stamped with profile metadata, got: %#v", openResult)
	}
}
