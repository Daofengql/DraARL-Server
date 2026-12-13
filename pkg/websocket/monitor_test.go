package websocket

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"draarl/internal/interfaces"
	"draarl/internal/protocol"
	"draarl/internal/publicmonitor"

	"github.com/gorilla/websocket"
)

func withMonitorPolicyLoader(t *testing.T, fn func(context.Context) (publicmonitor.RuntimePolicy, error)) {
	t.Helper()
	monitorPolicyLoaderMu.Lock()
	prev := monitorPolicyLoader
	monitorPolicyLoader = fn
	monitorPolicyLoaderMu.Unlock()
	t.Cleanup(func() {
		monitorPolicyLoaderMu.Lock()
		monitorPolicyLoader = prev
		monitorPolicyLoaderMu.Unlock()
	})
}

func startMonitorTestServer(t *testing.T, manager *WSConnectionManager) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientIP := r.Header.Get("X-Test-Client-IP")
		handleMonitorWebSocketWithManager(w, r, clientIP, manager)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func dialMonitorWS(t *testing.T, srv *httptest.Server, query string, clientIP string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/monitor"
	if query != "" {
		wsURL += "?" + query
	}
	headers := http.Header{}
	if clientIP != "" {
		headers.Set("X-Test-Client-IP", clientIP)
	}
	return websocket.DefaultDialer.Dial(wsURL, headers)
}

func readJSONControl(t *testing.T, conn *websocket.Conn) map[string]interface{} {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("failed to read control message: %v", err)
	}
	if msgType != websocket.TextMessage {
		t.Fatalf("expected text message, got type %d", msgType)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("failed to decode control JSON %q: %v", string(raw), err)
	}
	return out
}

func TestMonitorWSRejectsDisabledAndEnforcesCapacityAndPerIPLimits(t *testing.T) {
	manager := NewWSConnectionManager()
	var policyMu sync.RWMutex
	policy := publicmonitor.RuntimePolicy{
		Enabled:             false,
		MaxConnections:      2,
		MaxConnectionsPerIP: 1,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999, 1001}},
		},
	}
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		policyMu.RLock()
		defer policyMu.RUnlock()
		return policy, nil
	})
	srv := startMonitorTestServer(t, manager)

	// 1. Disabled -> 403
	_, resp, err := dialMonitorWS(t, srv, "", "10.0.0.1")
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when disabled, got resp=%v err=%v", resp, err)
	}

	// Enable monitor
	policyMu.Lock()
	policy.Enabled = true
	policyMu.Unlock()

	// 2. First connection from IP 10.0.0.1 succeeds (and ignores arbitrary group_ids param)
	conn1, _, err := dialMonitorWS(t, srv, "board_id=board-1&group_ids=2,3,9999", "10.0.0.1")
	if err != nil {
		t.Fatalf("first monitor connect failed: %v", err)
	}
	defer func() { _ = conn1.Close() }()

	ctrl1 := readJSONControl(t, conn1)
	if ctrl1["type"] != "board_updated" {
		t.Fatalf("expected board_updated, got %#v", ctrl1)
	}
	data1 := ctrl1["data"].(map[string]interface{})
	if data1["board_id"] != "board-1" {
		t.Fatalf("unexpected board_id: %#v", data1)
	}
	// Verify isolation from authenticated online devices
	if manager.GetOnlineCount() != 0 || len(manager.GetDevicesByGroup(999)) != 0 || manager.GetMonitorCount() != 1 {
		t.Fatalf("isolation violated: online=%d group999=%d monitors=%d",
			manager.GetOnlineCount(), len(manager.GetDevicesByGroup(999)), manager.GetMonitorCount())
	}

	// 3. Second connection from same IP 10.0.0.1 exceeds per-IP limit (1) -> 429
	_, resp, err = dialMonitorWS(t, srv, "", "10.0.0.1")
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on per-IP limit, got resp=%v err=%v", resp, err)
	}

	// 4. Connection from different IP 10.0.0.2 succeeds
	conn2, _, err := dialMonitorWS(t, srv, "board_id=unknown-falls-back", "10.0.0.2")
	if err != nil {
		t.Fatalf("second IP monitor connect failed: %v", err)
	}
	defer func() { _ = conn2.Close() }()
	_ = readJSONControl(t, conn2)

	// 5. Third connection from IP 10.0.0.3 exceeds global limit (2) -> 503
	_, resp, err = dialMonitorWS(t, srv, "", "10.0.0.3")
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on global capacity limit, got resp=%v err=%v", resp, err)
	}
}

