//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"draarl/internal/hotreload"

	"golang.org/x/sys/unix"
)

type managedWorker struct {
	cmd     *exec.Cmd
	ctl     *hotreload.Conn
	version string
	exited  chan error
	ctlCh   chan hotreload.ControlMessage
	ctlErr  chan error
}

func (w *managedWorker) startReader() {
	w.ctlCh = make(chan hotreload.ControlMessage, 8)
	w.ctlErr = make(chan error, 1)
	go func() {
		for {
			msg, err := w.ctl.Receive()
			if err != nil {
				w.ctlErr <- err
				return
			}
			w.ctlCh <- msg
		}
	}()
}

func (w *managedWorker) killAndWait() {
	if w == nil || w.cmd == nil || w.cmd.Process == nil {
		return
	}
	_ = w.cmd.Process.Kill()
	select {
	case err := <-w.exited:
		if err != nil {
			log.Printf("[master] killed worker pid=%d exited: %v", w.cmd.Process.Pid, err)
		}
	case <-time.After(5 * time.Second):
	}
	_ = w.ctl.Close()
}

func (w *managedWorker) waitMessage(expected string, timeout time.Duration) (hotreload.ControlMessage, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case msg := <-w.ctlCh:
			if msg.Type == expected {
				return msg, nil
			}
			if msg.Type == hotreload.MsgError {
				return msg, fmt.Errorf("worker error: %s", msg.Error)
			}
			return msg, fmt.Errorf("unexpected worker message %q (want %q)", msg.Type, expected)
		case err := <-w.ctlErr:
			return hotreload.ControlMessage{}, fmt.Errorf("worker control closed while waiting for %s: %w", expected, err)
		case err := <-w.exited:
			return hotreload.ControlMessage{}, fmt.Errorf("worker exited while waiting for %s: %v", expected, err)
		case <-timer.C:
			return hotreload.ControlMessage{}, fmt.Errorf("timed out after %v waiting for %s", timeout, expected)
		}
	}
}

type masterDaemon struct {
	opts        cliOptions
	listenCfg   listenConfig
	tcpListener *net.TCPListener
	udpConn     *net.UDPConn
	httpServer  *http.Server

	reloadMu sync.Mutex
	mu       sync.Mutex
	active   *managedWorker
	state    string
	reloads  int
	lastAt   time.Time
	lastErr  string
	cached   json.RawMessage
	stopping bool

	startedAt      time.Time
	lastHandoffMS  int64
	workerRestarts int
	rollbackGen    uint64
	rollbackTimer  *time.Timer
	fatalCh        chan error
}

func runMaster(opts cliOptions) int {
	if opts.doStatus {
		return runStatusClient(opts.ctlSock)
	}
	if opts.doReload {
		return runReloadClient(opts)
	}
	if opts.doRecover {
		return runRecoverClient(opts)
	}
	if strings.TrimSpace(opts.workerBin) == "" {
		fmt.Fprintln(os.Stderr, "missing -bin path for draarl-master daemon mode")
		return hotreload.ExitError
	}
	if err := serveMasterDaemon(opts); err != nil {
		fmt.Fprintf(os.Stderr, "draarl-master failed: %v\n", err)
		return hotreload.ExitError
	}
	return hotreload.ExitOK
}

