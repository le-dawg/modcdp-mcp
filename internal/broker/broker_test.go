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

func TestBrokerReloadExtensions_ZeroProfiles(t *testing.T) {
	sock := freeSock(t)
	_ = startBroker(t, 29912, 29913, sock)

	resp := ipcCall(t, sock, map[string]interface{}{
		"action": "reload_extensions",
	})
	if resp["error"] != nil {
		t.Fatalf("expected no error for zero connected profiles, got: %#v", resp)
	}
	if int(resp["requested"].(float64)) != 0 || int(resp["reloaded"].(float64)) != 0 || int(resp["failed"].(float64)) != 0 {
		t.Fatalf("expected requested=0, reloaded=0, failed=0, got: %#v", resp)
	}
	results, ok := resp["results"].([]interface{})
	if !ok || len(results) != 0 {
		t.Fatalf("expected empty results slice, got: %#v", resp["results"])
	}
}

func dialAndServeReloadMock(
	t *testing.T,
	wsURL string,
	portTag string,
	instanceID string,
	brand string,
	profileName string,
	email string,
	buildHash string,
	extVersion string,
	sessionNonce int64,
	onReload func(msg map[string]interface{}) map[string]interface{},
) (*websocket.Conn, chan struct{}) {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial %s (%s): %v", wsURL, instanceID, err)
	}
	hello := map[string]interface{}{
		"type":          "modcdp.reverse.hello",
		"browser":       portTag,
		"instance_id":   instanceID,
		"browser_brand": brand,
		"profile_name":  profileName,
		"email":         email,
		"session_nonce": sessionNonce,
		"ext_version":   extVersion,
		"build_hash":    buildHash,
	}
	if err := c.WriteJSON(hello); err != nil {
		c.Close()
		t.Fatalf("hello (%s): %v", instanceID, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, raw, err := c.ReadMessage()
			if err != nil {
				return
			}
			var msg map[string]interface{}
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}
			if msg["method"] == "Mod.reloadSelf" {
				reply := onReload(msg)
				reply["id"] = msg["id"]
				_ = c.WriteJSON(reply)
			}
		}
	}()
	return c, done
}

func TestBrokerReloadExtensions_MultiProfileFanOut(t *testing.T) {
	sock := freeSock(t)
	_ = startBroker(t, 29922, 29923, sock)
	mainWS := "ws://127.0.0.1:29922"
	devWS := "ws://127.0.0.1:29923"

	var seenMu = make(chan string, 3)
	okHandler := func(id string) func(map[string]interface{}) map[string]interface{} {
		return func(msg map[string]interface{}) map[string]interface{} {
			params, _ := msg["params"].(map[string]interface{})
			delay := 50.0
			if d, ok := params["delay_ms"].(float64); ok {
				delay = d
			}
			seenMu <- id
			return map[string]interface{}{
				"result": map[string]interface{}{
					"reloading":  true,
					"delay_ms":   delay,
					"build_hash": "hash-old",
				},
			}
		}
	}

	c1, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-chrome-1", "chrome", "Dabbido AIR", "air@test.local", "hash-c1", "0.2.0", 1001, okHandler("uuid-chrome-1"))
	defer c1.Close()
	c2, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-edge-1", "edge", "Work Edge", "edge@test.local", "hash-e1", "0.2.0", 1002, okHandler("uuid-edge-1"))
	defer c2.Close()
	c3, _ := dialAndServeReloadMock(t, devWS, "dev", "uuid-dev-1", "chrome-dev", "Dev Profile", "dev@test.local", "hash-d1", "0.2.0", 1003, okHandler("uuid-dev-1"))
	defer c3.Close()

	time.Sleep(80 * time.Millisecond)

	resp := ipcCall(t, sock, map[string]interface{}{
		"action": "reload_extensions",
		"params": map[string]interface{}{"delay_ms": 75},
	})
	if resp["error"] != nil {
		t.Fatalf("unexpected error: %#v", resp)
	}
	if int(resp["requested"].(float64)) != 3 || int(resp["reloaded"].(float64)) != 3 || int(resp["failed"].(float64)) != 0 {
		t.Fatalf("expected requested=3, reloaded=3, failed=0, got: %#v", resp)
	}
	results, ok := resp["results"].([]interface{})
	if !ok || len(results) != 3 {
		t.Fatalf("expected 3 results, got: %#v", resp["results"])
	}

	byInstance := map[string]map[string]interface{}{}
	for _, r := range results {
		rm := r.(map[string]interface{})
		inst, _ := rm["instance_id"].(string)
		byInstance[inst] = rm
	}

	expected := map[string]struct {
		brand string
		name  string
		hash  string
	}{
		"uuid-chrome-1": {brand: "chrome", name: "Dabbido AIR", hash: "hash-c1"},
		"uuid-edge-1":   {brand: "edge", name: "Work Edge", hash: "hash-e1"},
		"uuid-dev-1":    {brand: "chrome-dev", name: "Dev Profile", hash: "hash-d1"},
	}
	for inst, exp := range expected {
		rm, ok := byInstance[inst]
		if !ok {
			t.Fatalf("missing outcome for %s in %#v", inst, results)
		}
		if rm["status"] != "reloading" {
			t.Fatalf("expected status=reloading for %s, got %#v", inst, rm)
		}
		if rm["slot_id"] == "" || rm["browser_brand"] != exp.brand || rm["profile_name"] != exp.name || rm["previous_build_hash"] != exp.hash {
			t.Fatalf("unexpected outcome fields for %s: %#v", inst, rm)
		}
	}
	if len(seenMu) != 3 {
		t.Fatalf("expected Mod.reloadSelf dispatched to 3 slots, got %d", len(seenMu))
	}
}

