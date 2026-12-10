package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hop/internal/config"
	"hop/internal/daemon"
	"hop/internal/protocol"
)

func TestMCPProtocolAndPeerDiscoveryTool(t *testing.T) {
	cfg := &config.Config{
		NodeID:        "node_mcp",
		Name:          "win-wsl",
		ClusterID:     "cl_mcp",
		ClusterSecret: "secret_mcp_123456",
		Port:          0,
		Tags:          []string{"linux", "agy"},
		Agents:        []string{"agy"},
		Adapter:       "inbox",
	}
	d, err := daemon.New(t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background(), "127.0.0.1:0", false); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Stop() }()

	d.Registry().Upsert(protocol.Peer{
		NodeID:    "node_mac",
		Name:      "my-mac",
		ClusterID: cfg.ClusterID,
		OS:        "macos",
		Arch:      "arm64",
		Addr:      "192.168.1.42:42700",
		Tags:      []string{"macos", "xcode"},
		Agents:    []string{"agy"},
		LastSeen:  time.Now().UTC(),
	})

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"hop_peers","arguments":{}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	srv := NewServerWithAddr(daemon.NewClient(cfg), d.LocalAddr())
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("MCP Serve error: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 responses (notifications ignored), got %d:\n%s", len(lines), out.String())
	}

	var initResp rpcResponse
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil {
		t.Fatal(err)
	}
	if initResp.Error != nil {
		t.Fatalf("initialize returned error: %+v", initResp.Error)
	}

	if !strings.Contains(lines[1], "hop_handoff") || !strings.Contains(lines[1], "hop_inbox") {
		t.Fatalf("tools/list missing expected tools: %s", lines[1])
	}
	if !strings.Contains(lines[2], "my-mac") || !strings.Contains(lines[2], "xcode") {
		t.Fatalf("hop_peers call did not return mocked peer: %s", lines[2])
	}
}