func serveMasterDaemon(opts cliOptions) error {
	listenCfg, err := loadListenConfig(opts.configPath, opts.httpAddrOverride, opts.udpAddrOverride)
	if err != nil {
		return err
	}
	tcpAddr, err := net.ResolveTCPAddr("tcp", listenCfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("resolve HTTP addr %q: %w", listenCfg.HTTPAddr, err)
	}
	tcpListener, err := net.ListenTCP("tcp", tcpAddr)
	if err != nil {
		return fmt.Errorf("listen TCP %q: %w", listenCfg.HTTPAddr, err)
	}
	defer func() { _ = tcpListener.Close() }()

	udpAddr, err := net.ResolveUDPAddr(listenCfg.UDPNetwork, listenCfg.UDPAddr)
	if err != nil {
		return fmt.Errorf("resolve UDP addr %q: %w", listenCfg.UDPAddr, err)
	}
	udpConn, err := net.ListenUDP(listenCfg.UDPNetwork, udpAddr)
	if err != nil {
		return fmt.Errorf("listen UDP %q (%s): %w", listenCfg.UDPAddr, listenCfg.UDPNetwork, err)
	}
	defer func() { _ = udpConn.Close() }()

	if err := os.MkdirAll(filepath.Dir(opts.ctlSock), 0o700); err != nil {
		return fmt.Errorf("create control socket directory: %w", err)
	}
	_ = os.Remove(opts.ctlSock)
	ctlListener, err := net.Listen("unix", opts.ctlSock)
	if err != nil {
		return fmt.Errorf("listen control socket %q: %w", opts.ctlSock, err)
	}
	if err := os.Chmod(opts.ctlSock, opts.ctlMode); err != nil {
		_ = ctlListener.Close()
		_ = os.Remove(opts.ctlSock)
		return fmt.Errorf("chmod control socket: %w", err)
	}
	defer func() {
		_ = ctlListener.Close()
		_ = os.Remove(opts.ctlSock)
	}()

	d := &masterDaemon{
		opts:        opts,
		listenCfg:   listenCfg,
		tcpListener: tcpListener,
		udpConn:     udpConn,
		state:       "starting",
		startedAt:   time.Now(),
		fatalCh:     make(chan error, 1),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", d.handleStatus)
	mux.HandleFunc("POST /reload", d.handleReload)
	mux.HandleFunc("POST /recover", d.handleRecover)
	d.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctlErrCh := make(chan error, 1)
	go func() {
		if serveErr := d.httpServer.Serve(ctlListener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			ctlErrCh <- serveErr
		}
	}()

	worker, err := d.spawnWorker(hotreload.ModeCold)
	if err != nil {
		return fmt.Errorf("spawn initial worker: %w", err)
	}
	readyMsg, err := worker.waitMessage(hotreload.MsgActiveReady, time.Duration(opts.standbyTimeoutMS)*time.Millisecond)
	if err != nil {
		worker.killAndWait()
		return fmt.Errorf("initial worker did not become active: %w", err)
	}
	worker.version = readyMsg.Version

	d.mu.Lock()
	d.active = worker
	d.state = "running"
	d.mu.Unlock()
	go d.superviseWorker(worker)

	log.Printf("[MASTER] started pid=%d worker=%d version=%s http=%s udp=%s ctl=%s",
		os.Getpid(), worker.cmd.Process.Pid, worker.version, tcpListener.Addr(), udpConn.LocalAddr(), opts.ctlSock)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(quit)

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

loop:
	for {
		select {
		case sig := <-quit:
			log.Printf("[MASTER] received signal %s, shutting down", sig)
			break loop
		case <-hup:
			d.mu.Lock()
			stopping := d.stopping
			d.mu.Unlock()
			if stopping {
				continue
			}
			log.Printf("[MASTER] received SIGHUP, triggering hot reload")
			go func() {
				var req hotreload.ReloadRequest
				applyReloadDefaults(&req, d.opts)
				req.ExpectVersion = ""
				code, res := d.performReload(req)
				if code == http.StatusOK && res.Status == "ok" {
					log.Printf("[MASTER] SIGHUP hot-reload succeeded: %s -> %s handoff=%dms restored=%d",
						res.PreviousVersion, res.Version, res.HandoffMS, res.RestoredDevices)
				} else {
					log.Printf("[MASTER] SIGHUP hot-reload failed: http=%d phase=%s error=%s", code, res.Phase, res.Error)
				}
			}()
		case serveErr := <-ctlErrCh:
			log.Printf("[MASTER] control socket error: %v", serveErr)
			break loop
		case fatalErr := <-d.fatalCh:
			d.shutdown()
			return fatalErr
		}
	}

	d.shutdown()
	return nil
}

func (d *masterDaemon) spawnWorker(mode string) (*managedWorker, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, fmt.Errorf("create socketpair: %w", err)
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	parentFile := os.NewFile(uintptr(fds[0]), "hotreload-ctl-parent") // #nosec G115 -- valid socketpair fd >= 0.
	childFile := os.NewFile(uintptr(fds[1]), "hotreload-ctl-child")   // #nosec G115 -- valid socketpair fd >= 0.

	tcpFile, err := d.tcpListener.File()
	if err != nil {
		_ = parentFile.Close()
		_ = childFile.Close()
		return nil, fmt.Errorf("dup TCP listener: %w", err)
	}
	udpFile, err := d.udpConn.File()
	if err != nil {
		_ = parentFile.Close()
		_ = childFile.Close()
		_ = tcpFile.Close()
		return nil, fmt.Errorf("dup UDP socket: %w", err)
	}

	parentConn, err := net.FileConn(parentFile)
	_ = parentFile.Close()
	if err != nil {
		_ = childFile.Close()
		_ = tcpFile.Close()
		_ = udpFile.Close()
		return nil, fmt.Errorf("wrap parent control socket: %w", err)
	}

	var args []string
	if strings.TrimSpace(d.opts.configPath) != "" {
		args = append(args, "-c", d.opts.configPath)
	}
	if strings.TrimSpace(d.opts.workerArgs) != "" {
		for _, part := range strings.Split(d.opts.workerArgs, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				args = append(args, trimmed)
			}
		}
	}

	cmd := exec.Command(d.opts.workerBin, args...) // #nosec G204 -- Operator explicitly configures the worker binary path.
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{childFile, tcpFile, udpFile}
	cmd.Env = filteredEnvWithHotreload(mode)

	startErr := cmd.Start()
	_ = childFile.Close()
	_ = tcpFile.Close()
	_ = udpFile.Close()
	if startErr != nil {
		_ = parentConn.Close()
		return nil, fmt.Errorf("start worker %q: %w", d.opts.workerBin, startErr)
	}

	worker := &managedWorker{
		cmd:    cmd,
		ctl:    hotreload.NewConn(parentConn),
		exited: make(chan error, 1),
	}
	worker.startReader()
	go func() {
		worker.exited <- cmd.Wait()
		close(worker.exited)
	}()
	return worker, nil
}

