package handler

import (
	"testing"

	"draarl/internal/gormdb"
)

func TestCanDeviceSelfSwitchToGroup(t *testing.T) {
	owner := &gormdb.User{ID: 10, Roles: "user"}
	other := &gormdb.User{ID: 20, Roles: "user"}
	admin := &gormdb.User{ID: 1, Roles: "admin"}

	pub := &gormdb.Group{ID: 1000, Type: groupTypePublic, OwerID: 1}
	priv := &gormdb.Group{ID: 2000, Type: groupTypePrivate, OwerID: 10}

	if !canDeviceSelfSwitchToGroup(other, pub, false) {
		t.Fatal("public group must be switchable")
	}
	if !canDeviceSelfSwitchToGroup(owner, priv, false) {
		t.Fatal("private group owner must be allowed")
	}
	if !canDeviceSelfSwitchToGroup(admin, priv, false) {
		t.Fatal("admin must be allowed")
	}
	if !canDeviceSelfSwitchToGroup(other, priv, true) {
		t.Fatal("verified member must be allowed")
	}
	if canDeviceSelfSwitchToGroup(other, priv, false) {
		t.Fatal("unjoined user must be rejected from private group")
	}
}

func TestParseSelfListOptions(t *testing.T) {
	compact, limit, offset := parseSelfListOptions("", "", "")
	if compact || limit != 200 || offset != 0 {
		t.Fatalf("unexpected defaults: compact=%v limit=%d offset=%d", compact, limit, offset)
	}
	compact, limit, offset = parseSelfListOptions("1", "20", "40")
	if !compact || limit != 20 || offset != 40 {
		t.Fatalf("unexpected parsed options: compact=%v limit=%d offset=%d", compact, limit, offset)
	}
	compact, limit, offset = parseSelfListOptions("true", "999", "-5")
	if !compact || limit != 200 || offset != 0 {
		t.Fatalf("unexpected clamped high options: compact=%v limit=%d offset=%d", compact, limit, offset)
	}
	compact, limit, offset = parseSelfListOptions("0", "0", "abc")
	if compact || limit != 1 || offset != 0 {
		t.Fatalf("unexpected clamped low options: compact=%v limit=%d offset=%d", compact, limit, offset)
	}
}
