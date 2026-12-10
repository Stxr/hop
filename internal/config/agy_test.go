package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRegisterAgyPreservesExistingServersAndHandlesEmptyFile(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Case 1: Empty 0-byte mcp_config.json (common fresh install state).
	mcpPath := filepath.Join(cfgDir, "mcp_config.json")
	if err := os.WriteFile(mcpPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := RegisterAgy(home, "/usr/local/bin/hop")
	if err != nil {
		t.Fatalf("RegisterAgy on empty file failed: %v", err)
	}
	if _, err := os.Stat(res.SkillPath); err != nil {
		t.Fatalf("expected skill file at %s: %v", res.SkillPath, err)
	}

	// Case 2: Existing server entry must be preserved.
	existing := `{"mcpServers":{"other":{"command":"node","args":["srv.js"]}}}`
	if err := os.WriteFile(mcpPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterAgy(home, "/usr/local/bin/hop"); err != nil {
		t.Fatalf("RegisterAgy on existing config failed: %v", err)
	}
	raw, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal updated mcp_config.json: %v", err)
	}
	if _, ok := parsed["mcpServers"]["other"]; !ok {
		t.Fatalf("existing server entry was lost: %s", string(raw))
	}
	if _, ok := parsed["mcpServers"]["hop"]; !ok {
		t.Fatalf("hop server entry was not registered: %s", string(raw))
	}
}
