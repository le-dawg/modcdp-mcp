package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	DefaultMainPort = 29292
	DefaultDevPort  = 29293
	BrokerSockPath  = "/tmp/modcdp-broker.sock"

	handshakeTimeout   = 2000 * time.Millisecond
	heartbeatInterval  = 25 * time.Second
	heartbeatEvictAge  = 75 * time.Second
	defaultToolTimeout = 10 * time.Second

	// CanonicalExtensionID is the deterministic 32-character extension ID
	// derived from the manifest public key:
	// SHA-256 of public key DER -> first 128 bits -> characters a-p
	CanonicalExtensionID = "mdedooklbnfejodmnhmkdpkaedafkehf"
)

// BrokerError is a typed error code returned from Dispatch.
type BrokerError string

const (
	ErrBrowserUnavailable BrokerError = "BROWSER_UNAVAILABLE"
	ErrBrowserConnecting  BrokerError = "BROWSER_CONNECTING"
	ErrSessionStale       BrokerError = "SESSION_STALE"
	ErrEvalTimeout        BrokerError = "EVAL_TIMEOUT"
	ErrAmbiguousProfile   BrokerError = "AMBIGUOUS_PROFILE"
	ErrProfileNotFound    BrokerError = "PROFILE_NOT_FOUND"
)

func (e BrokerError) Error() string { return string(e) }

// BrowserState is the lifecycle state of a browser slot.
type BrowserState int

const (
	StateDisconnected BrowserState = iota
	StateConnecting
	StateReady
	StateStale
)

func (s BrowserState) String() string {
	switch s {
	case StateDisconnected:
		return "DISCONNECTED"
	case StateConnecting:
		return "CONNECTING"
	case StateReady:
		return "READY"
	case StateStale:
		return "STALE"
	default:
		return "UNKNOWN"
	}
}

// BrowserSlot holds the live connection and metadata for one browser profile instance.
type BrowserSlot struct {
	mu           sync.Mutex
	writeMu      sync.Mutex
	ws           *websocket.Conn
	state        BrowserState
	sessionNonce int64
	lastActivity time.Time
	info         map[string]interface{}
	meta         ProfileMetadata
}

func (s *BrowserSlot) State() BrowserState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *BrowserSlot) Meta() ProfileMetadata {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta
}

func (s *BrowserSlot) WriteMessage(messageType int, data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	ws := s.ws
	s.mu.Unlock()
	if ws == nil {
		return fmt.Errorf("connection closed")
	}
	return ws.WriteMessage(messageType, data)
}

func (s *BrowserSlot) WriteControl(messageType int, data []byte, deadline time.Time) error {
	s.mu.Lock()
	ws := s.ws
	s.mu.Unlock()
	if ws == nil {
		return fmt.Errorf("connection closed")
	}
	return ws.WriteControl(messageType, data, deadline)
}

type pendingRequest struct {
	instanceID string
	conn       *websocket.Conn
	ch         chan []byte
}

// Config holds broker configuration.
type Config struct {
	MainPort          int
	DevPort           int
	SocketPath        string
	BrowserDataDirs   map[string]string
	HeartbeatInterval time.Duration
	HeartbeatEvictAge time.Duration
}

// IpcRequest is the JSON structure for IPC commands.
type IpcRequest struct {
	Action    string                 `json:"action"`
	Browser   string                 `json:"browser,omitempty"`
	Method    string                 `json:"method,omitempty"`
	Params    map[string]interface{} `json:"params,omitempty"`
	SessionID string                 `json:"sessionId,omitempty"`
	TimeoutMs int                    `json:"timeoutMs,omitempty"`
}

// ProfileDescriptor is returned in list_profiles and status IPC responses.
type ProfileDescriptor struct {
	SlotID         string `json:"slot_id"`
	InstanceID     string `json:"instance_id"`
	PortTag        string `json:"port_tag"`
	BrowserBrand   string `json:"browser_brand"`
	BrowserVersion string `json:"browser_version,omitempty"`
	ProfileDir     string `json:"profile_dir,omitempty"`
	ProfileName    string `json:"profile_name,omitempty"`
	GaiaName       string `json:"gaia_name,omitempty"`
	Email          string `json:"email,omitempty"`
	GaiaID         string `json:"gaia_id,omitempty"`
	ProfileAlias   string `json:"profile_alias,omitempty"`
	ExtVersion     string `json:"ext_version,omitempty"`
	BuildHash      string `json:"build_hash,omitempty"`
	State          string `json:"state"`
	LastActivity   string `json:"last_activity,omitempty"`
}

// Broker manages concurrent multi-profile WebSocket connections and routes IPC requests.
type Broker struct {
	cfg             Config
	ctx             context.Context
	cancel          context.CancelFunc
	slotsMu         sync.RWMutex
	slotsByInstance map[string]*BrowserSlot
	correlator      *ProfileCorrelator
	reqMu           sync.Mutex
	pendingReq      map[int64]*pendingRequest
	reqSeq          int64
	mainServer      *http.Server
	devServer       *http.Server
	ipcListener     net.Listener
	upgrader        websocket.Upgrader
}