func TestMonitorWSBlocksBinaryUplinkAndSupportsBoardSwitch(t *testing.T) {
	manager := NewWSConnectionManager()
	policy := publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 5,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-a", Name: "分组A", GroupIDs: []int{999}},
			{ID: "board-b", Name: "分组B", GroupIDs: []int{1002}},
		},
	}
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		return policy, nil
	})
	srv := startMonitorTestServer(t, manager)

	conn, _, err := dialMonitorWS(t, srv, "board_id=board-a", "10.1.0.1")
	if err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = readJSONControl(t, conn)

	// Switch to invalid board -> error frame, stays connected on board-a
	if err := conn.WriteJSON(map[string]string{"type": "select_board", "board_id": "invalid"}); err != nil {
		t.Fatalf("write invalid select_board failed: %v", err)
	}
	errCtrl := readJSONControl(t, conn)
	if errCtrl["type"] != "error" || errCtrl["error"] != "board_not_found" {
		t.Fatalf("expected board_not_found error, got %#v", errCtrl)
	}

	// Switch to valid board-b -> board_updated
	if err := conn.WriteJSON(map[string]string{"type": "select_board", "board_id": "board-b"}); err != nil {
		t.Fatalf("write select_board failed: %v", err)
	}
	swCtrl := readJSONControl(t, conn)
	if swCtrl["type"] != "board_updated" {
		t.Fatalf("expected board_updated, got %#v", swCtrl)
	}
	if len(manager.GetMonitorConnsByGroup(999)) != 0 || len(manager.GetMonitorConnsByGroup(1002)) != 1 {
		t.Fatalf("board index not updated: g999=%d g1002=%d",
			len(manager.GetMonitorConnsByGroup(999)), len(manager.GetMonitorConnsByGroup(1002)))
	}

	// Send binary voice packet -> rejected and closed with ClosePolicyViolation (1008)
	beforeRejects := monitorUplinkRejected.Load()
	voiceUplink := protocol.EncodeDraARLv1("hacker", "pass1234", 7, protocol.DraARLTypeOpus16K, protocol.DraARLDevModelBrowser, 0, "BG7BAD", []byte{0x80, 0x01})
	if err := conn.WriteMessage(websocket.BinaryMessage, voiceUplink); err != nil {
		t.Fatalf("write binary uplink failed: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, readErr := conn.ReadMessage()
	if readErr == nil {
		t.Fatal("expected connection to be closed on binary uplink")
	}
	if !websocket.IsCloseError(readErr, websocket.ClosePolicyViolation) {
		t.Fatalf("expected ClosePolicyViolation (1008), got %T %v", readErr, readErr)
	}
	if monitorUplinkRejected.Load() <= beforeRejects {
		t.Fatal("expected monitorUplinkRejected counter to increment")
	}
}

func TestBroadcastToMonitorsSanitizesDeduplicatesAndSkipsText(t *testing.T) {
	wsFramesCopied.Store(0)
	manager := NewWSConnectionManager()
	adapter := &WSManagerAdapter{manager: manager}

	// One authenticated device + two monitor connections (monitor 1 subscribes to both linked groups 999 & 1001).
	authDev := &WSDevice{
		UserID: 1, SSID: 105, SessionID: "auth-1", GroupID: 999, RxGroupIDs: []int{999, 1001},
		DeviceType: DeviceTypeGhost, IsOnline: true, writeCh: newWriteQueue(4),
	}
	manager.addToGlobalGroupIndex(999, "auth-1", authDev)
	manager.addToGlobalGroupIndex(1001, "auth-1", authDev)

	mon1 := &MonitorConn{ID: "mon-1", ClientIP: "10.2.0.1", BoardID: "b1", RxGroupIDs: []int{999, 1001}, writeCh: newWriteQueue(4)}
	mon2 := &MonitorConn{ID: "mon-2", ClientIP: "10.2.0.2", BoardID: "b1", RxGroupIDs: []int{1001}, writeCh: newWriteQueue(4)}
	manager.RegisterMonitorConn(mon1, nil)
	manager.RegisterMonitorConn(mon2, nil)

	// 1. Type 4 TextMessage: authenticated device gets it, monitors MUST skip it.
	textPacket := protocol.EncodeDraARLv1("secretuser", "pw123456", 105, protocol.DraARLTypeTextMessage, protocol.DraARLDevModelBrowser, 0, "BG7TXT", []byte("private text"))
	adapter.BroadcastToGroups([]int{999, 1001}, textPacket, websocket.BinaryMessage, interfaces.WSBroadcastFilter{SourceGroupID: 999})
	if authDev.writeCh.length() != 1 {
		t.Fatalf("expected auth device to receive text packet, got %d", authDev.writeCh.length())
	}
	if mon1.writeCh.length() != 0 || mon2.writeCh.length() != 0 {
		t.Fatalf("monitors must ignore Type 4 text messages, got mon1=%d mon2=%d", mon1.writeCh.length(), mon2.writeCh.length())
	}
	drainWriteRequests(authDev.writeCh)

	// 2. Type 5 Voice packet across linked domain [999, 1001]:
	// mon1 subscribed to both 999 and 1001 must receive ONLY 1 frame, shared with mon2, sanitized!
	voicePacket := protocol.EncodeDraARLv1("secretuser", "pw123456", 7, protocol.DraARLTypeOpus16K, protocol.DraARLDevModelBoxV1RF, 0, "BG7VCE", []byte{0x80, 0xaa, 0xbb})
	adapter.BroadcastToGroups([]int{999, 1001}, voicePacket, websocket.BinaryMessage, interfaces.WSBroadcastFilter{SourceGroupID: 999})

	if authDev.writeCh.length() != 1 {
		t.Fatalf("auth device should receive 1 voice frame, got %d", authDev.writeCh.length())
	}
	if mon1.writeCh.length() != 1 || mon2.writeCh.length() != 1 {
		t.Fatalf("expected deduplicated 1 voice frame per monitor, got mon1=%d mon2=%d", mon1.writeCh.length(), mon2.writeCh.length())
	}

	authReq, _ := authDev.writeCh.pop()
	mon1Req, _ := mon1.writeCh.pop()
	mon2Req, _ := mon2.writeCh.pop()
	defer authReq.payload.release()
	defer mon1Req.payload.release()
	defer mon2Req.payload.release()

	// Monitors must share a single sanitized payload, distinct from authenticated payload.
	if mon1Req.payload != mon2Req.payload {
		t.Fatal("monitor connections did not share a single sanitized payload")
	}
	if mon1Req.payload == authReq.payload {
		t.Fatal("monitor payload must be separate from authenticated payload")
	}

	// Authenticated payload still contains username; monitor payload has username & password zeroed.
	var authPkt, monPkt protocol.DraARLv1Packet
	if err := authPkt.Decode(authReq.payload.data); err != nil {
		t.Fatalf("decode auth packet failed: %v", err)
	}
	if err := monPkt.Decode(mon1Req.payload.data); err != nil {
		t.Fatalf("decode monitor packet failed: %v", err)
	}
	if authPkt.Username != "secretuser" {
		t.Fatalf("expected auth packet to keep username, got %q", authPkt.Username)
	}
	if monPkt.Username != "" || monPkt.DevicePassword != "" {
		t.Fatalf("monitor packet leaked credentials: user=%q pw=%q", monPkt.Username, monPkt.DevicePassword)
	}
	if monPkt.CallSign != "BG7VCE" || monPkt.SSID != 7 || !bytes.Equal(monPkt.DATA, []byte{0x80, 0xaa, 0xbb}) {
		t.Fatalf("monitor packet altered voice metadata/payload: %#v", monPkt)
	}
	if binary.BigEndian.Uint32(mon1Req.payload.data[protocol.DraARLv1ReservedOffset:protocol.DraARLv1HeaderSize]) != 999 {
		t.Fatal("monitor packet missing SourceGroupID=999")
	}
}

func TestReconcileMonitorConnectionsUpdatesAndDisconnectsOnDisable(t *testing.T) {
	manager := NewWSConnectionManager()
	policy := publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 5,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999, 1001}},
		},
	}
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		return policy, nil
	})
	srv := startMonitorTestServer(t, manager)

	conn, _, err := dialMonitorWS(t, srv, "board_id=board-1", "10.3.0.1")
	if err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = readJSONControl(t, conn)

	// 1. Group 1001 becomes private/disabled -> reconcile trims subscription & pushes board_updated
	manager.ReconcileMonitorConnections(publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 5,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999}},
		},
	})

	updated := readJSONControl(t, conn)
	if updated["type"] != "board_updated" {
		t.Fatalf("expected board_updated after trim, got %#v", updated)
	}
	rawIDs := updated["data"].(map[string]interface{})["group_ids"].([]interface{})
	gotIDs := make([]int, len(rawIDs))
	for i, v := range rawIDs {
		gotIDs[i] = int(v.(float64))
	}
	if !slices.Equal(gotIDs, []int{999}) {
		t.Fatalf("expected trimmed group_ids [999], got %v", gotIDs)
	}
	if len(manager.GetMonitorConnsByGroup(1001)) != 0 || len(manager.GetMonitorConnsByGroup(999)) != 1 {
		t.Fatalf("group index not trimmed: g1001=%d g999=%d",
			len(manager.GetMonitorConnsByGroup(1001)), len(manager.GetMonitorConnsByGroup(999)))
	}

	// 2. Admin disables public monitor -> immediate disconnect with 1008 monitor_disabled
	manager.ReconcileMonitorConnections(publicmonitor.RuntimePolicy{Enabled: false})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, readErr := conn.ReadMessage()
	if !websocket.IsCloseError(readErr, websocket.ClosePolicyViolation) {
		t.Fatalf("expected ClosePolicyViolation on disable, got %v", readErr)
	}
	if manager.GetMonitorCount() != 0 {
		t.Fatalf("expected 0 active monitor connections after disable, got %d", manager.GetMonitorCount())
	}
}