func TestBrokerReloadExtensions_FilterAndNotFound(t *testing.T) {
	sock := freeSock(t)
	_ = startBroker(t, 29932, 29933, sock)
	mainWS := "ws://127.0.0.1:29932"

	okHandler := func(msg map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"result": map[string]interface{}{"reloading": true}}
	}

	c1, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-filter-air", "chrome", "Dabbido AIR", "air@test.local", "hash-air", "0.2.0", 2001, okHandler)
	defer c1.Close()
	c2, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-filter-edge", "edge", "Work Edge", "edge@test.local", "hash-edge", "0.2.0", 2002, okHandler)
	defer c2.Close()

	time.Sleep(80 * time.Millisecond)

	// Matching explicit filter reloads only the matching slot
	resp := ipcCall(t, sock, map[string]interface{}{
		"action":  "reload_extensions",
		"browser": "Dabbido AIR",
	})
	if resp["error"] != nil {
		t.Fatalf("unexpected error for matching filter: %#v", resp)
	}
	if int(resp["requested"].(float64)) != 1 || int(resp["reloaded"].(float64)) != 1 || int(resp["failed"].(float64)) != 0 {
		t.Fatalf("expected requested=1, reloaded=1, failed=0, got: %#v", resp)
	}
	results := resp["results"].([]interface{})
	if len(results) != 1 || results[0].(map[string]interface{})["instance_id"] != "uuid-filter-air" {
		t.Fatalf("expected only uuid-filter-air reloaded, got: %#v", results)
	}

	// Non-matching explicit filter returns PROFILE_NOT_FOUND
	notFoundResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "reload_extensions",
		"browser": "nonexistent-browser-xyz",
	})
	errObj, ok := notFoundResp["error"].(map[string]interface{})
	if !ok || errObj["code"] != "PROFILE_NOT_FOUND" {
		t.Fatalf("expected PROFILE_NOT_FOUND error, got: %#v", notFoundResp)
	}
}

func TestBrokerReloadExtensions_LegacyUnsupportedIsolation(t *testing.T) {
	sock := freeSock(t)
	_ = startBroker(t, 29942, 29943, sock)
	mainWS := "ws://127.0.0.1:29942"

	okHandler := func(msg map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"result": map[string]interface{}{"reloading": true}}
	}
	legacyHandler := func(msg map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{
			"error": map[string]interface{}{
				"code":    -32601,
				"message": "No service-worker command registered for Mod.reloadSelf",
			},
		}
	}

	c1, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-healthy-1", "chrome", "Healthy One", "h1@test.local", "hash-h1", "0.2.0", 3001, okHandler)
	defer c1.Close()
	c2, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-healthy-2", "edge", "Healthy Two", "h2@test.local", "hash-h2", "0.2.0", 3002, okHandler)
	defer c2.Close()
	c3, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-legacy-1", "chrome", "Legacy Worker", "leg@test.local", "hash-leg", "0.1.0", 3003, legacyHandler)
	defer c3.Close()

	time.Sleep(80 * time.Millisecond)

	resp := ipcCall(t, sock, map[string]interface{}{
		"action": "reload_extensions",
	})
	if resp["error"] != nil {
		t.Fatalf("expected no top-level error when one slot is unsupported, got: %#v", resp)
	}
	if int(resp["requested"].(float64)) != 3 || int(resp["reloaded"].(float64)) != 2 || int(resp["failed"].(float64)) != 1 {
		t.Fatalf("expected requested=3, reloaded=2, failed=1, got: %#v", resp)
	}
	results := resp["results"].([]interface{})
	byInst := map[string]map[string]interface{}{}
	for _, r := range results {
		rm := r.(map[string]interface{})
		byInst[rm["instance_id"].(string)] = rm
	}
	if byInst["uuid-healthy-1"]["status"] != "reloading" || byInst["uuid-healthy-2"]["status"] != "reloading" {
		t.Fatalf("expected healthy siblings to report reloading, got: %#v", byInst)
	}
	leg := byInst["uuid-legacy-1"]
	if leg["status"] != "unsupported" || leg["error"] == "" {
		t.Fatalf("expected legacy slot status=unsupported with error message, got: %#v", leg)
	}
}