// New creates a new Broker with the given config.
func New(cfg Config) *Broker {
	ctx, cancel := context.WithCancel(context.Background())
	return &Broker{
		cfg:             cfg,
		ctx:             ctx,
		cancel:          cancel,
		slotsByInstance: make(map[string]*BrowserSlot),
		correlator:      NewProfileCorrelator(cfg.BrowserDataDirs),
		pendingReq:      make(map[int64]*pendingRequest),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				origin := r.Header.Get("Origin")
				if origin == "" {
					return true // allow CLI/test clients without browser Origin header
				}
				u, err := url.Parse(origin)
				if err != nil {
					return false
				}
				// 1. Chrome extension origin: scheme must be chrome-extension and host must match CanonicalExtensionID
				if u.Scheme == "chrome-extension" {
					h := u.Hostname()
					if h == "" {
						h = u.Host
					}
					return h == CanonicalExtensionID
				}
				// 2. Loopback origins: scheme must be http/https and host must be strictly 127.0.0.1 or localhost
				if u.Scheme == "http" || u.Scheme == "https" {
					h := u.Hostname()
					if h == "127.0.0.1" || h == "localhost" {
						return true
					}
				}
				return false
			},
		},
	}
}

func (b *Broker) getHeartbeatInterval() time.Duration {
	if b.cfg.HeartbeatInterval > 0 {
		return b.cfg.HeartbeatInterval
	}
	return heartbeatInterval
}

func (b *Broker) getHeartbeatEvictAge() time.Duration {
	if b.cfg.HeartbeatEvictAge > 0 {
		return b.cfg.HeartbeatEvictAge
	}
	return heartbeatEvictAge
}

func (b *Broker) allSlots() []*BrowserSlot {
	b.slotsMu.RLock()
	defer b.slotsMu.RUnlock()
	out := make([]*BrowserSlot, 0, len(b.slotsByInstance))
	for _, s := range b.slotsByInstance {
		out = append(out, s)
	}
	return out
}

// Start launches the broker: orphan socket cleanup, TCP listeners, Unix IPC.
func (b *Broker) Start(ctx context.Context) error {
	b.ctx = ctx

	// --- Orphan Unix socket cleanup ---
	socketPath := b.cfg.SocketPath
	if socketPath == "" {
		socketPath = BrokerSockPath
	}
	conn, err := net.DialTimeout("unix", socketPath, 200*time.Millisecond)
	if err == nil {
		conn.Close()
		return fmt.Errorf("another modcdp-mcp instance is already running on %s", socketPath)
	}
	// Dead socket file -> unlink
	os.Remove(socketPath)

	// --- WebSocket HTTP servers ---
	mainPort := b.cfg.MainPort
	if mainPort == 0 {
		mainPort = DefaultMainPort
	}
	devPort := b.cfg.DevPort
	if devPort == 0 {
		devPort = DefaultDevPort
	}

	mainMux := http.NewServeMux()
	mainMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		b.handleWSUpgrade(w, r, "main")
	})
	b.mainServer = &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", mainPort), Handler: mainMux}

	devMux := http.NewServeMux()
	devMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		b.handleWSUpgrade(w, r, "dev")
	})
	b.devServer = &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", devPort), Handler: devMux}

	mainLn, err := net.Listen("tcp", b.mainServer.Addr)
	if err != nil {
		return fmt.Errorf("port %d: %w", mainPort, err)
	}
	devLn, err := net.Listen("tcp", b.devServer.Addr)
	if err != nil {
		mainLn.Close()
		return fmt.Errorf("port %d: %w", devPort, err)
	}

	ipcLn, err := net.Listen("unix", socketPath)
	if err != nil {
		mainLn.Close()
		devLn.Close()
		return fmt.Errorf("unix socket %s: %w", socketPath, err)
	}
	b.ipcListener = ipcLn

	go b.mainServer.Serve(mainLn)
	go b.devServer.Serve(devLn)
	go b.acceptIpcLoop()
	go b.heartbeatLoop()

	fmt.Printf("[Broker] Listening on main=%d dev=%d ipc=%s\n", mainPort, devPort, socketPath)
	return nil
}

func enrichInfoMap(raw map[string]interface{}, meta ProfileMetadata) map[string]interface{} {
	out := make(map[string]interface{}, len(raw)+8)
	for k, v := range raw {
		out[k] = v
	}
	out["slot_id"] = meta.SlotID
	out["instance_id"] = meta.InstanceID
	out["port_tag"] = meta.PortTag
	out["browser_brand"] = meta.BrowserBrand
	if meta.BrowserVersion != "" {
		out["browser_version"] = meta.BrowserVersion
	}
	if meta.ProfileDir != "" {
		out["profile_dir"] = meta.ProfileDir
	}
	if meta.ProfileName != "" {
		out["profile_name"] = meta.ProfileName
	}
	if meta.GaiaName != "" {
		out["gaia_name"] = meta.GaiaName
	}
	if meta.Email != "" {
		out["email"] = meta.Email
	}
	if meta.GaiaID != "" {
		out["gaia_id"] = meta.GaiaID
	}
	if meta.ProfileAlias != "" {
		out["profile_alias"] = meta.ProfileAlias
	}
	return out
}

