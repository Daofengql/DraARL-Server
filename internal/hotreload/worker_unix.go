//go:build unix

package hotreload

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// SupportedCapabilities advertises Route B hot-reload support on Unix.
const SupportedCapabilities = "migrate-only,migrate-check,schema-fingerprint,hotreload-v1"

// WorkerEnv holds the control channel and pre-bound sockets inherited from draarl-master.
type WorkerEnv struct {
	Mode        string
	Control     *Conn
	TCPListener net.Listener
	UDPConn     *net.UDPConn
}

// Close closes any inherited handles that are still open.
func (w *WorkerEnv) Close() error {
	if w == nil {
		return nil
	}
	var errs []error
	if w.Control != nil {
		errs = append(errs, w.Control.Close())
	}
	if w.TCPListener != nil {
		errs = append(errs, w.TCPListener.Close())
	}
	if w.UDPConn != nil {
		errs = append(errs, w.UDPConn.Close())
	}
	return errors.Join(errs...)
}

// FromEnv inspects process environment variables and reconstructs inherited
// control, TCP, and UDP handles when launched under draarl-master.
func FromEnv() (*WorkerEnv, bool, error) {
	rawCtl := strings.TrimSpace(os.Getenv(EnvControlFD))
	if rawCtl == "" {
		return nil, false, nil
	}
	ctlFD, err := parseInheritedFD(EnvControlFD, rawCtl)
	if err != nil {
		return nil, true, err
	}
	httpFD, err := parseInheritedFD(EnvHTTPFD, os.Getenv(EnvHTTPFD))
	if err != nil {
		return nil, true, err
	}
	udpFD, err := parseInheritedFD(EnvUDPFD, os.Getenv(EnvUDPFD))
	if err != nil {
		return nil, true, err
	}

	ctlFile := os.NewFile(uintptr(ctlFD), "hotreload-ctl") // #nosec G115 -- parseInheritedFD guarantees ctlFD >= 3.
	ctlConn, err := net.FileConn(ctlFile)
	_ = ctlFile.Close()
	if err != nil {
		return nil, true, fmt.Errorf("open inherited control socket: %w", err)
	}

	httpFile := os.NewFile(uintptr(httpFD), "hotreload-http") // #nosec G115 -- parseInheritedFD guarantees httpFD >= 3.
	tcpListener, err := net.FileListener(httpFile)
	_ = httpFile.Close()
	if err != nil {
		_ = ctlConn.Close()
		return nil, true, fmt.Errorf("open inherited HTTP listener: %w", err)
	}

	udpFile := os.NewFile(uintptr(udpFD), "hotreload-udp") // #nosec G115 -- parseInheritedFD guarantees udpFD >= 3.
	packetConn, err := net.FilePacketConn(udpFile)
	_ = udpFile.Close()
	if err != nil {
		_ = ctlConn.Close()
		_ = tcpListener.Close()
		return nil, true, fmt.Errorf("open inherited UDP socket: %w", err)
	}
	udpConn, ok := packetConn.(*net.UDPConn)
	if !ok {
		_ = packetConn.Close()
		_ = ctlConn.Close()
		_ = tcpListener.Close()
		return nil, true, fmt.Errorf("inherited UDP FD is %T, want *net.UDPConn", packetConn)
	}

	mode := strings.TrimSpace(os.Getenv(EnvMode))
	if mode == "" {
		mode = ModeCold
	}
	if mode != ModeCold && mode != ModeStandby {
		_ = udpConn.Close()
		_ = tcpListener.Close()
		_ = ctlConn.Close()
		return nil, true, fmt.Errorf("unsupported %s value %q", EnvMode, mode)
	}

	return &WorkerEnv{
		Mode:        mode,
		Control:     NewConn(ctlConn),
		TCPListener: tcpListener,
		UDPConn:     udpConn,
	}, true, nil
}

func parseInheritedFD(name, raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, fmt.Errorf("missing %s", name)
	}
	fd, err := strconv.Atoi(trimmed)
	if err != nil || fd < 3 {
		return 0, fmt.Errorf("invalid %s=%q", name, raw)
	}
	return fd, nil
}
