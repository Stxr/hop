package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hop/internal/protocol"
)

func TestThreadPersistenceAndInbox(t *testing.T) {
	dir := t.TempDir()
	st, err := New(dir)
	if err != nil {
		t.Fatalf("New store: %v", err)
	}

	now := time.Now().UTC()
	th := &protocol.Thread{
		ThreadID:           "th_001",
		OriginNodeID:       "node_win",
		OriginNodeName:     "win-pc",
		CurrentHolderID:    "node_mac",
		CurrentHolderName:  "my-mac",
		Status:             protocol.StatusActive,
		Goal:               "build on mac",
		CurrentInstruction: "run swift test",
		HopCount:           1,
		MaxHops:            6,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := st.SaveThread(th); err != nil {
		t.Fatalf("SaveThread: %v", err)
	}

	got, err := st.GetThread("th_001")
	if err != nil {
		t.Fatalf("GetThread: %v", err)
	}
	if got.Goal != th.Goal || got.CurrentHolderID != "node_mac" {
		t.Fatalf("unexpected thread loaded: %+v", got)
	}

	inboxMac, err := st.ListInbox("node_mac")
	if err != nil || len(inboxMac) != 1 {
		t.Fatalf("expected 1 inbox item for node_mac, got %d (err=%v)", len(inboxMac), err)
	}
	inboxWin, err := st.ListInbox("node_win")
	if err != nil || len(inboxWin) != 0 {
		t.Fatalf("expected 0 inbox items for node_win, got %d (err=%v)", len(inboxWin), err)
	}
}

func TestArtifactStoreAndLookup(t *testing.T) {
	dir := t.TempDir()
	st, err := New(dir)
	if err != nil {
		t.Fatalf("New store: %v", err)
	}

	content := []byte("diff --git a/main.go b/main.go\n+hello\n")
	ref, err := st.PutArtifactReader("th_002", "../evil/changes.patch", "git_patch", "node_win", "127.0.0.1:42700", bytes.NewReader(content))
	if err != nil {
		t.Fatalf("PutArtifactReader: %v", err)
	}
	if ref.Name != "changes.patch" {
		t.Fatalf("expected sanitized filename changes.patch, got %q", ref.Name)
	}
	if ref.Size != int64(len(content)) {
		t.Fatalf("expected size %d, got %d", len(content), ref.Size)
	}

	path, err := st.FindArtifactPath("th_002", ref.ID)
	if err != nil {
		t.Fatalf("FindArtifactPath: %v", err)
	}
	if filepath.Dir(path) != filepath.Join(dir, "artifacts", "th_002") {
		t.Fatalf("artifact escaped directory: %s", path)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("artifact content mismatch: err=%v", err)
	}
}
