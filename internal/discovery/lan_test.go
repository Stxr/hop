package discovery

import (
	"testing"
	"time"

	"hop/internal/protocol"
)

func TestRegistryResolveByNameAndTag(t *testing.T) {
	reg := NewRegistry("node_self", "cl_1")
	now := time.Now().UTC()

	reg.Upsert(protocol.Peer{
		NodeID:    "node_self",
		Name:      "win-pc",
		ClusterID: "cl_1",
		OS:        "windows",
		LastSeen:  now,
	})
	reg.Upsert(protocol.Peer{
		NodeID:    "node_other_cluster",
		Name:      "stranger",
		ClusterID: "cl_other",
		OS:        "macos",
		LastSeen:  now,
	})
	reg.Upsert(protocol.Peer{
		NodeID:    "node_mac_busy",
		Name:      "mac-busy",
		ClusterID: "cl_1",
		OS:        "macos",
		Tags:      []string{"macos", "xcode"},
		Busy:      true,
		LastSeen:  now,
	})
	reg.Upsert(protocol.Peer{
		NodeID:    "node_mac_idle",
		Name:      "mac-mini",
		ClusterID: "cl_1",
		OS:        "macos",
		Tags:      []string{"macos", "xcode"},
		Busy:      false,
		LastSeen:  now,
	})

	peers := reg.List()
	if len(peers) != 2 {
		t.Fatalf("expected 2 peers in cluster (excluding self and other cluster), got %d", len(peers))
	}

	p, err := reg.Resolve("mac-busy")
	if err != nil || p.NodeID != "node_mac_busy" {
		t.Fatalf("resolve by exact name failed: %+v, err=%v", p, err)
	}

	// Tag resolution should prefer non-busy peers.
	p, err = reg.Resolve("tag:xcode")
	if err != nil || p.NodeID != "node_mac_idle" {
		t.Fatalf("expected idle peer for tag:xcode, got %+v (err=%v)", p, err)
	}

	// Bare tag fallback should also work.
	p, err = reg.Resolve("macos")
	if err != nil || p.NodeID != "node_mac_idle" {
		t.Fatalf("expected idle peer for bare tag macos, got %+v (err=%v)", p, err)
	}
}