func TestReconcileMonitorConnectionsTrimsCapacityLimitsAndRemovedBoards(t *testing.T) {
	manager := NewWSConnectionManager()
	policy := publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 5,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999}},
			{ID: "board-2", Name: "副屏", GroupIDs: []int{1001}},
		},
	}
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		return policy, nil
	})
	srv := startMonitorTestServer(t, manager)

	c1, _, err := dialMonitorWS(t, srv, "board_id=board-1", "10.4.0.1")
	if err != nil {
		t.Fatalf("c1 dial failed: %v", err)
	}
	defer func() { _ = c1.Close() }()
	_ = readJSONControl(t, c1)

	// Verify JSON ping/pong keepalive
	if err := c1.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatalf("ping write failed: %v", err)
	}
	pong := readJSONControl(t, c1)
	if pong["type"] != "pong" {
		t.Fatalf("expected pong, got %#v", pong)
	}

	c2, _, err := dialMonitorWS(t, srv, "board_id=board-1", "10.4.0.1")
	if err != nil {
		t.Fatalf("c2 dial failed: %v", err)
	}
	defer func() { _ = c2.Close() }()
	_ = readJSONControl(t, c2)

	c3, _, err := dialMonitorWS(t, srv, "board_id=board-2", "10.4.0.2")
	if err != nil {
		t.Fatalf("c3 dial failed: %v", err)
	}
	defer func() { _ = c3.Close() }()
	_ = readJSONControl(t, c3)

	// Remove board-2 AND reduce per-IP limit to 1 -> c3 (board_unavailable) & c2 (per-IP excess) must disconnect; c1 stays alive!
	manager.ReconcileMonitorConnections(publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 1,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999}},
		},
	})

	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := c2.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatalf("expected c2 closed by per-IP reduction, got %v", err)
	}
	_ = c3.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := c3.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatalf("expected c3 closed by board removal, got %v", err)
	}
	if manager.GetMonitorCount() != 1 || manager.GetMonitorCountByIP("10.4.0.1") != 1 {
		t.Fatalf("unexpected remaining monitors: total=%d ip=%d", manager.GetMonitorCount(), manager.GetMonitorCountByIP("10.4.0.1"))
	}
	// c1 still responds to ping
	if err := c1.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatalf("c1 ping after reconcile failed: %v", err)
	}
	if got := readJSONControl(t, c1); got["type"] != "pong" {
		t.Fatalf("expected c1 pong after reconcile, got %#v", got)
	}
}

