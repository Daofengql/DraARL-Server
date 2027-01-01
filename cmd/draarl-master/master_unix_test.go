//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"draarl/internal/hotreload"
)

type helperSpec struct {
	Version          string `json:"version"`
	FailStandby      bool   `json:"fail_standby"`
	FailActivate     bool   `json:"fail_activate"`
	FailHealthStatus int    `json:"fail_health_status"`
}

func TestHelperMasterProcess(t *testing.T) {
	if os.Getenv("DRAARL_TEST_HELPER_MASTER") != "1" {
		return
	}
	rollbackGraceMS := 20000
	if raw := strings.TrimSpace(os.Getenv("DRAARL_TEST_ROLLBACK_GRACE_MS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			rollbackGraceMS = parsed
		}
	}
	opts := cliOptions{
		workerBin:         os.Getenv("DRAARL_TEST_WORKER_BIN"),
		workerArgs:        os.Getenv("DRAARL_TEST_WORKER_ARGS"),
		ctlSock:           os.Getenv("DRAARL_TEST_CTL_SOCK"),
		ctlMode:           0o600,
		httpAddrOverride:  os.Getenv("DRAARL_TEST_HTTP_ADDR"),
		udpAddrOverride:   os.Getenv("DRAARL_TEST_UDP_ADDR"),
		standbyTimeoutMS:  5000,
		releaseTimeoutMS:  5000,
		activateTimeoutMS: 5000,
		healthAttempts:    10,
		healthIntervalMS:  20,
		stabilityDelayMS:  50,
		drainTimeoutMS:    2000,
		rollbackGraceMS:   rollbackGraceMS,
	}
	if err := serveMasterDaemon(opts); err != nil {
		fmt.Fprintf(os.Stderr, "helper master failed: %v\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestHelperWorkerProcess(t *testing.T) {
	if os.Getenv("DRAARL_TEST_HELPER_WORKER") != "1" {
		return
	}
	specPath := os.Getenv("DRAARL_TEST_SPEC_FILE")
	rawSpec, err := os.ReadFile(specPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read spec: %v\n", err)
		os.Exit(2)
	}
	var spec helperSpec
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		fmt.Fprintf(os.Stderr, "parse spec: %v\n", err)
		os.Exit(2)
	}
	handoff, ok, err := hotreload.FromEnv()
	if err != nil || !ok {
		fmt.Fprintf(os.Stderr, "hotreload.FromEnv ok=%t err=%v\n", ok, err)
		os.Exit(2)
	}
	defer func() { _ = handoff.Close() }()

	if handoff.Mode == hotreload.ModeStandby {
		if spec.FailStandby {
			_ = handoff.Control.Send(hotreload.ControlMessage{Type: hotreload.MsgError, Error: "injected standby failure"})
			os.Exit(3)
		}
		if err := handoff.Control.Send(hotreload.ControlMessage{Type: hotreload.MsgStandbyReady, Version: spec.Version}); err != nil {
			os.Exit(3)
		}
		msg, err := handoff.Control.Receive()
		if err != nil || msg.Type != hotreload.MsgActivate {
			os.Exit(0)
		}
		if spec.FailActivate {
			_ = handoff.Control.Send(hotreload.ControlMessage{Type: hotreload.MsgError, Error: "injected activate failure"})
			os.Exit(4)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if spec.FailHealthStatus != 0 {
			w.WriteHeader(spec.FailHealthStatus)
			_, _ = w.Write([]byte(`{"status":"degraded"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/api/platform/info", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"data":{"version":"%s"}}`, spec.Version)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(handoff.TCPListener) }()

	udpStop := make(chan struct{})
	go func() {
		buf := make([]byte, 2048)
		for {
			_ = handoff.UDPConn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			n, addr, readErr := handoff.UDPConn.ReadFromUDP(buf)
			select {
			case <-udpStop:
				return
			default:
			}
			if readErr != nil {
				continue
			}
			reply := fmt.Sprintf("%s:%s", spec.Version, string(buf[:n]))
			_, _ = handoff.UDPConn.WriteToUDP([]byte(reply), addr)
		}
	}()

	_ = handoff.Control.Send(hotreload.ControlMessage{Type: hotreload.MsgActiveReady, Version: spec.Version})

	for {
		msg, recvErr := handoff.Control.Receive()
		if recvErr != nil {
			break
		}
		if msg.Type == hotreload.MsgReleaseActive {
			close(udpStop)
			srv.SetKeepAlivesEnabled(false)
			_ = handoff.TCPListener.Close()
			snap, _ := json.Marshal(map[string]any{
				"version": 1,
				"devices": []map[string]any{
					{"id": 1, "owner_id": 7, "ssid": 1, "udp_addr": "127.0.0.1:45000"},
				},
			})
			_ = handoff.Control.Send(hotreload.ControlMessage{
				Type:     hotreload.MsgActiveReleased,
				Version:  spec.Version,
				Snapshot: snap,
			})
		} else if msg.Type == hotreload.MsgShutdown {
			break
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	os.Exit(0)
}

func startTestMaster(t *testing.T, spec helperSpec, extraEnv ...string) (ctlSock, specPath, httpAddr, udpAddr string, cmd *exec.Cmd, done chan error) {
	t.Helper()
	dir := t.TempDir()
	specPath = filepath.Join(dir, "spec.json")
	writeHelperSpec(t, specPath, spec)
	ctlSock = filepath.Join(dir, "master.sock")

	tcpProbe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpAddr = tcpProbe.Addr().String()
	_ = tcpProbe.Close()

	udpProbe, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	udpAddr = udpProbe.LocalAddr().String()
	_ = udpProbe.Close()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(exe, "-test.run=^TestHelperMasterProcess$")
	cmd.Env = append(os.Environ(),
		"DRAARL_TEST_HELPER_MASTER=1",
		"DRAARL_TEST_HELPER_WORKER=1",
		"DRAARL_TEST_WORKER_BIN="+exe,
		"DRAARL_TEST_WORKER_ARGS=-test.run=^TestHelperWorkerProcess$",
		"DRAARL_TEST_SPEC_FILE="+specPath,
		"DRAARL_TEST_CTL_SOCK="+ctlSock,
		"DRAARL_TEST_HTTP_ADDR="+httpAddr,
		"DRAARL_TEST_UDP_ADDR="+udpAddr,
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done = make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		done <- cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		select {
		case <-exited:
			return
		default:
		}
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-exited
			}
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if status, ok := fetchMasterStatus(ctlSock); ok && status.State == "running" {
			return ctlSock, specPath, httpAddr, udpAddr, cmd, done
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("test master did not become running in time")
	return
}

func fetchMasterStatus(ctlSock string) (hotreload.StatusResponse, bool) {
	client := unixHTTPClient(ctlSock, time.Second)
	resp, err := client.Get("http://unix/status")
	if err != nil {
		return hotreload.StatusResponse{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	var status hotreload.StatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return hotreload.StatusResponse{}, false
	}
	return status, true
}

func writeHelperSpec(t *testing.T, path string, spec helperSpec) {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func postMasterJSON(t *testing.T, ctlSock, path string, req any) (int, hotreload.ReloadResponse) {
	t.Helper()
	raw, _ := json.Marshal(req)
	client := unixHTTPClient(ctlSock, 10*time.Second)
	resp, err := client.Post("http://unix"+path, "application/json", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("POST %s failed: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out hotreload.ReloadResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s response: %v", path, err)
	}
	return resp.StatusCode, out
}

func TestMasterZeroDowntimeHotReloadUnderLoad(t *testing.T) {
	ctlSock, specPath, httpAddr, udpAddr, _, _ := startTestMaster(t, helperSpec{Version: "v1.0.0"})
	before, ok := fetchMasterStatus(ctlSock)
	if !ok {
		t.Fatal("failed to query initial status")
	}

	var httpErrors atomic.Int64
	var httpOK atomic.Int64
	stopLoad := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client := &http.Client{Timeout: 2 * time.Second}
			for {
				select {
				case <-stopLoad:
					return
				default:
				}
				resp, err := client.Get("http://" + httpAddr + "/readyz")
				if err != nil {
					httpErrors.Add(1)
					continue
				}
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					httpErrors.Add(1)
					continue
				}
				httpOK.Add(1)
			}
		}()
	}

	writeHelperSpec(t, specPath, helperSpec{Version: "v2.0.0"})
	code, res := postMasterJSON(t, ctlSock, "/reload", hotreload.ReloadRequest{
		ExpectVersion:    "v2.0.0",
		HealthURL:        "http://" + httpAddr + "/readyz",
		VersionURL:       "http://" + httpAddr + "/api/platform/info",
		HealthAttempts:   10,
		HealthIntervalMS: 20,
		StabilityDelayMS: 50,
	})
	close(stopLoad)
	wg.Wait()

	if code != http.StatusOK || res.Status != "ok" {
		t.Fatalf("reload failed: http=%d resp=%+v", code, res)
	}
	if res.RestoredDevices != 1 {
		t.Fatalf("expected 1 restored device, got %d", res.RestoredDevices)
	}
	if res.HandoffMS >= 2000 {
		t.Fatalf("handoff took too long: %dms", res.HandoffMS)
	}
	if errs := httpErrors.Load(); errs != 0 {
		t.Fatalf("expected 0 HTTP errors during hot reload, got %d (ok=%d)", errs, httpOK.Load())
	}

	after, ok := fetchMasterStatus(ctlSock)
	if !ok {
		t.Fatal("failed to query status after reload")
	}
	if after.ReloadCount != 1 || after.LastHandoffMS < 0 || after.UptimeSeconds < 0 || after.WorkerRestarts != 0 {
		t.Fatalf("unexpected status metrics after reload: %+v", after)
	}

	// Verify old worker exited cleanly.
	if !waitForProcessExit(before.WorkerPID, 5*time.Second) {
		t.Fatalf("old worker pid=%d is still running", before.WorkerPID)
	}

	// Verify UDP socket serves v2.0.0 after handoff.
	conn, err := net.DialTimeout("udp", udpAddr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 128)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("UDP echo after reload failed: %v", err)
	}
	if got := string(buf[:n]); got != "v2.0.0:ping" {
		t.Fatalf("UDP reply=%q want=v2.0.0:ping", got)
	}
}

func TestMasterStandbyFailureLeavesOldWorkerIntact(t *testing.T) {
	ctlSock, specPath, httpAddr, _, _, _ := startTestMaster(t, helperSpec{Version: "v1.0.0"})
	before, ok := fetchMasterStatus(ctlSock)
	if !ok {
		t.Fatal("failed to query initial status")
	}

	writeHelperSpec(t, specPath, helperSpec{Version: "v2.0.0", FailStandby: true})
	code, res := postMasterJSON(t, ctlSock, "/reload", hotreload.ReloadRequest{
		ExpectVersion:    "v2.0.0",
		HealthURL:        "http://" + httpAddr + "/readyz",
		VersionURL:       "http://" + httpAddr + "/api/platform/info",
		HealthAttempts:   5,
		HealthIntervalMS: 20,
	})
	if code != http.StatusUnprocessableEntity || !res.OldWorkerIntact || res.Phase != "standby" {
		t.Fatalf("unexpected standby-failure response: http=%d resp=%+v", code, res)
	}
	after, ok := fetchMasterStatus(ctlSock)
	if !ok || after.WorkerPID != before.WorkerPID || after.WorkerVersion != "v1.0.0" || after.State != "running" {
		t.Fatalf("expected old worker intact: before=%+v after=%+v", before, after)
	}
}

func TestMasterActivateFailureAndRecover(t *testing.T) {
	ctlSock, specPath, httpAddr, _, _, _ := startTestMaster(t, helperSpec{Version: "v1.0.0"})

	writeHelperSpec(t, specPath, helperSpec{Version: "v2.0.0", FailActivate: true})
	code, res := postMasterJSON(t, ctlSock, "/reload", hotreload.ReloadRequest{
		ExpectVersion:    "v2.0.0",
		HealthURL:        "http://" + httpAddr + "/readyz",
		VersionURL:       "http://" + httpAddr + "/api/platform/info",
		HealthAttempts:   5,
		HealthIntervalMS: 20,
	})
	if code != http.StatusInternalServerError || !res.NeedRollbackRecover {
		t.Fatalf("unexpected activate-failure response: http=%d resp=%+v", code, res)
	}

	writeHelperSpec(t, specPath, helperSpec{Version: "v1.0.0"})
	recCode, recRes := postMasterJSON(t, ctlSock, "/recover", hotreload.RecoverRequest{
		ExpectVersion:    "v1.0.0",
		HealthURL:        "http://" + httpAddr + "/readyz",
		VersionURL:       "http://" + httpAddr + "/api/platform/info",
		HealthAttempts:   10,
		HealthIntervalMS: 20,
		StabilityDelayMS: 50,
	})
	if recCode != http.StatusOK || recRes.Status != "ok" || recRes.Version != "v1.0.0" || recRes.RestoredDevices != 1 {
		t.Fatalf("recover failed: http=%d resp=%+v", recCode, recRes)
	}
}

func TestMasterSignalShutdownReapsWorker(t *testing.T) {
	ctlSock, _, _, _, cmd, done := startTestMaster(t, helperSpec{Version: "v1.0.0"})
	status, ok := fetchMasterStatus(ctlSock)
	if !ok {
		t.Fatal("failed to query status")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("master exited with error on SIGTERM: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("master did not exit after SIGTERM")
	}
	if _, err := os.Stat(ctlSock); !os.IsNotExist(err) {
		t.Fatalf("control socket was not removed on exit: %v", err)
	}
	if !waitForProcessExit(status.WorkerPID, 3*time.Second) {
		t.Fatalf("worker pid=%d survived master shutdown", status.WorkerPID)
	}
}

func TestMasterSIGHUPHotReload(t *testing.T) {
	ctlSock, specPath, httpAddr, _, cmd, _ := startTestMaster(t, helperSpec{Version: "v1.0.0"})
	before, ok := fetchMasterStatus(ctlSock)
	if !ok {
		t.Fatal("failed to query initial status")
	}

	writeHelperSpec(t, specPath, helperSpec{Version: "v2.0.0"})
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatalf("send SIGHUP failed: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var after hotreload.StatusResponse
	for time.Now().Before(deadline) {
		if st, ok := fetchMasterStatus(ctlSock); ok && st.ReloadCount == 1 && st.WorkerVersion == "v2.0.0" && st.State == "running" {
			after = st
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if after.WorkerVersion != "v2.0.0" || after.ReloadCount != 1 || after.WorkerPID == before.WorkerPID {
		t.Fatalf("SIGHUP did not trigger hot reload: before=%+v after=%+v", before, after)
	}

	if !waitForProcessExit(before.WorkerPID, 5*time.Second) {
		t.Fatalf("old worker pid=%d still alive after SIGHUP reload", before.WorkerPID)
	}
	resp, err := http.Get("http://" + httpAddr + "/api/platform/info")
	if err != nil {
		t.Fatalf("GET /api/platform/info failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), `"version":"v2.0.0"`) {
		t.Fatalf("unexpected version body after SIGHUP: %s", string(body))
	}
}

func TestMasterRollbackWatchdogSelfHeals(t *testing.T) {
	ctlSock, specPath, httpAddr, _, _, _ := startTestMaster(t, helperSpec{Version: "v1.0.0"}, "DRAARL_TEST_ROLLBACK_GRACE_MS=300")

	writeHelperSpec(t, specPath, helperSpec{Version: "v2.0.0", FailActivate: true})
	code, res := postMasterJSON(t, ctlSock, "/reload", hotreload.ReloadRequest{
		ExpectVersion:    "v2.0.0",
		HealthURL:        "http://" + httpAddr + "/readyz",
		VersionURL:       "http://" + httpAddr + "/api/platform/info",
		HealthAttempts:   5,
		HealthIntervalMS: 20,
	})
	if code != http.StatusInternalServerError || !res.NeedRollbackRecover {
		t.Fatalf("unexpected activate-failure response: http=%d resp=%+v", code, res)
	}

	// Simulate rollback binary restored on disk without calling /recover.
	writeHelperSpec(t, specPath, helperSpec{Version: "v1.0.0"})

	deadline := time.Now().Add(3 * time.Second)
	var recovered hotreload.StatusResponse
	for time.Now().Before(deadline) {
		if st, ok := fetchMasterStatus(ctlSock); ok && st.State == "running" && st.WorkerVersion == "v1.0.0" && st.WorkerRestarts >= 1 {
			recovered = st
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if recovered.State != "running" || recovered.WorkerVersion != "v1.0.0" || recovered.WorkerRestarts < 1 {
		t.Fatalf("rollback watchdog did not self-heal: status=%+v", recovered)
	}

	resp, err := http.Get("http://" + httpAddr + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz after watchdog recovery failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 after watchdog recovery, got %d", resp.StatusCode)
	}
}

func waitForProcessExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return syscall.Kill(pid, 0) != nil
}