// handleWSUpgrade upgrades an HTTP connection to WebSocket and enforces the hello handshake.
func (b *Broker) handleWSUpgrade(w http.ResponseWriter, r *http.Request, browserType string) {
	conn, err := b.upgrader.Upgrade(w, r, nil)
	if err != nil {
		fmt.Printf("[Broker] WS upgrade error (%s): %v\n", browserType, err)
		return
	}

	// Enforce hello handshake within handshakeTimeout
	conn.SetReadDeadline(time.Now().Add(handshakeTimeout))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(1002, "handshake_timeout"))
		conn.Close()
		return
	}
	conn.SetReadDeadline(time.Time{})

	var hello struct {
		Type             string `json:"type"`
		BrowserTag       string `json:"browser_tag"`
		Browser          string `json:"browser"`
		Role             string `json:"role"`
		Version          int    `json:"version"`
		ExtVersion       string `json:"ext_version"`
		LegacyExtVersion string `json:"extension_version"`
		SessionNonce     int64  `json:"session_nonce"`
		BuildHash        string `json:"build_hash"`
		ExtensionID      string `json:"extension_id"`
		InstanceID       string `json:"instance_id"`
		BrowserBrand     string `json:"browser_brand"`
		BrowserVersion   string `json:"browser_version"`
		Email            string `json:"email"`
		GaiaID           string `json:"gaia_id"`
		ProfileAlias     string `json:"profile_alias"`
		ProfileName      string `json:"profile_name"`
		ProfileDir       string `json:"profile_dir"`
	}
	if err := json.Unmarshal(msg, &hello); err != nil || (hello.Type != "hello" && hello.Type != "modcdp.reverse.hello") {
		conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(1002, "invalid_handshake"))
		conn.Close()
		return
	}

	extVersion := strings.TrimSpace(hello.ExtVersion)
	if extVersion == "" {
		extVersion = strings.TrimSpace(hello.LegacyExtVersion)
	}

	var rawInfo map[string]interface{}
	_ = json.Unmarshal(msg, &rawInfo)

	if hello.SessionNonce == 0 {
		hello.SessionNonce = time.Now().UnixNano()
	}

	instanceID := strings.TrimSpace(hello.InstanceID)
	if instanceID == "" {
		instanceID = "legacy:" + browserType
	}

	brand := strings.TrimSpace(strings.ToLower(hello.BrowserBrand))
	if brand == "" {
		brand = "chrome"
	}

	meta := ProfileMetadata{
		InstanceID:     instanceID,
		PortTag:        browserType,
		BrowserBrand:   brand,
		BrowserVersion: hello.BrowserVersion,
		ProfileDir:     hello.ProfileDir,
		ProfileName:    hello.ProfileName,
		Email:          hello.Email,
		GaiaID:         hello.GaiaID,
		ProfileAlias:   hello.ProfileAlias,
		ExtVersion:     extVersion,
		BuildHash:      hello.BuildHash,
	}
	meta = b.correlator.Correlate(meta)

	b.slotsMu.Lock()
	existingSlotIDs := make(map[string]bool)
	for id, s := range b.slotsByInstance {
		if id == instanceID {
			continue
		}
		if s.State() == StateReady {
			existingSlotIDs[s.Meta().SlotID] = true
		}
	}
	meta.SlotID = ComputeSlotID(meta, existingSlotIDs)

	slot, exists := b.slotsByInstance[instanceID]
	if !exists {
		slot = &BrowserSlot{}
		b.slotsByInstance[instanceID] = slot
	}

	slot.mu.Lock()
	if slot.state == StateReady && slot.sessionNonce > 0 && slot.sessionNonce >= hello.SessionNonce {
		slot.mu.Unlock()
		b.slotsMu.Unlock()
		conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(1008, "stale_nonce"))
		conn.Close()
		return
	}

	// Evict old connection ONLY for this same instance_id
	if slot.ws != nil {
		old := slot.ws
		go func() {
			_ = old.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(1001, "superseded"), time.Now().Add(time.Second))
			_ = old.Close()
		}()
	}

	slot.ws = conn
	slot.state = StateReady
	slot.sessionNonce = hello.SessionNonce
	slot.lastActivity = time.Now()
	slot.meta = meta
	slot.info = enrichInfoMap(rawInfo, meta)
	slot.mu.Unlock()
	b.slotsMu.Unlock()

	// RFC 6455 Ping / Pong handlers to update lastActivity
	conn.SetPingHandler(func(appData string) error {
		slot.mu.Lock()
		slot.lastActivity = time.Now()
		slot.mu.Unlock()
		return slot.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
	})
	conn.SetPongHandler(func(appData string) error {
		slot.mu.Lock()
		slot.lastActivity = time.Now()
		slot.mu.Unlock()
		return nil
	})

	fmt.Printf("[Broker] %s connected — slot=%s instance=%s profile=%q nonce=%d version=%s\n",
		browserType, meta.SlotID, meta.InstanceID, meta.ProfileName, hello.SessionNonce, extVersion)

	b.readExtensionLoop(conn, instanceID, browserType, slot)
}