func TestMonitorControlRateLimitProtectsAgainstSelectBoardSpam(t *testing.T) {
	manager := NewWSConnectionManager()
	policy := publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 5,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-a", Name: "分组A", GroupIDs: []int{999}},
			{ID: "board-b", Name: "分组B", GroupIDs: []int{1001}},
		},
	}
	var loaderCalls atomic.Int32
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		loaderCalls.Add(1)
		return policy, nil
	})
	srv := startMonitorTestServer(t, manager)

	conn, _, err := dialMonitorWS(t, srv, "board_id=board-a", "10.5.0.1")
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = readJSONControl(t, conn)

	rateLimited := 0
	for i := 0; i < 15; i++ {
		target := "board-a"
		if i%2 == 0 {
			target = "board-b"
		}
		if err := conn.WriteJSON(map[string]string{"type": "select_board", "board_id": target}); err != nil {
			t.Fatalf("write select_board %d failed: %v", i, err)
		}
		reply := readJSONControl(t, conn)
		if reply["type"] == "error" && reply["error"] == "rate_limited" {
			rateLimited++
		}
	}
	if rateLimited < 4 {
		t.Fatalf("expected burst select_board spam to trigger rate_limited at least 4 times, got %d", rateLimited)
	}
	if calls := loaderCalls.Load(); calls > 12 {
		t.Fatalf("expected policy loader to be shielded by rate limiter (<=12 calls), got %d", calls)
	}
}

