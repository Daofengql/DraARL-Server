package hotreload

import (
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"
)

func TestControlConnRoundTripAndLargeSnapshot(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	tx := NewConn(client)
	rx := NewConn(server)

	largePayload := map[string]string{
		"blob": strings.Repeat("x", 256*1024),
	}
	raw, err := json.Marshal(largePayload)
	if err != nil {
		t.Fatal(err)
	}

	sent := ControlMessage{
		Type:           MsgActiveReleased,
		Version:        "v2.0.2-alpha3",
		QuietWindowMS:  400,
		MaxWaitMS:      2500,
		DrainTimeoutMS: 5000,
		Snapshot:       raw,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- tx.Send(sent)
	}()

	got, err := rx.Receive()
	if err != nil {
		t.Fatalf("receive failed: %v", err)
	}
	if sendErr := <-errCh; sendErr != nil {
		t.Fatalf("send failed: %v", sendErr)
	}
	if got.Type != sent.Type || got.Version != sent.Version || got.QuietWindowMS != sent.QuietWindowMS {
		t.Fatalf("unexpected message: %+v", got)
	}
	if !bytes.Equal(got.Snapshot, sent.Snapshot) {
		t.Fatalf("snapshot mismatch: got %d bytes want %d", len(got.Snapshot), len(sent.Snapshot))
	}
}