func (b *Broker) refreshPendingCorrelations() {
	b.slotsMu.Lock()
	defer b.slotsMu.Unlock()

	existingSlotIDs := make(map[string]bool)
	for _, s := range b.slotsByInstance {
		if s.State() == StateReady {
			m := s.Meta()
			if m.SlotID != "" {
				existingSlotIDs[m.SlotID] = true
			}
		}
	}

	for id, slot := range b.slotsByInstance {
		if slot.State() != StateReady {
			continue
		}
		if b.correlator.HasDiskCorrelation(id) {
			continue
		}
		slot.mu.Lock()
		oldMeta := slot.meta
		newMeta := b.correlator.Correlate(oldMeta)
		if newMeta.ProfileDir != oldMeta.ProfileDir || newMeta.ProfileName != oldMeta.ProfileName || newMeta.Email != oldMeta.Email {
			delete(existingSlotIDs, oldMeta.SlotID)
			newMeta.SlotID = ComputeSlotID(newMeta, existingSlotIDs)
			existingSlotIDs[newMeta.SlotID] = true
			slot.meta = newMeta
			slot.info = enrichInfoMap(slot.info, newMeta)
		}
		slot.mu.Unlock()
	}
}

// readExtensionLoop reads messages from the extension WS until disconnect.
func (b *Broker) readExtensionLoop(conn *websocket.Conn, instanceID, browserType string, slot *BrowserSlot) {
	defer func() {
		slot.mu.Lock()
		slotID := slot.meta.SlotID
		if slot.ws == conn {
			slot.ws = nil
			slot.state = StateDisconnected
			slot.info = nil
		}
		slot.mu.Unlock()
		_ = conn.Close()
		fmt.Printf("[Broker] %s (%s) extension disconnected\n", slotID, instanceID)
		b.failPendingForSlot(instanceID, conn,
			fmt.Sprintf("Browser profile '%s' disconnected while awaiting response.", slotID))
	}()

	for {
		_, msgBytes, err := conn.ReadMessage()
		if err != nil {
			break
		}

		// Update activity timestamp for heartbeat tracking
		slot.mu.Lock()
		slot.lastActivity = time.Now()
		slot.mu.Unlock()

		var generic map[string]interface{}
		if err := json.Unmarshal(msgBytes, &generic); err != nil {
			continue
		}

		// Handle application-level ping from extension (backward compatibility)
		if t, ok := generic["type"].(string); ok && t == "ping" {
			continue
		}

		// Handle live hello/handshake update (e.g., when profile_alias changes in options.html)
		if t, ok := generic["type"].(string); ok && t == "modcdp.reverse.hello" {
			b.slotsMu.Lock()
			slot.mu.Lock()
			if alias, ok := generic["profile_alias"].(string); ok {
				slot.meta.ProfileAlias = strings.TrimSpace(alias)
			}
			if email, ok := generic["email"].(string); ok && email != "" {
				slot.meta.Email = strings.TrimSpace(email)
			}
			slot.meta = b.correlator.Correlate(slot.meta)
			existing := make(map[string]bool)
			for otherID, otherSlot := range b.slotsByInstance {
				if otherID != instanceID && otherSlot.State() == StateReady {
					existing[otherSlot.Meta().SlotID] = true
				}
			}
			slot.meta.SlotID = ComputeSlotID(slot.meta, existing)
			slot.info = enrichInfoMap(generic, slot.meta)
			slot.mu.Unlock()
			b.slotsMu.Unlock()
			continue
		}

		// Match response to pending request by ID
		var idNum int64
		hasID := false
		if rawID, exists := generic["id"]; exists && rawID != nil {
			switch v := rawID.(type) {
			case float64:
				idNum = int64(v)
				hasID = true
			case int64:
				idNum = v
				hasID = true
			case int:
				idNum = int64(v)
				hasID = true
			case json.Number:
				if n, err := v.Int64(); err == nil {
					idNum = n
					hasID = true
				}
			case string:
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					idNum = n
					hasID = true
				}
			}
		}

		if hasID {
			b.reqMu.Lock()
			req, ok := b.pendingReq[idNum]
			if ok {
				delete(b.pendingReq, idNum)
			}
			b.reqMu.Unlock()
			if ok {
				select {
				case req.ch <- msgBytes:
				default:
				}
			}
		}
	}
}

// heartbeatLoop sends RFC 6455 Ping frames and evicts slots that exceed heartbeatEvictAge.
func (b *Broker) heartbeatLoop() {
	ticker := time.NewTicker(b.getHeartbeatInterval())
	defer ticker.Stop()
	evictAge := b.getHeartbeatEvictAge()

	for {
		select {
		case <-b.ctx.Done():
			return
		case <-ticker.C:
			for _, slot := range b.allSlots() {
				slot.mu.Lock()
				isReady := slot.state == StateReady
				silentAge := time.Since(slot.lastActivity)
				portTag := slot.meta.PortTag
				instanceID := slot.meta.InstanceID
				slotID := slot.meta.SlotID
				ws := slot.ws
				slot.mu.Unlock()

				if !isReady || ws == nil {
					continue
				}
				if portTag == "" {
					portTag = "main"
				}

				// Send RFC 6455 Ping control frame
				_ = slot.WriteControl(websocket.PingMessage, []byte(portTag), time.Now().Add(2*time.Second))

				if silentAge > evictAge {
					fmt.Printf("[Broker] heartbeat timeout on %s (silent for %v) — evicting\n", slotID, silentAge)
					slot.mu.Lock()
					if slot.ws == ws {
						slot.ws = nil
						slot.state = StateDisconnected
						slot.info = nil
					}
					slot.mu.Unlock()

					_ = ws.WriteControl(websocket.CloseMessage,
						websocket.FormatCloseMessage(1001, "heartbeat_timeout"), time.Now().Add(time.Second))
					_ = ws.Close()
					b.failPendingForSlot(instanceID, ws, "SESSION_STALE: heartbeat timeout")
				}
			}
		}
	}
}

