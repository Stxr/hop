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

func TestSaveThreadIfNewerPreventsStaleOverwrite(t *testing.T) {
	st, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	completed := &protocol.Thread{
		ThreadID:  "th_race",
		Status:    protocol.StatusCompleted,
		HopCount:  1,
		UpdatedAt: now,
		History: []protocol.HopEntry{
			{Hop: 1, Action: "handoff"},
			{Hop: 1, Action: "complete"},
		},
	}
	if saved, err := st.SaveThreadIfNewer(completed); err != nil || !saved {
		t.Fatalf("expected initial save to succeed: saved=%v err=%v", saved, err)
	}

	// Older handoff commit arriving after fast peer completion must NOT overwrite.
	staleHandoff := &protocol.Thread{
		ThreadID:  "th_race",
		Status:    protocol.StatusActive,
		HopCount:  1,
		UpdatedAt: now.Add(time.Second),
		History: []protocol.HopEntry{
			{Hop: 1, Action: "handoff"},
		},
	}
	if saved, err := st.SaveThreadIfNewer(staleHandoff); err != nil || saved {
		t.Fatalf("expected stale handoff not to overwrite completed thread: saved=%v err=%v", saved, err)
	}
	got, err := st.GetThread("th_race")
	if err != nil || got.Status != protocol.StatusCompleted {
		t.Fatalf("expected completed status preserved, got %+v (err=%v)", got, err)
	}
}
