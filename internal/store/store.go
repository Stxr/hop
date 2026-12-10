package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"hop/internal/crypto"
	"hop/internal/protocol"
)

// Store persists relay threads and artifacts locally under ~/.hop.
type Store struct {
	mu           sync.RWMutex
	threadsDir   string
	artifactsDir string
}

// New initializes local thread and artifact directories under homeDir.
func New(homeDir string) (*Store, error) {
	tDir := filepath.Join(homeDir, "threads")
	aDir := filepath.Join(homeDir, "artifacts")
	if err := os.MkdirAll(tDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(aDir, 0o700); err != nil {
		return nil, err
	}
	return &Store{
		threadsDir:   tDir,
		artifactsDir: aDir,
	}, nil
}

func sanitizeID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) {
		return "", fmt.Errorf("invalid id %q", id)
	}
	return id, nil
}

func safeFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == ".." {
		return "artifact.bin"
	}
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "artifact.bin"
	}
	return out
}

// SaveThread atomically saves a relay thread.
func (s *Store) SaveThread(t *protocol.Thread) error {
	id, err := sanitizeID(t.ThreadID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeThreadLocked(id, t)
}

// SaveThreadIfNewer atomically saves t unless the stored snapshot is already newer
// (higher HopCount, longer History, or later UpdatedAt). Returns true if t was saved.
func (s *Store) SaveThreadIfNewer(t *protocol.Thread) (bool, error) {
	id, err := sanitizeID(t.ThreadID)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	path := filepath.Join(s.threadsDir, id+".json")
	if data, err := os.ReadFile(path); err == nil {
		var existing protocol.Thread
		if err := json.Unmarshal(data, &existing); err == nil {
			if isStrictlyNewer(&existing, t) {
				return false, nil
			}
		}
	}
	if err := s.writeThreadLocked(id, t); err != nil {
		return false, err
	}
	return true, nil
}

func isStrictlyNewer(existing, candidate *protocol.Thread) bool {
	if existing.HopCount != candidate.HopCount {
		return existing.HopCount > candidate.HopCount
	}
	if len(existing.History) != len(candidate.History) {
		return len(existing.History) > len(candidate.History)
	}
	return existing.UpdatedAt.After(candidate.UpdatedAt)
}

func (s *Store) writeThreadLocked(id string, t *protocol.Thread) error {
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.threadsDir, id+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// GetThread loads a single relay thread by ID.
func (s *Store) GetThread(threadID string) (*protocol.Thread, error) {
	id, err := sanitizeID(threadID)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(filepath.Join(s.threadsDir, id+".json"))
	if err != nil {
		return nil, err
	}
	var t protocol.Thread
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// ListThreads returns all locally known threads sorted by most recently updated.
func (s *Store) ListThreads() ([]*protocol.Thread, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.threadsDir)
	if err != nil {
		return nil, err
	}
	var out []*protocol.Thread
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.threadsDir, e.Name()))
		if err != nil {
			continue
		}
		var t protocol.Thread
		if err := json.Unmarshal(data, &t); err != nil {
			continue
		}
		out = append(out, &t)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// ListInbox returns active threads currently held by nodeID.
func (s *Store) ListInbox(nodeID string) ([]*protocol.Thread, error) {
	all, err := s.ListThreads()
	if err != nil {
		return nil, err
	}
	var inbox []*protocol.Thread
	for _, t := range all {
		if t.CurrentHolderID == nodeID && (t.Status == protocol.StatusActive || t.Status == protocol.StatusWaitingHuman) {
			inbox = append(inbox, t)
		}
	}
	return inbox, nil
}

// PutArtifact copies a local file into the artifact store and returns its metadata.
func (s *Store) PutArtifact(threadID, srcPath, artType, sourceNode, sourceAddr string) (protocol.ArtifactRef, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return protocol.ArtifactRef{}, err
	}
	defer f.Close()
	return s.PutArtifactReader(threadID, filepath.Base(srcPath), artType, sourceNode, sourceAddr, f)
}

// PutArtifactReader writes bytes from r into the artifact store and computes SHA256.
func (s *Store) PutArtifactReader(threadID, filename, artType, sourceNode, sourceAddr string, r io.Reader) (protocol.ArtifactRef, error) {
	tid, err := sanitizeID(threadID)
	if err != nil {
		return protocol.ArtifactRef{}, err
	}
	artID := crypto.RandomID("art")
	return s.WriteArtifactWithID(tid, artID, filename, artType, sourceNode, sourceAddr, r)
}

// WriteArtifactWithID writes an artifact with an explicit ID (used when downloading remote artifacts).
func (s *Store) WriteArtifactWithID(threadID, artID, filename, artType, sourceNode, sourceAddr string, r io.Reader) (protocol.ArtifactRef, error) {
	tid, err := sanitizeID(threadID)
	if err != nil {
		return protocol.ArtifactRef{}, err
	}
	aid, err := sanitizeID(artID)
	if err != nil {
		return protocol.ArtifactRef{}, err
	}
	safeName := safeFilename(filename)
	dir := filepath.Join(s.artifactsDir, tid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return protocol.ArtifactRef{}, err
	}
	dest := filepath.Join(dir, aid+"_"+safeName)
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return protocol.ArtifactRef{}, err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), r)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(dest)
		return protocol.ArtifactRef{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dest)
		return protocol.ArtifactRef{}, closeErr
	}
	if artType == "" {
		artType = "file"
	}
	return protocol.ArtifactRef{
		ID:         aid,
		Name:       safeName,
		Type:       artType,
		Size:       n,
		SHA256:     hex.EncodeToString(h.Sum(nil)),
		SourceNode: sourceNode,
		SourceAddr: sourceAddr,
		LocalPath:  dest,
	}, nil
}

// FindArtifactPath locates a stored artifact file by threadID and artID.
func (s *Store) FindArtifactPath(threadID, artID string) (string, error) {
	tid, err := sanitizeID(threadID)
	if err != nil {
		return "", err
	}
	aid, err := sanitizeID(artID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.artifactsDir, tid)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	prefix := aid + "_"
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			return filepath.Join(dir, e.Name()), nil
		}
	}
	return "", os.ErrNotExist
}