// failPendingForSlot resolves in-flight requests scoped strictly to a specific profile slot & connection.
func (b *Broker) failPendingForSlot(instanceID string, conn *websocket.Conn, msg string) {
	errResp, _ := json.Marshal(map[string]interface{}{
		"error": map[string]interface{}{
			"code":    "SESSION_STALE",
			"message": msg,
		},
	})
	b.reqMu.Lock()
	defer b.reqMu.Unlock()
	for id, req := range b.pendingReq {
		if req.instanceID == instanceID && (conn == nil || req.conn == conn) {
			select {
			case req.ch <- errResp:
			default:
			}
			delete(b.pendingReq, id)
		}
	}
}

// acceptIpcLoop accepts Unix socket connections.
func (b *Broker) acceptIpcLoop() {
	for {
		conn, err := b.ipcListener.Accept()
		if err != nil {
			select {
			case <-b.ctx.Done():
				return
			default:
				return
			}
		}
		go b.handleIpcConnection(conn)
	}
}

// handleIpcConnection handles one IPC client session.
func (b *Broker) handleIpcConnection(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			res := b.handleIpcRequest(line)
			if res != nil {
				res = bytes.TrimSpace(res)
				_, _ = conn.Write(append(res, '\n'))
			}
		}
		if err != nil {
			break
		}
	}
}

