package main

import (
	"encoding/json"
	"testing"
)

func TestGeneratedContractIncludesProtectedRoutesAndRequests(t *testing.T) {
	data, err := generate("../..")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Paths["/api/devices/{id}"]["put"]["security"] == nil {
		t.Fatal("device mutation lost authentication documentation")
	}
	if doc.Paths["/metrics"]["get"]["x-required-role"] != "admin" {
		t.Fatal("metrics admin requirement missing")
	}
	if doc.Paths["/api/auth/login"]["post"]["requestBody"] == nil {
		t.Fatal("login request schema missing")
	}
	if doc.Paths["/api/radio/sessions/{session_id}/routing"]["put"] == nil {
		t.Fatal("registered radio route missing")
	}
	if doc.Paths["/api/device/self/token"]["post"]["requestBody"] == nil {
		t.Fatal("device self token request schema missing")
	}
	groupsOp := doc.Paths["/api/device/self/groups"]["get"]
	if groupsOp["security"] == nil || groupsOp["x-auth-scope"] != "device-control" {
		t.Fatalf("device self groups auth metadata missing: %#v", groupsOp)
	}
	params, _ := groupsOp["parameters"].([]any)
	paramNames := map[string]bool{}
	for _, item := range params {
		if m, ok := item.(map[string]any); ok {
			if name, ok := m["name"].(string); ok {
				paramNames[name] = true
			}
		}
	}
	for _, want := range []string{"compact", "limit", "offset"} {
		if !paramNames[want] {
			t.Fatalf("device self groups missing query param %q: %#v", want, paramNames)
		}
	}
	if doc.Paths["/api/device/self/group"]["put"]["requestBody"] == nil {
		t.Fatal("device self group switch request schema missing")
	}
	if doc.Paths["/api/auth/qr/status"]["post"]["requestBody"] == nil {
		t.Fatal("qr status post request schema missing")
	}
}
