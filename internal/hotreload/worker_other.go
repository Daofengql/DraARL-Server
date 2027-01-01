//go:build !unix

package hotreload

import "net"

// SupportedCapabilities advertises capabilities supported on non-Unix platforms.
const SupportedCapabilities = "migrate-only,migrate-check,schema-fingerprint"

// WorkerEnv is unused on non-Unix platforms.
type WorkerEnv struct {
	Mode        string
	Control     *Conn
	TCPListener net.Listener
	UDPConn     *net.UDPConn
}

// Close is a no-op on non-Unix platforms.
func (w *WorkerEnv) Close() error { return nil }

// FromEnv always reports standalone mode on non-Unix platforms.
func FromEnv() (*WorkerEnv, bool, error) {
	return nil, false, nil
}