func TestReconcileMonitorConnectionsNonBlockingWhenVoiceQueueFull(t *testing.T) {
	manager := NewWSConnectionManager()
	queue := newWriteQueue(writeChSize)
	voicePayload := newSharedWritePayload(protocol.EncodeDraARLv1("", "", 7, protocol.DraARLTypeOpus16K, protocol.DraARLDevModelBoxV1RF, 0, "BG7TST", []byte{0x80, 0x01}))
	defer voicePayload.release()

	mc := &MonitorConn{
		ID:         "mon-stalled",
		ClientIP:   "10.6.0.1",
		BoardID:    "board-1",
		RxGroupIDs: []int{999, 1001},
		writeCh:    queue,
	}
	manager.RegisterMonitorConn(mc, nil)

	// Fill entire write queue with voice frames and leave no writer draining it.
	for i := 0; i < writeChSize; i++ {
		if !mc.asyncWriteShared(websocket.BinaryMessage, voicePayload) {
			t.Fatalf("expected voice frame %d to enqueue", i)
		}
	}
	if queue.length() != writeChSize {
		t.Fatalf("expected full queue length=%d, got %d", writeChSize, queue.length())
	}

	start := time.Now()
	manager.ReconcileMonitorConnections(publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 3,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999}},
		},
	})
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("ReconcileMonitorConnections blocked on full voice queue (%v)", elapsed)
	}

	foundBoardUpdated := false
	for {
		req, ok := queue.pop()
		if !ok {
			break
		}
		if req.messageType == websocket.TextMessage && strings.Contains(string(req.payload.data), `"type":"board_updated"`) {
			foundBoardUpdated = true
		}
		req.payload.release()
	}
	if !foundBoardUpdated {
		t.Fatal("expected board_updated control frame to evict voice and be enqueued")
	}
}

