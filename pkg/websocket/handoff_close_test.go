package websocket

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"draarl/internal/protocol"
	"github.com/gorilla/websocket"
)

func TestCloseAllForHandoffSendsGoingAway(t *testing.T) {
	manager := NewWSConnectionManager()
	upgrader := websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}

	deviceReady := make(chan struct{})
	monitorReady := make(chan struct{})
	var devCloseCh, monCloseCh chan struct{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		switch r.URL.Path {
		case "/device":
			dev := manager.RegisterConnection(conn)
			dev.SessionID = "sess-handoff-1"
			dev.DevModel = protocol.DraARLDevModelBrowser
			dev.GroupID = 1000
			dev.RxGroupIDs = []int{1000}
			if err := manager.RegisterGhostDevice(dev, 7, "alice", "BG5ALI", "Alice", protocol.SSIDGhostWeb); err != nil {
				t.Errorf("RegisterGhostDevice failed: %v", err)
			}
			dev.StartWriter()
			dev.writeMu.Lock()
			devCloseCh = dev.closeCh
			dev.writeMu.Unlock()
			close(deviceReady)
		case "/monitor":
			mc := &MonitorConn{
				ID:          "mon-handoff-1",
				ClientIP:    "127.0.0.1",
				Conn:        conn,
				ConnectTime: time.Now(),
				BoardID:     "default",
				RxGroupIDs:  []int{1000},
			}
			manager.RegisterMonitorConn(mc, nil)
			mc.StartWriter()
			mc.writeMu.Lock()
			monCloseCh = mc.closeCh
			mc.writeMu.Unlock()
			close(monitorReady)
		}
	}))
	defer srv.Close()

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	devConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/device", nil)
	if err != nil {
		t.Fatalf("dial /device failed: %v", err)
	}
	defer func() { _ = devConn.Close() }()

	monConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/monitor", nil)
	if err != nil {
		t.Fatalf("dial /monitor failed: %v", err)
	}
	defer func() { _ = monConn.Close() }()

	<-deviceReady
	<-monitorReady

	if got := manager.GetOnlineCount(); got != 1 {
		t.Fatalf("expected 1 online device before handoff, got %d", got)
	}
	if got := manager.GetMonitorCount(); got != 1 {
		t.Fatalf("expected 1 monitor conn before handoff, got %d", got)
	}

	closed := manager.CloseAllForHandoff("server_hot_reload")
	if closed != 2 {
		t.Fatalf("expected CloseAllForHandoff to close 2 connections, got %d", closed)
	}

	if got := manager.GetOnlineCount(); got != 0 {
		t.Fatalf("expected 0 online devices after handoff, got %d", got)
	}
	if got := manager.GetMonitorCount(); got != 0 {
		t.Fatalf("expected 0 monitor conns after handoff, got %d", got)
	}

	assertGoingAway := func(name string, conn *websocket.Conn) {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, _, readErr := conn.ReadMessage()
		if !websocket.IsCloseError(readErr, websocket.CloseGoingAway) {
			t.Fatalf("%s expected CloseGoingAway error, got: %v", name, readErr)
		}
		closeErr, ok := readErr.(*websocket.CloseError)
		if !ok || closeErr.Text != "server_hot_reload" {
			t.Fatalf("%s expected close text server_hot_reload, got: %+v", name, readErr)
		}
	}

	assertGoingAway("device", devConn)
	assertGoingAway("monitor", monConn)

	// Wait for both writer loops to finish draining metrics before returning,
	// so trailing wsWritesDrained updates cannot leak into later package tests.
	for _, entry := range []struct {
		name string
		ch   chan struct{}
	}{
		{name: "device", ch: devCloseCh},
		{name: "monitor", ch: monCloseCh},
	} {
		select {
		case <-entry.ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s writer loop did not exit after CloseAllForHandoff", entry.name)
		}
	}
}
