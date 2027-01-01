package hotreload

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	EnvControlFD = "DRAARL_HOTRELOAD_CTL_FD"
	EnvHTTPFD    = "DRAARL_HOTRELOAD_HTTP_FD"
	EnvUDPFD     = "DRAARL_HOTRELOAD_UDP_FD"
	EnvMode      = "DRAARL_HOTRELOAD_MODE"

	ModeCold    = "cold"
	ModeStandby = "standby"

	MsgStandbyReady   = "standby_ready"
	MsgActiveReleased = "active_released"
	MsgActiveReady    = "active_ready"
	MsgError          = "error"

	MsgReleaseActive = "release_active"
	MsgActivate      = "activate"
	MsgShutdown      = "shutdown"

	ExitOK            = 0
	ExitError         = 1
	ExitStandbyFailed = 20
	ExitActivateFail  = 21
	ExitListenChanged = 22

	maxControlLineBytes = 4 * 1024 * 1024
)

// ControlMessage is exchanged between draarl-master and a managed worker as
// newline-delimited JSON over an inherited Unix socket pair.
type ControlMessage struct {
	Type           string          `json:"type"`
	Version        string          `json:"version,omitempty"`
	Error          string          `json:"error,omitempty"`
	QuietWindowMS  int             `json:"quiet_window_ms,omitempty"`
	MaxWaitMS      int             `json:"max_wait_ms,omitempty"`
	DrainTimeoutMS int             `json:"drain_timeout_ms,omitempty"`
	Snapshot       json.RawMessage `json:"snapshot,omitempty"`
}

// Conn sends and receives newline-delimited ControlMessage frames.
type Conn struct {
	rwc     io.ReadWriteCloser
	scanner *bufio.Scanner
	writeMu sync.Mutex
}

// NewConn wraps a bidirectional stream as a ControlMessage channel.
func NewConn(rwc io.ReadWriteCloser) *Conn {
	scanner := bufio.NewScanner(rwc)
	scanner.Buffer(make([]byte, 64*1024), maxControlLineBytes)
	return &Conn{
		rwc:     rwc,
		scanner: scanner,
	}
}

// Send writes a single JSON line message.
func (c *Conn) Send(msg ControlMessage) error {
	if c == nil || c.rwc == nil {
		return errors.New("hotreload control connection is nil")
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal control message: %w", err)
	}
	payload = append(payload, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.rwc.Write(payload); err != nil {
		return fmt.Errorf("write control message: %w", err)
	}
	return nil
}

// Receive reads the next JSON line message.
func (c *Conn) Receive() (ControlMessage, error) {
	if c == nil || c.scanner == nil {
		return ControlMessage{}, errors.New("hotreload control connection is nil")
	}
	if !c.scanner.Scan() {
		if err := c.scanner.Err(); err != nil {
			return ControlMessage{}, fmt.Errorf("read control message: %w", err)
		}
		return ControlMessage{}, io.EOF
	}
	var msg ControlMessage
	if err := json.Unmarshal(c.scanner.Bytes(), &msg); err != nil {
		return ControlMessage{}, fmt.Errorf("unmarshal control message: %w", err)
	}
	return msg, nil
}

// Close closes the underlying stream.
func (c *Conn) Close() error {
	if c == nil || c.rwc == nil {
		return nil
	}
	return c.rwc.Close()
}

// StatusResponse is returned by draarl-master GET /status.
type StatusResponse struct {
	MasterPID         int    `json:"master_pid"`
	WorkerPID         int    `json:"worker_pid"`
	WorkerVersion     string `json:"worker_version"`
	State             string `json:"state"`
	HTTPAddr          string `json:"http_addr"`
	UDPAddr           string `json:"udp_addr"`
	ReloadCount       int    `json:"reload_count"`
	LastReloadAt      string `json:"last_reload_at,omitempty"`
	LastError         string `json:"last_error,omitempty"`
	HasCachedSnapshot bool   `json:"has_cached_snapshot"`
	CachedDevices     int    `json:"cached_devices"`
	UptimeSeconds     int64  `json:"uptime_s"`
	WorkerRestarts    int    `json:"worker_restarts"`
	LastHandoffMS     int64  `json:"last_handoff_ms"`
}

// ReloadRequest is sent to draarl-master POST /reload.
type ReloadRequest struct {
	ExpectVersion     string `json:"expect_version,omitempty"`
	HealthURL         string `json:"health_url,omitempty"`
	VersionURL        string `json:"version_url,omitempty"`
	StandbyTimeoutMS  int    `json:"standby_timeout_ms,omitempty"`
	ReleaseTimeoutMS  int    `json:"release_timeout_ms,omitempty"`
	ActivateTimeoutMS int    `json:"activate_timeout_ms,omitempty"`
	QuietWindowMS     int    `json:"quiet_window_ms,omitempty"`
	MaxQuietWaitMS    int    `json:"max_quiet_wait_ms,omitempty"`
	HealthAttempts    int    `json:"health_attempts,omitempty"`
	HealthIntervalMS  int    `json:"health_interval_ms,omitempty"`
	StabilityDelayMS  int    `json:"stability_delay_ms,omitempty"`
	DrainTimeoutMS    int    `json:"drain_timeout_ms,omitempty"`
}

// RecoverRequest is sent to draarl-master POST /recover.
type RecoverRequest struct {
	ExpectVersion     string `json:"expect_version,omitempty"`
	HealthURL         string `json:"health_url,omitempty"`
	VersionURL        string `json:"version_url,omitempty"`
	StandbyTimeoutMS  int    `json:"standby_timeout_ms,omitempty"`
	ActivateTimeoutMS int    `json:"activate_timeout_ms,omitempty"`
	HealthAttempts    int    `json:"health_attempts,omitempty"`
	HealthIntervalMS  int    `json:"health_interval_ms,omitempty"`
	StabilityDelayMS  int    `json:"stability_delay_ms,omitempty"`
}

// ReloadResponse is returned by draarl-master POST /reload and POST /recover.
type ReloadResponse struct {
	Status               string `json:"status"`
	Phase                string `json:"phase,omitempty"`
	Version              string `json:"version,omitempty"`
	PreviousVersion      string `json:"previous_version,omitempty"`
	OldWorkerIntact      bool   `json:"old_worker_intact,omitempty"`
	NeedRollbackRecover  bool   `json:"need_rollback_recover,omitempty"`
	ListenAddressChanged bool   `json:"listen_address_changed,omitempty"`
	RestoredDevices      int    `json:"restored_devices,omitempty"`
	HandoffMS            int64  `json:"handoff_ms,omitempty"`
	Error                string `json:"error,omitempty"`
}