func TestMonitorHandshakeClosesReconcileTOCTOUWindow(t *testing.T) {
	manager := NewWSConnectionManager()
	var policyMu sync.RWMutex
	enabled := true
	inHandshake := make(chan struct{}, 1)
	releaseHandshake := make(chan struct{})

	var calls atomic.Int32
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		n := calls.Add(1)
		policyMu.RLock()
		isEnabled := enabled
		policyMu.RUnlock()
		if n == 1 {
			inHandshake <- struct{}{}
			<-releaseHandshake
		}
		return publicmonitor.RuntimePolicy{
			Enabled:             isEnabled,
			MaxConnections:      10,
			MaxConnectionsPerIP: 3,
			MaxGroupsPerBoard:   8,
			Boards: []publicmonitor.RuntimeBoard{
				{ID: "board-1", Name: "主屏", GroupIDs: []int{999}},
			},
		}, nil
	})
	srv := startMonitorTestServer(t, manager)

	type dialRes struct {
		conn *websocket.Conn
		err  error
	}
	done := make(chan dialRes, 1)
	go func() {
		conn, _, err := dialMonitorWS(t, srv, "board_id=board-1", "10.7.0.1")
		done <- dialRes{conn: conn, err: err}
	}()

	<-inHandshake
	// Admin disables public monitor while handshake is in flight (activeCount is still 0!).
	policyMu.Lock()
	enabled = false
	policyMu.Unlock()
	manager.ReconcileMonitorConnections(publicmonitor.RuntimePolicy{Enabled: false})
	close(releaseHandshake)

	res := <-done
	if res.err != nil {
		return // Rejected before upgrade is also safe
	}
	defer func() { _ = res.conn.Close() }()
	_ = res.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, readErr := res.conn.ReadMessage()
	if !websocket.IsCloseError(readErr, websocket.ClosePolicyViolation) {
		t.Fatalf("expected in-flight handshake to be closed with 1008 after concurrent disable, got %v", readErr)
	}
	if manager.GetMonitorCount() != 0 {
		t.Fatalf("expected 0 active monitors after TOCTOU reconcile, got %d", manager.GetMonitorCount())
	}
}

func TestMonitorConcurrentHandshakesRespectExactLimits(t *testing.T) {
	manager := NewWSConnectionManager()
	policy := publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      5,
		MaxConnectionsPerIP: 2,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999}},
		},
	}
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		return policy, nil
	})
	srv := startMonitorTestServer(t, manager)

	const workers = 24
	var wg sync.WaitGroup
	var mu sync.Mutex
	var conns []*websocket.Conn
	perIPSuccess := make(map[string]int)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		ip := "10.8.0." + strconv.Itoa((i%6)+1)
		go func(clientIP string) {
			defer wg.Done()
			conn, resp, err := dialMonitorWS(t, srv, "board_id=board-1", clientIP)
			if err != nil {
				if resp != nil && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable {
					t.Errorf("unexpected HTTP status on rejected concurrent dial: %d", resp.StatusCode)
				}
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			perIPSuccess[clientIP]++
			mu.Unlock()
		}(ip)
	}
	wg.Wait()

	if len(conns) != 5 {
		t.Fatalf("expected exactly 5 accepted monitor connections under global cap 5, got %d", len(conns))
	}
	for ip, count := range perIPSuccess {
		if count > 2 {
			t.Fatalf("IP %s exceeded per-IP cap 2 with %d connections", ip, count)
		}
	}
	for _, conn := range conns {
		_ = conn.Close()
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if manager.GetMonitorCount() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if manager.GetMonitorCount() != 0 {
		t.Fatalf("expected all monitor connections to unregister cleanly, remaining=%d", manager.GetMonitorCount())
	}
}