func TestBrokerReloadExtensions_PostReloadReconnectSupersedes(t *testing.T) {
	sock := freeSock(t)
	_ = startBroker(t, 29952, 29953, sock)
	mainWS := "ws://127.0.0.1:29952"

	okHandler := func(msg map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"result": map[string]interface{}{"reloading": true}}
	}

	// Connect target profile and a sibling profile
	cOld, _, err := websocket.DefaultDialer.Dial(mainWS, nil)
	if err != nil {
		t.Fatalf("dial cOld: %v", err)
	}
	defer cOld.Close()

	if err := cOld.WriteJSON(map[string]interface{}{
		"type":          "modcdp.reverse.hello",
		"browser":       "main",
		"instance_id":   "uuid-reconnect-target",
		"browser_brand": "chrome",
		"profile_name":  "Reconnect Target",
		"email":         "target@test.local",
		"session_nonce": 4001,
		"ext_version":   "0.2.0",
		"build_hash":    "hash-v1",
	}); err != nil {
		t.Fatalf("hello cOld: %v", err)
	}

	oldClosedCh := make(chan struct {
		code int
		text string
	}, 1)
	go func() {
		for {
			_, raw, err := cOld.ReadMessage()
			if err != nil {
				if ce, ok := err.(*websocket.CloseError); ok {
					oldClosedCh <- struct {
						code int
						text string
					}{code: ce.Code, text: ce.Text}
				} else {
					oldClosedCh <- struct {
						code int
						text string
					}{code: -1, text: err.Error()}
				}
				return
			}
			var msg map[string]interface{}
			if json.Unmarshal(raw, &msg) == nil && msg["method"] == "Mod.reloadSelf" {
				_ = cOld.WriteJSON(map[string]interface{}{
					"id":     msg["id"],
					"result": map[string]interface{}{"reloading": true},
				})
			}
		}
	}()

	cSibling, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-sibling-keep", "edge", "Sibling Keep", "sib@test.local", "hash-sib", "0.2.0", 4002, okHandler)
	defer cSibling.Close()

	time.Sleep(80 * time.Millisecond)

	// Trigger reload on target only
	reloadResp := ipcCall(t, sock, map[string]interface{}{
		"action":  "reload_extensions",
		"browser": "Reconnect Target",
	})
	if int(reloadResp["reloaded"].(float64)) != 1 {
		t.Fatalf("expected reloaded=1, got: %#v", reloadResp)
	}

	// Reconnect target with newer session_nonce and updated build_hash + ext_version
	cNew, _ := dialAndServeReloadMock(t, mainWS, "main", "uuid-reconnect-target", "chrome", "Reconnect Target", "target@test.local", "hash-v2", "0.2.1", 4099, okHandler)
	defer cNew.Close()

	select {
	case closed := <-oldClosedCh:
		if closed.code != 1001 || closed.text != "superseded" {
			t.Fatalf("expected old connection closed with 1001 'superseded', got code=%d text=%q", closed.code, closed.text)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for old connection to be superseded")
	}

	time.Sleep(60 * time.Millisecond)

	// Verify list_profiles reflects updated build_hash and ext_version while sibling is undisturbed
	listResp := ipcCall(t, sock, map[string]interface{}{"action": "list_profiles"})
	profiles := listResp["profiles"].([]interface{})
	if len(profiles) != 2 {
		t.Fatalf("expected 2 profiles after reconnect, got %d: %#v", len(profiles), profiles)
	}
	byInst := map[string]map[string]interface{}{}
	for _, p := range profiles {
		pm := p.(map[string]interface{})
		byInst[pm["instance_id"].(string)] = pm
	}
	targetProf := byInst["uuid-reconnect-target"]
	if targetProf["build_hash"] != "hash-v2" || targetProf["ext_version"] != "0.2.1" || targetProf["state"] != "READY" {
		t.Fatalf("expected updated target profile metadata, got: %#v", targetProf)
	}
	sibProf := byInst["uuid-sibling-keep"]
	if sibProf["build_hash"] != "hash-sib" || sibProf["state"] != "READY" {
		t.Fatalf("expected sibling profile undisturbed, got: %#v", sibProf)
	}
}