func filteredEnvWithHotreload(mode string) []string {
	prefixes := []string{
		hotreload.EnvControlFD + "=",
		hotreload.EnvHTTPFD + "=",
		hotreload.EnvUDPFD + "=",
		hotreload.EnvMode + "=",
	}
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		skip := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(entry, prefix) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, entry)
		}
	}
	env = append(env,
		hotreload.EnvControlFD+"=3",
		hotreload.EnvHTTPFD+"=4",
		hotreload.EnvUDPFD+"=5",
		hotreload.EnvMode+"="+mode,
	)
	return env
}

func (d *masterDaemon) superviseWorker(worker *managedWorker) {
	err := <-worker.exited
	d.mu.Lock()
	if d.stopping || d.active != worker || d.state == "reloading" || d.state == "awaiting_rollback" {
		d.mu.Unlock()
		return
	}
	d.lastErr = fmt.Sprintf("worker pid=%d exited unexpectedly: %v", worker.cmd.Process.Pid, err)
	d.active = nil
	d.state = "restarting"
	d.mu.Unlock()
	_ = worker.ctl.Close()

	log.Printf("[MASTER] %s; restarting", d.lastErr)
	backoffs := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second}
	attempt := 0
	for {
		delay := backoffs[min(attempt, len(backoffs)-1)]
		attempt++
		time.Sleep(delay)

		d.mu.Lock()
		if d.stopping || d.active != nil || d.state == "reloading" || d.state == "awaiting_rollback" {
			d.mu.Unlock()
			return
		}
		d.mu.Unlock()

		next, spawnErr := d.spawnWorker(hotreload.ModeCold)
		if spawnErr != nil {
			log.Printf("[MASTER] restart spawn failed: %v", spawnErr)
			continue
		}
		readyMsg, waitErr := next.waitMessage(hotreload.MsgActiveReady, time.Duration(d.opts.standbyTimeoutMS)*time.Millisecond)
		if waitErr != nil {
			next.killAndWait()
			log.Printf("[MASTER] restarted worker failed readiness: %v", waitErr)
			continue
		}
		next.version = readyMsg.Version

		d.mu.Lock()
		if d.stopping || d.active != nil {
			d.mu.Unlock()
			d.drainAndStop(next, 5*time.Second)
			return
		}
		d.active = next
		d.state = "running"
		d.workerRestarts++
		d.mu.Unlock()
		log.Printf("[MASTER] restarted worker pid=%d version=%s", next.cmd.Process.Pid, next.version)
		go d.superviseWorker(next)
		return
	}
}