func TestWriteQueueRewindsBackingWithoutDrift(t *testing.T) {
	q := newWriteQueue(8)
	initialBackingPtr := &q.backing[0]

	// Pattern 1: repeated push/pop draining to empty
	for i := 0; i < 200; i++ {
		req := &writeRequest{messageType: websocket.TextMessage}
		if ok, _ := q.tryPush(req, false); !ok {
			t.Fatalf("push %d failed", i)
		}
		got, ok := q.pop()
		if !ok || got != req {
			t.Fatalf("pop %d mismatch", i)
		}
	}

	// Pattern 2: steady backlog of 2 items while streaming 200 items (forces rewind without emptying)
	q.tryPush(&writeRequest{messageType: websocket.TextMessage}, false)
	q.tryPush(&writeRequest{messageType: websocket.TextMessage}, false)
	for i := 0; i < 200; i++ {
		req := &writeRequest{messageType: websocket.TextMessage}
		if ok, _ := q.tryPush(req, false); !ok {
			t.Fatalf("sliding push %d failed", i)
		}
		if _, ok := q.pop(); !ok {
			t.Fatalf("sliding pop %d failed", i)
		}
	}
	for q.length() > 0 {
		q.pop()
	}
	if &q.backing[0] != initialBackingPtr {
		t.Fatal("writeQueue backing slice unexpectedly reallocated")
	}
}

func TestReconcileAndNotifyMonitorConnectionsSyncsMetadataWithoutDisconnecting(t *testing.T) {
	manager := NewWSConnectionManager()
	policy := publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 5,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏", GroupIDs: []int{999}},
			{ID: "board-2", Name: "副屏", GroupIDs: []int{1001}},
		},
	}
	withMonitorPolicyLoader(t, func(context.Context) (publicmonitor.RuntimePolicy, error) {
		return policy, nil
	})
	srv := startMonitorTestServer(t, manager)

	c1, _, err := dialMonitorWS(t, srv, "board_id=board-1", "10.6.0.1")
	if err != nil {
		t.Fatalf("c1 dial failed: %v", err)
	}
	defer func() { _ = c1.Close() }()
	_ = readJSONControl(t, c1)

	c2, _, err := dialMonitorWS(t, srv, "board_id=board-2", "10.6.0.2")
	if err != nil {
		t.Fatalf("c2 dial failed: %v", err)
	}
	defer func() { _ = c2.Close() }()
	_ = readJSONControl(t, c2)

	// Rename board-1 (group list [999] unchanged) while modifying board-2 groups and adding board-3:
	// - c1 (on unchanged-group board-1) must receive config_changed so tabs/names refresh live
	// - c2 (on modified board-2) must receive board_updated (and no duplicate config_changed)
	manager.ReconcileAndNotifyMonitorConnections(publicmonitor.RuntimePolicy{
		Enabled:             true,
		MaxConnections:      10,
		MaxConnectionsPerIP: 5,
		MaxGroupsPerBoard:   8,
		Boards: []publicmonitor.RuntimeBoard{
			{ID: "board-1", Name: "主屏-已改名", GroupIDs: []int{999}},
			{ID: "board-2", Name: "副屏", GroupIDs: []int{1001, 1002}},
			{ID: "board-3", Name: "新看板", GroupIDs: []int{1003}},
		},
	})

	msg1 := readJSONControl(t, c1)
	if msg1["type"] != "config_changed" {
		t.Fatalf("expected c1 config_changed for board rename/add, got %#v", msg1)
	}

	msg2 := readJSONControl(t, c2)
	if msg2["type"] != "board_updated" {
		t.Fatalf("expected c2 board_updated for changed group list, got %#v", msg2)
	}
	if err := c2.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatalf("c2 ping write failed: %v", err)
	}
	if pong2 := readJSONControl(t, c2); pong2["type"] != "pong" {
		t.Fatalf("expected immediate pong without duplicate config_changed on c2, got %#v", pong2)
	}
}
