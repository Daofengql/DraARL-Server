package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadListenConfigMatchesDraARLConfigCasing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := `
System:
  Host: "127.0.0.1"
  Port: "60180"
Web:
  Port: "19080"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadListenConfig(path, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":19080" || cfg.UDPNetwork != "udp4" || cfg.UDPAddr != "127.0.0.1:60180" {
		t.Fatalf("unexpected listen config: %+v", cfg)
	}
}