func (d *masterDaemon) handleStatus(w http.ResponseWriter, _ *http.Request) {
	d.mu.Lock()
	uptime := int64(0)
	if !d.startedAt.IsZero() {
		uptime = int64(time.Since(d.startedAt).Seconds())
	}
	resp := hotreload.StatusResponse{
		MasterPID:         os.Getpid(),
		State:             d.state,
		HTTPAddr:          d.tcpListener.Addr().String(),
		UDPAddr:           d.udpConn.LocalAddr().String(),
		ReloadCount:       d.reloads,
		LastError:         d.lastErr,
		HasCachedSnapshot: len(d.cached) > 0,
		CachedDevices:     countSnapshotDevices(d.cached),
		UptimeSeconds:     uptime,
		WorkerRestarts:    d.workerRestarts,
		LastHandoffMS:     d.lastHandoffMS,
	}
	if d.active != nil && d.active.cmd != nil && d.active.cmd.Process != nil {
		resp.WorkerPID = d.active.cmd.Process.Pid
		resp.WorkerVersion = d.active.version
	}
	if !d.lastAt.IsZero() {
		resp.LastReloadAt = d.lastAt.UTC().Format(time.RFC3339)
	}
	d.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (d *masterDaemon) handleReload(w http.ResponseWriter, r *http.Request) {
	var req hotreload.ReloadRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	applyReloadDefaults(&req, d.opts)
	code, resp := d.performReload(req)
	writeJSON(w, code, resp)
}

func (d *masterDaemon) performReload(req hotreload.ReloadRequest) (int, hotreload.ReloadResponse) {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()

	if strings.TrimSpace(d.opts.configPath) != "" {
		nextCfg, err := loadListenConfig(d.opts.configPath, d.opts.httpAddrOverride, d.opts.udpAddrOverride)
		if err != nil {
			return http.StatusUnprocessableEntity, hotreload.ReloadResponse{
				Status:          "error",
				Phase:           "preflight",
				OldWorkerIntact: true,
				Error:           err.Error(),
			}
		}
		if nextCfg.HTTPAddr != d.listenCfg.HTTPAddr || nextCfg.UDPAddr != d.listenCfg.UDPAddr || nextCfg.UDPNetwork != d.listenCfg.UDPNetwork {
			return http.StatusConflict, hotreload.ReloadResponse{
				Status:               "error",
				Phase:                "preflight",
				OldWorkerIntact:      true,
				ListenAddressChanged: true,
				Error:                fmt.Sprintf("listen address changed (http %s->%s, udp %s->%s); cold restart required", d.listenCfg.HTTPAddr, nextCfg.HTTPAddr, d.listenCfg.UDPAddr, nextCfg.UDPAddr),
			}
		}
	}

	d.mu.Lock()
	old := d.active
	prevState := d.state
	if old == nil || prevState != "running" {
		d.mu.Unlock()
		return http.StatusConflict, hotreload.ReloadResponse{
			Status: "error",
			Phase:  "preflight",
			Error:  fmt.Sprintf("master state is %q; cannot hot-reload", prevState),
		}
	}
	prevVersion := old.version
	d.clearRollbackTimerLocked()
	d.state = "reloading"
	d.mu.Unlock()

	// Phase 1: Standby warmup (old worker continues serving uninterrupted).
	candidate, err := d.spawnWorker(hotreload.ModeStandby)
	if err != nil {
		d.restoreRunningState(err.Error())
		return http.StatusUnprocessableEntity, hotreload.ReloadResponse{
			Status:          "error",
			Phase:           "standby",
			PreviousVersion: prevVersion,
			OldWorkerIntact: true,
			Error:           err.Error(),
		}
	}
	standbyMsg, err := candidate.waitMessage(hotreload.MsgStandbyReady, time.Duration(req.StandbyTimeoutMS)*time.Millisecond)
	if err != nil {
		candidate.killAndWait()
		d.restoreRunningState(err.Error())
		return http.StatusUnprocessableEntity, hotreload.ReloadResponse{
			Status:          "error",
			Phase:           "standby",
			PreviousVersion: prevVersion,
			OldWorkerIntact: true,
			Error:           err.Error(),
		}
	}
	if req.ExpectVersion != "" && standbyMsg.Version != req.ExpectVersion {
		candidate.killAndWait()
		msg := fmt.Sprintf("standby worker version %q does not match expected %q", standbyMsg.Version, req.ExpectVersion)
		d.restoreRunningState(msg)
		return http.StatusUnprocessableEntity, hotreload.ReloadResponse{
			Status:          "error",
			Phase:           "standby",
			Version:         standbyMsg.Version,
			PreviousVersion: prevVersion,
			OldWorkerIntact: true,
			Error:           msg,
		}
	}
	candidate.version = standbyMsg.Version

	// Phase 2: Mutual-exclusion handoff.
	handoffStart := time.Now()
	if err := old.ctl.Send(hotreload.ControlMessage{
		Type:           hotreload.MsgReleaseActive,
		QuietWindowMS:  req.QuietWindowMS,
		MaxWaitMS:      req.MaxQuietWaitMS,
		DrainTimeoutMS: req.DrainTimeoutMS,
	}); err != nil {
		candidate.killAndWait()
		d.restoreRunningState(err.Error())
		return http.StatusUnprocessableEntity, hotreload.ReloadResponse{
			Status:          "error",
			Phase:           "release",
			Version:         candidate.version,
			PreviousVersion: prevVersion,
			OldWorkerIntact: true,
			Error:           fmt.Sprintf("send release_active failed: %v", err),
		}
	}
	releasedMsg, err := old.waitMessage(hotreload.MsgActiveReleased, time.Duration(req.ReleaseTimeoutMS)*time.Millisecond)
	if err != nil {
		candidate.killAndWait()
		d.drainAndStopAsync(old, time.Duration(req.DrainTimeoutMS)*time.Millisecond)
		d.markAwaitingRollback(err.Error())
		return http.StatusInternalServerError, hotreload.ReloadResponse{
			Status:              "error",
			Phase:               "release",
			Version:             candidate.version,
			PreviousVersion:     prevVersion,
			NeedRollbackRecover: true,
			Error:               err.Error(),
		}
	}

	snapshot := releasedMsg.Snapshot
	d.mu.Lock()
	d.cached = snapshot
	d.mu.Unlock()

	if err := candidate.ctl.Send(hotreload.ControlMessage{
		Type:     hotreload.MsgActivate,
		Snapshot: snapshot,
	}); err != nil {
		candidate.killAndWait()
		d.drainAndStopAsync(old, time.Duration(req.DrainTimeoutMS)*time.Millisecond)
		d.markAwaitingRollback(err.Error())
		return http.StatusInternalServerError, hotreload.ReloadResponse{
			Status:              "error",
			Phase:               "activate",
			Version:             candidate.version,
			PreviousVersion:     prevVersion,
			NeedRollbackRecover: true,
			Error:               err.Error(),
		}
	}
	activeMsg, err := candidate.waitMessage(hotreload.MsgActiveReady, time.Duration(req.ActivateTimeoutMS)*time.Millisecond)
	if err != nil {
		candidate.killAndWait()
		d.drainAndStopAsync(old, time.Duration(req.DrainTimeoutMS)*time.Millisecond)
		d.markAwaitingRollback(err.Error())
		return http.StatusInternalServerError, hotreload.ReloadResponse{
			Status:              "error",
			Phase:               "activate",
			Version:             candidate.version,
			PreviousVersion:     prevVersion,
			NeedRollbackRecover: true,
			Error:               err.Error(),
		}
	}
	if activeMsg.Version != "" {
		candidate.version = activeMsg.Version
	}
	handoffMS := time.Since(handoffStart).Milliseconds()

	// Phase 3: Health + version + stability double-check.
	if req.HealthURL != "" || req.VersionURL != "" {
		if err := waitEndpointReady(req.HealthURL, req.VersionURL, req.ExpectVersion, req.HealthAttempts, req.HealthIntervalMS, req.StabilityDelayMS); err != nil {
			candidate.killAndWait()
			d.drainAndStopAsync(old, time.Duration(req.DrainTimeoutMS)*time.Millisecond)
			d.markAwaitingRollback(err.Error())
			return http.StatusInternalServerError, hotreload.ReloadResponse{
				Status:              "error",
				Phase:               "health",
				Version:             candidate.version,
				PreviousVersion:     prevVersion,
				NeedRollbackRecover: true,
				HandoffMS:           handoffMS,
				Error:               err.Error(),
			}
		}
	}

	d.mu.Lock()
	d.clearRollbackTimerLocked()
	d.active = candidate
	d.state = "running"
	d.reloads++
	d.lastAt = time.Now()
	d.lastHandoffMS = handoffMS
	d.lastErr = ""
	d.mu.Unlock()
	go d.superviseWorker(candidate)

	d.drainAndStopAsync(old, time.Duration(req.DrainTimeoutMS)*time.Millisecond)

	log.Printf("[MASTER] hot-reload succeeded: %s -> %s pid=%d handoff=%dms restored_devices=%d",
		prevVersion, candidate.version, candidate.cmd.Process.Pid, handoffMS, countSnapshotDevices(snapshot))
	return http.StatusOK, hotreload.ReloadResponse{
		Status:          "ok",
		Phase:           "complete",
		Version:         candidate.version,
		PreviousVersion: prevVersion,
		RestoredDevices: countSnapshotDevices(snapshot),
		HandoffMS:       handoffMS,
	}
}

func (d *masterDaemon) handleRecover(w http.ResponseWriter, r *http.Request) {
	var req hotreload.RecoverRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	code, resp := d.recoverWorkerLocked(req, false)
	writeJSON(w, code, resp)
}

func (d *masterDaemon) recoverWorkerLocked(req hotreload.RecoverRequest, fromWatchdog bool) (int, hotreload.ReloadResponse) {
	if req.StandbyTimeoutMS <= 0 {
		req.StandbyTimeoutMS = d.opts.standbyTimeoutMS
	}
	if req.ActivateTimeoutMS <= 0 {
		req.ActivateTimeoutMS = d.opts.activateTimeoutMS
	}
	if req.HealthAttempts <= 0 {
		req.HealthAttempts = d.opts.healthAttempts
	}
	if req.HealthIntervalMS <= 0 {
		req.HealthIntervalMS = d.opts.healthIntervalMS
	}
	if req.StabilityDelayMS < 0 {
		req.StabilityDelayMS = 0
	}

	d.mu.Lock()
	d.clearRollbackTimerLocked()
	if d.active != nil {
		old := d.active
		d.active = nil
		d.mu.Unlock()
		d.drainAndStop(old, time.Duration(d.opts.drainTimeoutMS)*time.Millisecond)
		d.mu.Lock()
	}
	snapshot := d.cached
	d.state = "recovering"
	d.mu.Unlock()

	candidate, err := d.spawnWorker(hotreload.ModeStandby)
	if err != nil {
		if !fromWatchdog {
			d.markAwaitingRollback(err.Error())
		}
		return http.StatusInternalServerError, hotreload.ReloadResponse{Status: "error", Phase: "recover", Error: err.Error()}
	}
	standbyMsg, err := candidate.waitMessage(hotreload.MsgStandbyReady, time.Duration(req.StandbyTimeoutMS)*time.Millisecond)
	if err != nil {
		candidate.killAndWait()
		if !fromWatchdog {
			d.markAwaitingRollback(err.Error())
		}
		return http.StatusInternalServerError, hotreload.ReloadResponse{Status: "error", Phase: "recover", Error: err.Error()}
	}
	candidate.version = standbyMsg.Version
	if err := candidate.ctl.Send(hotreload.ControlMessage{
		Type:     hotreload.MsgActivate,
		Snapshot: snapshot,
	}); err != nil {
		candidate.killAndWait()
		if !fromWatchdog {
			d.markAwaitingRollback(err.Error())
		}
		return http.StatusInternalServerError, hotreload.ReloadResponse{Status: "error", Phase: "recover", Error: err.Error()}
	}
	activeMsg, err := candidate.waitMessage(hotreload.MsgActiveReady, time.Duration(req.ActivateTimeoutMS)*time.Millisecond)
	if err != nil {
		candidate.killAndWait()
		if !fromWatchdog {
			d.markAwaitingRollback(err.Error())
		}
		return http.StatusInternalServerError, hotreload.ReloadResponse{Status: "error", Phase: "recover", Error: err.Error()}
	}
	if activeMsg.Version != "" {
		candidate.version = activeMsg.Version
	}
	if req.HealthURL != "" || req.VersionURL != "" {
		if err := waitEndpointReady(req.HealthURL, req.VersionURL, req.ExpectVersion, req.HealthAttempts, req.HealthIntervalMS, req.StabilityDelayMS); err != nil {
			candidate.killAndWait()
			if !fromWatchdog {
				d.markAwaitingRollback(err.Error())
			}
			return http.StatusInternalServerError, hotreload.ReloadResponse{Status: "error", Phase: "recover_health", Error: err.Error()}
		}
	}

	d.mu.Lock()
	d.clearRollbackTimerLocked()
	d.active = candidate
	d.state = "running"
	d.lastErr = ""
	if fromWatchdog {
		d.workerRestarts++
	}
	d.mu.Unlock()
	go d.superviseWorker(candidate)

	log.Printf("[MASTER] recovered worker pid=%d version=%s restored_devices=%d watchdog=%t",
		candidate.cmd.Process.Pid, candidate.version, countSnapshotDevices(snapshot), fromWatchdog)
	return http.StatusOK, hotreload.ReloadResponse{
		Status:          "ok",
		Phase:           "recovered",
		Version:         candidate.version,
		RestoredDevices: countSnapshotDevices(snapshot),
	}
}

func (d *masterDaemon) clearRollbackTimerLocked() {
	d.rollbackGen++
	if d.rollbackTimer != nil {
		d.rollbackTimer.Stop()
		d.rollbackTimer = nil
	}
}

func (d *masterDaemon) restoreRunningState(errMsg string) {
	d.mu.Lock()
	d.clearRollbackTimerLocked()
	d.state = "running"
	d.lastErr = errMsg
	d.mu.Unlock()
}

func (d *masterDaemon) markAwaitingRollback(errMsg string) {
	d.mu.Lock()
	d.active = nil
	d.state = "awaiting_rollback"
	d.lastErr = errMsg
	d.clearRollbackTimerLocked()
	if d.opts.rollbackGraceMS > 0 && !d.stopping {
		gen := d.rollbackGen
		grace := time.Duration(d.opts.rollbackGraceMS) * time.Millisecond
		d.rollbackTimer = time.AfterFunc(grace, func() {
			d.autoRecoverFromRollbackTimeout(gen)
		})
	}
	d.mu.Unlock()
}

func (d *masterDaemon) autoRecoverFromRollbackTimeout(gen uint64) {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()

	d.mu.Lock()
	if d.stopping || d.state != "awaiting_rollback" || d.rollbackGen != gen {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()

	log.Printf("[MASTER] awaiting_rollback grace window (%dms) expired; attempting self-healing recovery", d.opts.rollbackGraceMS)
	code, resp := d.recoverWorkerLocked(hotreload.RecoverRequest{
		HealthURL:         d.opts.healthURL,
		VersionURL:        d.opts.versionURL,
		StandbyTimeoutMS:  d.opts.standbyTimeoutMS,
		ActivateTimeoutMS: d.opts.activateTimeoutMS,
		HealthAttempts:    d.opts.healthAttempts,
		HealthIntervalMS:  d.opts.healthIntervalMS,
		StabilityDelayMS:  d.opts.stabilityDelayMS,
	}, true)
	if code == http.StatusOK && resp.Status == "ok" {
		return
	}
	err := fmt.Errorf("rollback watchdog recovery failed (phase=%s): %s", resp.Phase, resp.Error)
	log.Printf("[MASTER] %v; exiting non-zero for Supervisor restart", err)
	select {
	case d.fatalCh <- err:
	default:
	}
}

func (d *masterDaemon) drainAndStopAsync(worker *managedWorker, drainTimeout time.Duration) {
	go d.drainAndStop(worker, drainTimeout)
}

func (d *masterDaemon) drainAndStop(worker *managedWorker, drainTimeout time.Duration) {
	if worker == nil {
		return
	}
	_ = worker.ctl.Send(hotreload.ControlMessage{
		Type:           hotreload.MsgShutdown,
		DrainTimeoutMS: int(drainTimeout.Milliseconds()),
	})
	select {
	case err := <-worker.exited:
		if err != nil {
			log.Printf("[master] drained worker exited with error: %v", err)
		}
	case <-time.After(drainTimeout + 5*time.Second):
		if worker.cmd != nil && worker.cmd.Process != nil {
			_ = worker.cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case err := <-worker.exited:
			if err != nil {
				log.Printf("[master] terminated worker exited with error: %v", err)
			}
		case <-time.After(3 * time.Second):
			if worker.cmd != nil && worker.cmd.Process != nil {
				_ = worker.cmd.Process.Kill()
			}
			if err := <-worker.exited; err != nil {
				log.Printf("[master] killed worker exited with error: %v", err)
			}
		}
	}
	_ = worker.ctl.Close()
}

func (d *masterDaemon) shutdown() {
	d.mu.Lock()
	d.stopping = true
	d.clearRollbackTimerLocked()
	worker := d.active
	d.active = nil
	d.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = d.httpServer.Shutdown(ctx)

	if worker != nil {
		d.drainAndStop(worker, 10*time.Second)
	}
}

func applyReloadDefaults(req *hotreload.ReloadRequest, opts cliOptions) {
	if req.ExpectVersion == "" {
		req.ExpectVersion = opts.expectVersion
	}
	if req.HealthURL == "" {
		req.HealthURL = opts.healthURL
	}
	if req.VersionURL == "" {
		req.VersionURL = opts.versionURL
	}
	if req.StandbyTimeoutMS <= 0 {
		req.StandbyTimeoutMS = opts.standbyTimeoutMS
	}
	if req.ReleaseTimeoutMS <= 0 {
		req.ReleaseTimeoutMS = opts.releaseTimeoutMS
	}
	if req.ActivateTimeoutMS <= 0 {
		req.ActivateTimeoutMS = opts.activateTimeoutMS
	}
	if req.QuietWindowMS < 0 {
		req.QuietWindowMS = 0
	}
	if req.MaxQuietWaitMS < 0 {
		req.MaxQuietWaitMS = 0
	}
	if req.HealthAttempts <= 0 {
		req.HealthAttempts = opts.healthAttempts
	}
	if req.HealthIntervalMS <= 0 {
		req.HealthIntervalMS = opts.healthIntervalMS
	}
	if req.StabilityDelayMS < 0 {
		req.StabilityDelayMS = 0
	}
	if req.DrainTimeoutMS <= 0 {
		req.DrainTimeoutMS = opts.drainTimeoutMS
	}
}

func waitEndpointReady(healthURL, versionURL, expectVersion string, attempts, intervalMS, stabilityDelayMS int) error {
	if attempts <= 0 {
		attempts = 30
	}
	if intervalMS <= 0 {
		intervalMS = 100
	}
	client := &http.Client{Timeout: 3 * time.Second}
	checkOnce := func() error {
		if healthURL != "" {
			resp, err := client.Get(healthURL) // #nosec G107 -- Operator configures local loopback readiness URL.
			if err != nil {
				return fmt.Errorf("health check request failed: %w", err)
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"status":"ok"`) {
				return fmt.Errorf("health check failed: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
			}
		}
		if versionURL != "" && expectVersion != "" {
			resp, err := client.Get(versionURL) // #nosec G107 -- Operator configures local loopback version URL.
			if err != nil {
				return fmt.Errorf("version check request failed: %w", err)
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			want := `"version":"` + expectVersion + `"`
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
				return fmt.Errorf("version check failed: status=%d want=%s body=%s", resp.StatusCode, want, strings.TrimSpace(string(body)))
			}
		}
		return nil
	}

	var lastErr error
	healthy := false
	for i := 0; i < attempts; i++ {
		if err := checkOnce(); err == nil {
			healthy = true
			break
		} else {
			lastErr = err
		}
		time.Sleep(time.Duration(intervalMS) * time.Millisecond)
	}
	if !healthy {
		return lastErr
	}
	if stabilityDelayMS > 0 {
		time.Sleep(time.Duration(stabilityDelayMS) * time.Millisecond)
		if err := checkOnce(); err != nil {
			return fmt.Errorf("stability re-check failed: %w", err)
		}
	}
	return nil
}

func countSnapshotDevices(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var parsed struct {
		Devices       []json.RawMessage `json:"devices"`
		GhostSessions []json.RawMessage `json:"ghost_sessions"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0
	}
	return len(parsed.Devices) + len(parsed.GhostSessions)
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func unixHTTPClient(ctlSock string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, "unix", ctlSock)
			},
		},
	}
}

func runStatusClient(ctlSock string) int {
	client := unixHTTPClient(ctlSock, 10*time.Second)
	resp, err := client.Get("http://unix/status")
	if err != nil {
		fmt.Fprintf(os.Stderr, "status request failed: %v\n", err)
		return hotreload.ExitError
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "status failed (%d): %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
		return hotreload.ExitError
	}
	fmt.Println(strings.TrimSpace(string(body)))
	return hotreload.ExitOK
}

func runReloadClient(opts cliOptions) int {
	req := hotreload.ReloadRequest{
		ExpectVersion:     opts.expectVersion,
		HealthURL:         opts.healthURL,
		VersionURL:        opts.versionURL,
		StandbyTimeoutMS:  opts.standbyTimeoutMS,
		ReleaseTimeoutMS:  opts.releaseTimeoutMS,
		ActivateTimeoutMS: opts.activateTimeoutMS,
		QuietWindowMS:     opts.quietWindowMS,
		MaxQuietWaitMS:    opts.maxQuietWaitMS,
		HealthAttempts:    opts.healthAttempts,
		HealthIntervalMS:  opts.healthIntervalMS,
		StabilityDelayMS:  opts.stabilityDelayMS,
		DrainTimeoutMS:    opts.drainTimeoutMS,
	}
	payload, _ := json.Marshal(req)
	timeout := time.Duration(opts.standbyTimeoutMS+opts.releaseTimeoutMS+opts.activateTimeoutMS+opts.stabilityDelayMS+15000) * time.Millisecond
	client := unixHTTPClient(opts.ctlSock, timeout)
	resp, err := client.Post("http://unix/reload", "application/json", bytes.NewReader(payload))
	if err != nil {
		fmt.Fprintf(os.Stderr, "reload request failed: %v\n", err)
		return hotreload.ExitError
	}
	defer func() { _ = resp.Body.Close() }()
	var result hotreload.ReloadResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "decode reload response failed: %v\n", err)
		return hotreload.ExitError
	}
	if resp.StatusCode == http.StatusOK && result.Status == "ok" {
		fmt.Printf("hot_reload_ok version=%s previous=%s handoff_ms=%d restored_devices=%d\n",
			result.Version, result.PreviousVersion, result.HandoffMS, result.RestoredDevices)
		return hotreload.ExitOK
	}
	fmt.Fprintf(os.Stderr, "hot_reload_failed phase=%s error=%s\n", result.Phase, result.Error)
	switch {
	case result.ListenAddressChanged:
		return hotreload.ExitListenChanged
	case result.OldWorkerIntact:
		return hotreload.ExitStandbyFailed
	case result.NeedRollbackRecover:
		return hotreload.ExitActivateFail
	default:
		return hotreload.ExitError
	}
}

