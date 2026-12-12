package protocol

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWithSourceGroupIDCopiesPacketAndOnlyChangesReservedField(t *testing.T) {
	original := EncodeDraARLv1("alice", "", SSIDGhostWeb, DraARLTypeTextMessage, DraARLDevModelBrowser, 0, "BG7AAA", []byte("hello"))
	enriched, ok := WithSourceGroupID(original, 123456)
	if !ok {
		t.Fatal("valid packet was rejected")
	}
	if binary.BigEndian.Uint32(enriched[DraARLv1ReservedOffset:DraARLv1HeaderSize]) != 123456 {
		t.Fatalf("reserved=%v", enriched[DraARLv1ReservedOffset:DraARLv1HeaderSize])
	}
	if !bytes.Equal(original[:DraARLv1ReservedOffset], enriched[:DraARLv1ReservedOffset]) ||
		!bytes.Equal(original[DraARLv1HeaderSize:], enriched[DraARLv1HeaderSize:]) {
		t.Fatal("source metadata changed packet fields outside Reserved")
	}
	if !bytes.Equal(original[DraARLv1ReservedOffset:DraARLv1HeaderSize], []byte{0, 0, 0, 0}) {
		t.Fatal("input packet was mutated")
	}
}

func TestWithSourceGroupIDRejectsInvalidInput(t *testing.T) {
	if _, ok := WithSourceGroupID(make([]byte, DraARLv1HeaderSize-1), 1); ok {
		t.Fatal("short packet accepted")
	}
	if _, ok := WithSourceGroupID(make([]byte, DraARLv1HeaderSize), 0); ok {
		t.Fatal("zero group accepted")
	}
}

func TestSanitizeForPublicMonitorClearsCredentialsAndKeepsVoiceFields(t *testing.T) {
	original := EncodeDraARLv1("secret-user", "secretpw12", 7, DraARLTypeOpus16K, DraARLDevModelBoxV1RF, 4601234, "BG7XXX", []byte{0x80, 0x01, 0x02})
	sanitized, ok := SanitizeForPublicMonitor(original, 1005)
	if !ok {
		t.Fatal("expected Type 5 voice packet to be sanitized")
	}
	var decoded DraARLv1Packet
	if err := decoded.Decode(sanitized); err != nil {
		t.Fatalf("failed to decode sanitized packet: %v", err)
	}
	if decoded.Username != "" {
		t.Fatalf("expected empty username, got %q", decoded.Username)
	}
	if decoded.DevicePassword != "" {
		t.Fatalf("expected empty device password, got %q", decoded.DevicePassword)
	}
	if decoded.CallSign != "BG7XXX" || decoded.SSID != 7 || decoded.Type != DraARLTypeOpus16K {
		t.Fatalf("unexpected preserved fields: callsign=%q ssid=%d type=%d", decoded.CallSign, decoded.SSID, decoded.Type)
	}
	if binary.BigEndian.Uint32(sanitized[DraARLv1ReservedOffset:DraARLv1HeaderSize]) != 1005 {
		t.Fatalf("expected source group 1005, got %v", sanitized[DraARLv1ReservedOffset:DraARLv1HeaderSize])
	}
	if !bytes.Equal(decoded.DATA, []byte{0x80, 0x01, 0x02}) {
		t.Fatalf("unexpected opus payload: %x", decoded.DATA)
	}
	// Original packet must remain untouched.
	var origDecoded DraARLv1Packet
	if err := origDecoded.Decode(original); err != nil || origDecoded.Username != "secret-user" || origDecoded.DevicePassword != "secretpw12" {
		t.Fatalf("original packet was mutated: %#v err=%v", origDecoded, err)
	}
}

func TestSanitizeForPublicMonitorRejectsNonVoicePackets(t *testing.T) {
	textPacket := EncodeDraARLv1("alice", "", SSIDGhostWeb, DraARLTypeTextMessage, DraARLDevModelBrowser, 0, "BG7AAA", []byte("hi"))
	if _, ok := SanitizeForPublicMonitor(textPacket, 999); ok {
		t.Fatal("Type 4 text packet must be rejected for public monitor")
	}
	heartbeatPacket := EncodeDraARLv1("alice", "", SSIDGhostWeb, DraARLTypeHeartbeat, DraARLDevModelBrowser, 0, "BG7AAA", nil)
	if _, ok := SanitizeForPublicMonitor(heartbeatPacket, 999); ok {
		t.Fatal("Type 2 heartbeat packet must be rejected for public monitor")
	}
}
