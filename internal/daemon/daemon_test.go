package daemon

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hop/internal/config"
	"hop/internal/protocol"
)

func startTestNode(t *testing.T, name, clusterID, secret, adapterMode string, tags []string) (*Daemon, string) {
	t.Helper()
	home := t.TempDir()
	cfg := &config.Config{
		NodeID:        "node_" + name,
		Name:          name,
		ClusterID:     clusterID,
		ClusterSecret: secret,
		Port:          0,
		Tags:          tags,
		Agents:        []string{"agy"},
		Adapter:       adapterMode,
	}
	d, err := New(home, cfg)
	if err != nil {
		t.Fatalf("New daemon %s: %v", name, err)
	}
	if err := d.Start(context.Background(), "127.0.0.1:0", false); err != nil {
		t.Fatalf("Start daemon %s: %v", name, err)
	}
	t.Cleanup(func() { _ = d.Stop() })
	return d, d.LocalAddr()
}

func TestTwoNodePeerToPeerRelayAndArtifactTransfer(t *testing.T) {
	clusterID := "cl_lan_test"
	secret := "0123456789abcdef0123456789abcdef"

	// Node A (Windows/WSL) and Node B (Mac running echo adapter)
	nodeA, _ := startTestNode(t, "win-wsl", clusterID, secret, "inbox", []string{"linux", "wsl", "git"})
	nodeB, _ := startTestNode(t, "my-mac", clusterID, secret, "echo", []string{"macos", "xcode", "agy"})

	// Pair nodes in each other's registry (simulating LAN discovery)
	nodeA.Registry().Upsert(protocol.Peer{
		NodeID:    nodeB.cfg.NodeID,
		Name:      nodeB.cfg.Name,
		ClusterID: clusterID,
		OS:        "macos",
		Addr:      nodeB.AdvertiseAddr(),
		Tags:      nodeB.cfg.Tags,
		Agents:    nodeB.cfg.Agents,
		LastSeen:  time.Now().UTC(),
	})
	nodeB.Registry().Upsert(protocol.Peer{
		NodeID:    nodeA.cfg.NodeID,
		Name:      nodeA.cfg.Name,
		ClusterID: clusterID,
		OS:        "linux",
		Addr:      nodeA.AdvertiseAddr(),
		Tags:      nodeA.cfg.Tags,
		Agents:    nodeA.cfg.Agents,
		LastSeen:  time.Now().UTC(),
	})

	// Create a local file on Node A to attach with the relay baton
	sampleFile := filepath.Join(t.TempDir(), "build.log")
	if err := os.WriteFile(sampleFile, []byte("error: missing macOS SDK symbol"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Node A hands off by capability tag ("tag:xcode")!
	th, err := nodeA.HandoffLocal(context.Background(), protocol.LocalHandoffRequest{
		Target:      "tag:xcode",
		Goal:        "Fix macOS build failure",
		MySummary:   "Captured failing build log",
		NextStep:    "Inspect log and run xcodebuild",
		AttachFiles: []string{sampleFile},
	})
	if err != nil {
		t.Fatalf("HandoffLocal failed: %v", err)
	}
	if th.CurrentHolderName != "my-mac" || th.HopCount != 1 {
		t.Fatalf("unexpected handoff state: holder=%s hop=%d", th.CurrentHolderName, th.HopCount)
	}

	// Wait for Node B's echo adapter to complete and push sync back to Node A (origin_node).
	deadline := time.Now().Add(3 * time.Second)
	var synced *protocol.Thread
	for time.Now().Before(deadline) {
		got, err := nodeA.store.GetThread(th.ThreadID)
		if err == nil && got.Status == protocol.StatusCompleted {
			synced = got
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if synced == nil {
		t.Fatalf("origin node did not receive completion sync for %s", th.ThreadID)
	}
	if !strings.Contains(synced.FinalSummary, "echo from my-mac") {
		t.Fatalf("unexpected final summary: %q", synced.FinalSummary)
	}

	// Verify artifact was automatically downloaded on Node B
	thOnB, err := nodeB.store.GetThread(th.ThreadID)
	if err != nil {
		t.Fatalf("load thread on Node B: %v", err)
	}
	if len(thOnB.Artifacts) != 1 || thOnB.Artifacts[0].LocalPath == "" {
		t.Fatalf("expected downloaded artifact on Node B, got: %+v", thOnB.Artifacts)
	}
	data, err := os.ReadFile(thOnB.Artifacts[0].LocalPath)
	if err != nil || string(data) != "error: missing macOS SDK symbol" {
		t.Fatalf("downloaded artifact mismatch: err=%v data=%q", err, string(data))
	}
}

func TestMaxHopsGuardAndJoinTokenFlow(t *testing.T) {
	clusterID := "cl_guard"
	secret := "fedcba9876543210fedcba9876543210"

	nodeA, addrA := startTestNode(t, "node-a", clusterID, secret, "inbox", []string{"linux"})
	nodeB, _ := startTestNode(t, "node-b", clusterID, secret, "inbox", []string{"macos"})

	// Test invite + join flow
	invite := nodeA.CurrentInvite()
	resp, err := JoinCluster(context.Background(), addrA, protocol.JoinRequest{
		Token:    invite.PIN,
		NodeName: "mac-new",
		OS:       "macos",
		Arch:     "arm64",
	})
	if err != nil {
		t.Fatalf("JoinCluster with valid PIN failed: %v", err)
	}
	if resp.ClusterID != clusterID || resp.ClusterSecret != secret {
		t.Fatalf("join returned wrong credentials: %+v", resp)
	}
	if _, err := JoinCluster(context.Background(), addrA, protocol.JoinRequest{Token: "000000"}); err == nil {
		t.Fatalf("expected invalid PIN to be rejected")
	}

	// Unauthorized request to authenticated endpoint must fail with 401
	rawResp, err := http.Get("http://" + addrA + "/api/v1/peers")
	if err != nil {
		t.Fatalf("GET /api/v1/peers: %v", err)
	}
	_ = rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unsigned request, got %d", rawResp.StatusCode)
	}

	// Test max_hops=1 enforcement
	nodeA.Registry().Upsert(protocol.Peer{
		NodeID:    nodeB.cfg.NodeID,
		Name:      nodeB.cfg.Name,
		ClusterID: clusterID,
		Addr:      nodeB.AdvertiseAddr(),
		LastSeen:  time.Now().UTC(),
	})
	nodeB.Registry().Upsert(protocol.Peer{
		NodeID:    nodeA.cfg.NodeID,
		Name:      nodeA.cfg.Name,
		ClusterID: clusterID,
		Addr:      nodeA.AdvertiseAddr(),
		LastSeen:  time.Now().UTC(),
	})

	th, err := nodeA.HandoffLocal(context.Background(), protocol.LocalHandoffRequest{
		Target:   "node-b",
		Goal:     "test loop guard",
		NextStep: "bounce back",
		MaxHops:  1,
	})
	if err != nil {
		t.Fatalf("hop 1 failed: %v", err)
	}

	// Attempting hop 2 on Node B must trigger max_hops pause
	_, err = nodeB.HandoffLocal(context.Background(), protocol.LocalHandoffRequest{
		ThreadID: th.ThreadID,
		Target:   "node-a",
		NextStep: "exceed limit",
	})
	if err == nil || !strings.Contains(err.Error(), "max_hops") {
		t.Fatalf("expected max_hops guard error, got: %v", err)
	}
}

func TestCompleteArtifactDownloadedBackToOrigin(t *testing.T) {
	clusterID := "cl_complete_art"
	secret := "00112233445566778899aabbccddeeff"

	nodeA, _ := startTestNode(t, "node-a", clusterID, secret, "inbox", []string{"linux"})
	nodeB, _ := startTestNode(t, "node-b", clusterID, secret, "inbox", []string{"macos"})

	nodeA.Registry().Upsert(protocol.Peer{
		NodeID:    nodeB.cfg.NodeID,
		Name:      nodeB.cfg.Name,
		ClusterID: clusterID,
		Addr:      nodeB.AdvertiseAddr(),
		LastSeen:  time.Now().UTC(),
	})

	th, err := nodeA.HandoffLocal(context.Background(), protocol.LocalHandoffRequest{
		Target:   "node-b",
		Goal:     "Capture result artifact",
		NextStep: "Generate report and complete",
	})
	if err != nil {
		t.Fatalf("HandoffLocal: %v", err)
	}

	reportFile := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(reportFile, []byte("xcodebuild succeeded"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := nodeB.CompleteLocal(context.Background(), protocol.LocalCompleteRequest{
		ThreadID:     th.ThreadID,
		FinalSummary: "All tests passed on macOS",
		AttachFiles:  []string{reportFile},
	}); err != nil {
		t.Fatalf("CompleteLocal: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var synced *protocol.Thread
	for time.Now().Before(deadline) {
		got, err := nodeA.store.GetThread(th.ThreadID)
		if err == nil && got.Status == protocol.StatusCompleted {
			synced = got
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if synced == nil {
		t.Fatalf("origin node did not receive completion sync")
	}
	if len(synced.Artifacts) != 1 || synced.Artifacts[0].LocalPath == "" {
		t.Fatalf("expected completion artifact downloaded on origin, got: %+v", synced.Artifacts)
	}
	if !strings.HasPrefix(synced.Artifacts[0].LocalPath, nodeA.homeDir) {
		t.Fatalf("expected artifact local path inside nodeA home %s, got %s", nodeA.homeDir, synced.Artifacts[0].LocalPath)
	}
	content, err := os.ReadFile(synced.Artifacts[0].LocalPath)
	if err != nil || string(content) != "xcodebuild succeeded" {
		t.Fatalf("unexpected downloaded completion artifact: err=%v content=%q", err, string(content))
	}
}