func runRecoverClient(opts cliOptions) int {
	req := hotreload.RecoverRequest{
		ExpectVersion:     opts.expectVersion,
		HealthURL:         opts.healthURL,
		VersionURL:        opts.versionURL,
		StandbyTimeoutMS:  opts.standbyTimeoutMS,
		ActivateTimeoutMS: opts.activateTimeoutMS,
		HealthAttempts:    opts.healthAttempts,
		HealthIntervalMS:  opts.healthIntervalMS,
		StabilityDelayMS:  opts.stabilityDelayMS,
	}
	payload, _ := json.Marshal(req)
	timeout := time.Duration(opts.standbyTimeoutMS+opts.activateTimeoutMS+opts.stabilityDelayMS+15000) * time.Millisecond
	client := unixHTTPClient(opts.ctlSock, timeout)
	resp, err := client.Post("http://unix/recover", "application/json", bytes.NewReader(payload))
	if err != nil {
		fmt.Fprintf(os.Stderr, "recover request failed: %v\n", err)
		return hotreload.ExitError
	}
	defer func() { _ = resp.Body.Close() }()
	var result hotreload.ReloadResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "decode recover response failed: %v\n", err)
		return hotreload.ExitError
	}
	if resp.StatusCode == http.StatusOK && result.Status == "ok" {
		fmt.Printf("recover_ok version=%s restored_devices=%d\n", result.Version, result.RestoredDevices)
		return hotreload.ExitOK
	}
	fmt.Fprintf(os.Stderr, "recover_failed phase=%s error=%s\n", result.Phase, result.Error)
	return hotreload.ExitError
}