func (b *Broker) listProfileDescriptors() []ProfileDescriptor {
	slots := b.allSlots()
	out := make([]ProfileDescriptor, 0, len(slots))
	for _, s := range slots {
		s.mu.Lock()
		st := s.state
		m := s.meta
		lastAct := s.lastActivity
		s.mu.Unlock()
		if st != StateReady {
			continue
		}
		lastActStr := ""
		if !lastAct.IsZero() {
			lastActStr = lastAct.UTC().Format(time.RFC3339)
		}
		out = append(out, ProfileDescriptor{
			SlotID:         m.SlotID,
			InstanceID:     m.InstanceID,
			PortTag:        m.PortTag,
			BrowserBrand:   m.BrowserBrand,
			BrowserVersion: m.BrowserVersion,
			ProfileDir:     m.ProfileDir,
			ProfileName:    m.ProfileName,
			GaiaName:       m.GaiaName,
			Email:          m.Email,
			GaiaID:         m.GaiaID,
			ProfileAlias:   m.ProfileAlias,
			ExtVersion:     m.ExtVersion,
			BuildHash:      m.BuildHash,
			State:          st.String(),
			LastActivity:   lastActStr,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SlotID < out[j].SlotID
	})
	return out
}

// handleIpcRequest processes a single IPC request and returns the JSON response.
func (b *Broker) handleIpcRequest(data []byte) []byte {
	var req IpcRequest
	if err := json.Unmarshal(data, &req); err != nil {
		errResp, _ := json.Marshal(map[string]interface{}{
			"error": map[string]interface{}{"code": -32603, "message": err.Error()},
		})
		return errResp
	}

	switch req.Action {
	case "list_profiles":
		b.refreshPendingCorrelations()
		profiles := b.listProfileDescriptors()
		out, _ := json.Marshal(map[string]interface{}{
			"profiles": profiles,
		})
		return out

	case "status":
		b.refreshPendingCorrelations()
		mainState := "DISCONNECTED"
		var mainInfo map[string]interface{}
		devState := "DISCONNECTED"
		var devInfo map[string]interface{}

		for _, s := range b.allSlots() {
			s.mu.Lock()
			st := s.state
			portTag := s.meta.PortTag
			info := s.info
			s.mu.Unlock()
			if st != StateReady {
				continue
			}
			if portTag == "dev" && devState != "READY" {
				devState = "READY"
				devInfo = info
			} else if portTag != "dev" && mainState != "READY" {
				mainState = "READY"
				mainInfo = info
			}
		}

		out, _ := json.Marshal(map[string]interface{}{
			"main":     map[string]interface{}{"state": mainState, "info": mainInfo},
			"dev":      map[string]interface{}{"state": devState, "info": devInfo},
			"profiles": b.listProfileDescriptors(),
		})
		return out

	case "send":
		return b.handleSendRequest(req)

	case "reload_extensions":
		return b.handleReloadExtensions(req)

	default:
		out, _ := json.Marshal(map[string]interface{}{
			"error": map[string]interface{}{
				"code": -32601, "message": fmt.Sprintf("Unknown action '%s'", req.Action),
			},
		})
		return out
	}
}

func profileStampMap(m ProfileMetadata) map[string]interface{} {
	stamp := map[string]interface{}{
		"slot_id":       m.SlotID,
		"instance_id":   m.InstanceID,
		"browser_brand": m.BrowserBrand,
		"port_tag":      m.PortTag,
	}
	if m.ProfileName != "" {
		stamp["profile_name"] = m.ProfileName
	}
	if m.ProfileAlias != "" {
		stamp["profile_alias"] = m.ProfileAlias
	}
	if m.Email != "" {
		stamp["email"] = m.Email
	}
	if m.ProfileDir != "" {
		stamp["profile_dir"] = m.ProfileDir
	}
	return stamp
}

func (b *Broker) sendToSingleSlot(slot *BrowserSlot, req IpcRequest) []byte {
	slot.mu.Lock()
	state := slot.state
	wsConn := slot.ws
	meta := slot.meta
	slot.mu.Unlock()

	if state != StateReady || wsConn == nil {
		return b.browserUnavailableErr(req.Browser)
	}

	id := atomic.AddInt64(&b.reqSeq, 1)
	payloadMap := map[string]interface{}{
		"id":     id,
		"method": req.Method,
		"params": req.Params,
	}
	if payloadMap["params"] == nil {
		payloadMap["params"] = map[string]interface{}{}
	}
	if req.SessionID != "" {
		payloadMap["sessionId"] = req.SessionID
	}

	payloadBytes, err := json.Marshal(payloadMap)
	if err != nil {
		out, _ := json.Marshal(map[string]interface{}{
			"error": map[string]interface{}{"code": -32603, "message": err.Error()},
		})
		return out
	}

	respCh := make(chan []byte, 1)
	b.reqMu.Lock()
	b.pendingReq[id] = &pendingRequest{
		instanceID: meta.InstanceID,
		conn:       wsConn,
		ch:         respCh,
	}
	b.reqMu.Unlock()

	if err := slot.WriteMessage(websocket.TextMessage, payloadBytes); err != nil {
		b.reqMu.Lock()
		delete(b.pendingReq, id)
		b.reqMu.Unlock()
		return b.browserUnavailableErr(req.Browser)
	}

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = int(defaultToolTimeout / time.Millisecond)
	}

	var rawResp []byte
	select {
	case respBytes := <-respCh:
		rawResp = respBytes
	case <-time.After(time.Duration(timeoutMs) * time.Millisecond):
		b.reqMu.Lock()
		delete(b.pendingReq, id)
		b.reqMu.Unlock()
		out, _ := json.Marshal(map[string]interface{}{
			"resolved_slot_id": meta.SlotID,
			"error": map[string]interface{}{
				"code":    "EVAL_TIMEOUT",
				"message": fmt.Sprintf("Command '%s' timed out after %dms for profile '%s'.", req.Method, timeoutMs, meta.SlotID),
			},
		})
		return out
	case <-b.ctx.Done():
		b.reqMu.Lock()
		delete(b.pendingReq, id)
		b.reqMu.Unlock()
		out, _ := json.Marshal(map[string]interface{}{
			"resolved_slot_id": meta.SlotID,
			"error":            map[string]interface{}{"code": "SESSION_STALE", "message": "Broker stopping"},
		})
		return out
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(rawResp, &parsed); err == nil {
		parsed["resolved_slot_id"] = meta.SlotID
		if req.Method == "Mod.openTab" && parsed["error"] == nil {
			if resMap, ok := parsed["result"].(map[string]interface{}); ok && resMap != nil {
				if _, hasTabID := resMap["tab_id"]; !hasTabID {
					if idVal, hasID := resMap["id"]; hasID {
						resMap["tab_id"] = idVal
					}
				}
				if _, hasWindowID := resMap["window_id"]; !hasWindowID {
					if winVal, hasWin := resMap["windowId"]; hasWin {
						resMap["window_id"] = winVal
					}
				}
				resMap["profile"] = profileStampMap(meta)
			}
		}
		if enriched, err := json.Marshal(parsed); err == nil {
			return enriched
		}
	}
	return rawResp
}

func stampTabObject(rawTab interface{}, meta ProfileMetadata) interface{} {
	tabMap, ok := rawTab.(map[string]interface{})
	if !ok {
		return rawTab
	}
	cloned := make(map[string]interface{}, len(tabMap)+1)
	for k, v := range tabMap {
		cloned[k] = v
	}
	cloned["profile"] = profileStampMap(meta)
	return cloned
}

func stampTabSlice(items []interface{}, meta ProfileMetadata) []interface{} {
	out := make([]interface{}, 0, len(items))
	for _, item := range items {
		out = append(out, stampTabObject(item, meta))
	}
	return out
}

func extractTabsFromResult(result interface{}, meta ProfileMetadata) ([]interface{}, interface{}) {
	// If result is a JSON-encoded string (e.g., from Mod.evaluate fallback), try decoding it
	if str, ok := result.(string); ok {
		var decoded interface{}
		if err := json.Unmarshal([]byte(str), &decoded); err == nil {
			result = decoded
		}
	}

	switch v := result.(type) {
	case []interface{}:
		out := stampTabSlice(v, meta)
		return out, out
	case map[string]interface{}:
		if rawTabs, hasTabs := v["tabs"].([]interface{}); hasTabs {
			stampedTabs := stampTabSlice(rawTabs, meta)
			cloned := make(map[string]interface{}, len(v))
			for k, val := range v {
				cloned[k] = val
			}
			cloned["tabs"] = stampedTabs
			return stampedTabs, cloned
		}
		stamped := stampTabObject(v, meta)
		return []interface{}{stamped}, stamped
	default:
		return nil, result
	}
}

func (b *Broker) handleDiscoveryFanOut(slots []*BrowserSlot, req IpcRequest) []byte {
	type slotOutcome struct {
		slot   *BrowserSlot
		raw    []byte
		parsed map[string]interface{}
	}

	outcomes := make([]slotOutcome, len(slots))
	var wg sync.WaitGroup
	for i, s := range slots {
		wg.Add(1)
		go func(idx int, slot *BrowserSlot) {
			defer wg.Done()
			raw := b.sendToSingleSlot(slot, req)
			var parsed map[string]interface{}
			_ = json.Unmarshal(raw, &parsed)
			outcomes[idx] = slotOutcome{
				slot:   slot,
				raw:    raw,
				parsed: parsed,
			}
		}(i, s)
	}
	wg.Wait()

	// Single-slot discovery: preserve exact response shape while stamping tab(s) with profile metadata
	if len(slots) == 1 {
		out := outcomes[0]
		if out.parsed == nil {
			return out.raw
		}
		if res, hasRes := out.parsed["result"]; hasRes && out.parsed["error"] == nil {
			_, stamped := extractTabsFromResult(res, out.slot.Meta())
			out.parsed["result"] = stamped
			if b, err := json.Marshal(out.parsed); err == nil {
				return b
			}
		}
		return out.raw
	}

	// Multi-slot discovery fan-out: aggregate tabs across all responding profiles
	mergedTabs := make([]interface{}, 0)
	var firstErr map[string]interface{}
	var firstSlotID string
	successCount := 0

	for _, out := range outcomes {
		meta := out.slot.Meta()
		if firstSlotID == "" {
			firstSlotID = meta.SlotID
		}
		if out.parsed == nil {
			continue
		}
		if errObj, hasErr := out.parsed["error"].(map[string]interface{}); hasErr && errObj != nil {
			if firstErr == nil {
				firstErr = errObj
			}
			continue
		}
		successCount++
		if res, hasRes := out.parsed["result"]; hasRes && res != nil {
			tabs, _ := extractTabsFromResult(res, meta)
			mergedTabs = append(mergedTabs, tabs...)
		}
	}

	if successCount == 0 && firstErr != nil {
		resp, _ := json.Marshal(map[string]interface{}{
			"resolved_slot_id": firstSlotID,
			"error":            firstErr,
		})
		return resp
	}

	resp, _ := json.Marshal(map[string]interface{}{
		"result": mergedTabs,
	})
	return resp
}

// handleSendRequest resolves target browser profile slot(s) and dispatches the command.
func (b *Broker) handleSendRequest(req IpcRequest) []byte {
	if req.Method == "" {
		out, _ := json.Marshal(map[string]interface{}{
			"error": map[string]interface{}{"code": -32602, "message": "Missing 'method' in send request"},
		})
		return out
	}

	b.refreshPendingCorrelations()

	isDiscovery := req.Method == "Mod.findTabsByTitle" || req.Method == "Mod.getActiveTab"
	matchedSlots, err := MatchSlots(req.Browser, b.allSlots(), isDiscovery)
	if err != nil {
		errStr := err.Error()
		switch {
		case err == ErrBrowserUnavailable:
			return b.browserUnavailableErr(req.Browser)
		case strings.HasPrefix(errStr, string(ErrAmbiguousProfile)):
			out, _ := json.Marshal(map[string]interface{}{
				"error": map[string]interface{}{
					"code":    string(ErrAmbiguousProfile),
					"message": errStr,
				},
			})
			return out
		case strings.HasPrefix(errStr, string(ErrProfileNotFound)):
			out, _ := json.Marshal(map[string]interface{}{
				"error": map[string]interface{}{
					"code":    string(ErrProfileNotFound),
					"message": errStr,
				},
			})
			return out
		default:
			return b.browserUnavailableErr(req.Browser)
		}
	}

	if isDiscovery {
		return b.handleDiscoveryFanOut(matchedSlots, req)
	}

	return b.sendToSingleSlot(matchedSlots[0], req)
}

// ReloadSlotOutcome captures the per-profile result of an action: "reload_extensions" broadcast.
type ReloadSlotOutcome struct {
	SlotID            string `json:"slot_id"`
	InstanceID        string `json:"instance_id"`
	BrowserBrand      string `json:"browser_brand"`
	ProfileName       string `json:"profile_name,omitempty"`
	PreviousBuildHash string `json:"previous_build_hash,omitempty"`
	Status            string `json:"status"` // "reloading" | "unsupported" | "error"
	Error             string `json:"error,omitempty"`
}

func isUnsupportedReloadError(errObj map[string]interface{}, errMsg string) bool {
	if codeNum, ok := errObj["code"].(float64); ok && int(codeNum) == -32601 {
		return true
	}
	return strings.Contains(errMsg, "Unsupported") ||
		strings.Contains(errMsg, "No service-worker command registered")
}

// handleReloadExtensions fans out Mod.reloadSelf in parallel across all matching StateReady slots.
func (b *Broker) handleReloadExtensions(req IpcRequest) []byte {
	b.refreshPendingCorrelations()

	rawFilter := strings.TrimSpace(strings.ToLower(req.Browser))
	isWildcard := rawFilter == "" || rawFilter == "any" || rawFilter == "all" || rawFilter == "*"

	matchedSlots, err := MatchSlots(req.Browser, b.allSlots(), true)
	if err != nil {
		if isWildcard {
			out, _ := json.Marshal(map[string]interface{}{
				"requested": 0,
				"reloaded":  0,
				"failed":    0,
				"results":   []ReloadSlotOutcome{},
			})
			return out
		}
		errStr := err.Error()
		switch {
		case strings.HasPrefix(errStr, string(ErrProfileNotFound)):
			out, _ := json.Marshal(map[string]interface{}{
				"error": map[string]interface{}{
					"code":    string(ErrProfileNotFound),
					"message": errStr,
				},
			})
			return out
		case strings.HasPrefix(errStr, string(ErrAmbiguousProfile)):
			out, _ := json.Marshal(map[string]interface{}{
				"error": map[string]interface{}{
					"code":    string(ErrAmbiguousProfile),
					"message": errStr,
				},
			})
			return out
		default:
			return b.browserUnavailableErr(req.Browser)
		}
	}

	delayMs := 50
	if req.Params != nil {
		switch v := req.Params["delay_ms"].(type) {
		case float64:
			delayMs = int(v)
		case int:
			delayMs = v
		}
	}

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 3000
	}

	sendReq := IpcRequest{
		Action:    "send",
		Method:    "Mod.reloadSelf",
		Params:    map[string]interface{}{"delay_ms": delayMs},
		TimeoutMs: timeoutMs,
	}

	outcomes := make([]ReloadSlotOutcome, len(matchedSlots))
	var wg sync.WaitGroup
	for i, s := range matchedSlots {
		wg.Add(1)
		go func(idx int, slot *BrowserSlot) {
			defer wg.Done()
			meta := slot.Meta()
			outcome := ReloadSlotOutcome{
				SlotID:            meta.SlotID,
				InstanceID:        meta.InstanceID,
				BrowserBrand:      meta.BrowserBrand,
				ProfileName:       meta.ProfileName,
				PreviousBuildHash: meta.BuildHash,
			}

			raw := b.sendToSingleSlot(slot, sendReq)
			var parsed map[string]interface{}
			if err := json.Unmarshal(raw, &parsed); err != nil || parsed == nil {
				outcome.Status = "error"
				outcome.Error = "invalid response from extension slot"
				outcomes[idx] = outcome
				return
			}

			if errObj, hasErr := parsed["error"].(map[string]interface{}); hasErr && errObj != nil {
				errMsg, _ := errObj["message"].(string)
				if errMsg == "" {
					errMsg = fmt.Sprintf("%v", errObj)
				}
				if isUnsupportedReloadError(errObj, errMsg) {
					outcome.Status = "unsupported"
				} else {
					outcome.Status = "error"
				}
				outcome.Error = errMsg
				outcomes[idx] = outcome
				return
			}

			outcome.Status = "reloading"
			outcomes[idx] = outcome
		}(i, s)
	}
	wg.Wait()

	reloaded := 0
	failed := 0
	for _, o := range outcomes {
		if o.Status == "reloading" {
			reloaded++
		} else {
			failed++
		}
	}

	out, _ := json.Marshal(map[string]interface{}{
		"requested": len(matchedSlots),
		"reloaded":  reloaded,
		"failed":    failed,
		"results":   outcomes,
	})
	return out
}

func (b *Broker) browserUnavailableErr(browser string) []byte {
	if browser == "" {
		browser = "any"
	}
	out, _ := json.Marshal(map[string]interface{}{
		"error": map[string]interface{}{
			"code":    "BROWSER_UNAVAILABLE",
			"message": fmt.Sprintf("BROWSER_UNAVAILABLE: No browser extension is connected for '%s'. Load the modcdp extension in Chrome and ensure it shows 'Connected'.", browser),
		},
	})
	return out
}

// Stop gracefully shuts down the broker.
func (b *Broker) Stop() {
	b.cancel()

	// Notify all in-flight requests
	stopErr, _ := json.Marshal(map[string]interface{}{
		"error": map[string]interface{}{"code": "SESSION_STALE", "message": "Broker stopping"},
	})
	b.reqMu.Lock()
	for id, req := range b.pendingReq {
		select {
		case req.ch <- stopErr:
		default:
		}
		delete(b.pendingReq, id)
	}
	b.reqMu.Unlock()

	// Close all connected WS slots
	for _, slot := range b.allSlots() {
		slot.mu.Lock()
		ws := slot.ws
		slot.ws = nil
		slot.state = StateDisconnected
		slot.mu.Unlock()
		if ws != nil {
			_ = ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(1001, "server_stopping"), time.Now().Add(time.Second))
			_ = ws.Close()
		}
	}

	if b.mainServer != nil {
		b.mainServer.Close()
	}
	if b.devServer != nil {
		b.devServer.Close()
	}
	if b.ipcListener != nil {
		b.ipcListener.Close()
	}
	socketPath := b.cfg.SocketPath
	if socketPath == "" {
		socketPath = BrokerSockPath
	}
	os.Remove(socketPath)
	fmt.Println("[Broker] Stopped")
}

// SocketPath returns the Unix socket path used by this broker.
func (b *Broker) SocketPath() string {
	if b.cfg.SocketPath != "" {
		return b.cfg.SocketPath
	}
	return BrokerSockPath
}
