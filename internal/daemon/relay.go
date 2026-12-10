package daemon

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"hop/internal/crypto"
	"hop/internal/protocol"
)

// HandoffLocal initiates or forwards a relay baton from this node to target peer/tag.
func (d *Daemon) HandoffLocal(ctx context.Context, req protocol.LocalHandoffRequest) (protocol.Thread, error) {
	if strings.TrimSpace(req.Target) == "" {
		return protocol.Thread{}, fmt.Errorf("target peer or tag is required")
	}
	if strings.TrimSpace(req.NextStep) == "" {
		return protocol.Thread{}, fmt.Errorf("next_step instruction is required")
	}

	peer, err := d.registry.Resolve(req.Target)
	if err != nil {
		return protocol.Thread{}, err
	}

	now := time.Now().UTC()
	var th *protocol.Thread
	if strings.TrimSpace(req.ThreadID) != "" {
		th, err = d.store.GetThread(req.ThreadID)
		if err != nil {
			return protocol.Thread{}, fmt.Errorf("load thread %s: %w", req.ThreadID, err)
		}
		if th.Status == protocol.StatusCompleted || th.Status == protocol.StatusCancelled {
			return protocol.Thread{}, fmt.Errorf("thread %s is already %s", th.ThreadID, th.Status)
		}
		if th.CurrentHolderID != "" && th.CurrentHolderID != d.cfg.NodeID {
			return protocol.Thread{}, fmt.Errorf("thread %s is currently held by %s, not this node", th.ThreadID, th.CurrentHolderName)
		}
		if req.Goal != "" && th.Goal == "" {
			th.Goal = req.Goal
		}
	} else {
		maxHops := req.MaxHops
		if maxHops <= 0 {
			maxHops = protocol.DefaultMaxHops
		}
		goal := strings.TrimSpace(req.Goal)
		if goal == "" {
			goal = strings.TrimSpace(req.NextStep)
		}
		th = &protocol.Thread{
			ThreadID:          crypto.RandomID("th"),
			OriginNodeID:      d.cfg.NodeID,
			OriginNodeName:    d.cfg.Name,
			OriginAddr:        d.AdvertiseAddr(),
			CurrentHolderID:   d.cfg.NodeID,
			CurrentHolderName: d.cfg.Name,
			Status:            protocol.StatusActive,
			Goal:              goal,
			HopCount:          0,
			MaxHops:           maxHops,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
	}

	// Enforce max_hops guardrail to prevent endless agent ping-pong loops.
	if th.HopCount >= th.MaxHops {
		th.Status = protocol.StatusWaitingHuman
		th.HumanQuestion = fmt.Sprintf("Relay reached max_hops (%d). Please review and decide whether to continue.", th.MaxHops)
		th.UpdatedAt = now
		_ = d.store.SaveThread(th)
		d.notifyOriginAsync(*th)
		return *th, fmt.Errorf("relay paused: max_hops (%d) reached", th.MaxHops)
	}

	// Stage optional git diff and file artifacts locally before handing off.
	var newArts []protocol.ArtifactRef
	if req.AttachGit {
		workDir := strings.TrimSpace(req.WorkDir)
		if workDir == "" {
			workDir = d.cfg.WorkDir
		}
		if patch, err := captureGitPatch(workDir); err == nil && len(patch) > 0 {
			ref, err := d.store.PutArtifactReader(th.ThreadID, "changes.patch", "git_patch", d.cfg.Name, d.AdvertiseAddr(), bytes.NewReader(patch))
			if err != nil {
				return protocol.Thread{}, fmt.Errorf("stage git patch: %w", err)
			}
			newArts = append(newArts, ref)
		}
	}
	for _, fpath := range req.AttachFiles {
		fpath = strings.TrimSpace(fpath)
		if fpath == "" {
			continue
		}
		ref, err := d.store.PutArtifact(th.ThreadID, fpath, "file", d.cfg.Name, d.AdvertiseAddr())
		if err != nil {
			return protocol.Thread{}, fmt.Errorf("attach file %s: %w", fpath, err)
		}
		newArts = append(newArts, ref)
	}

	// Build candidate next-hop baton (do NOT release local holder until peer ACKs).
	next := *th
	next.HopCount = th.HopCount + 1
	next.CurrentHolderID = peer.NodeID
	next.CurrentHolderName = peer.Name
	next.CurrentInstruction = strings.TrimSpace(req.NextStep)
	next.Status = protocol.StatusActive
	next.HumanQuestion = ""
	next.UpdatedAt = now

	summary := strings.TrimSpace(req.MySummary)
	if summary == "" {
		summary = fmt.Sprintf("Handed off task to %s", peer.Name)
	}
	next.Artifacts = append(append([]protocol.ArtifactRef{}, th.Artifacts...), newArts...)
	next.History = append(append([]protocol.HopEntry{}, th.History...), protocol.HopEntry{
		Hop:        next.HopCount,
		NodeID:     d.cfg.NodeID,
		NodeName:   d.cfg.Name,
		Agent:      d.primaryAgent(),
		Action:     "handoff",
		Summary:    summary,
		NextTarget: peer.Name,
		Artifacts:  newArts,
		Timestamp:  now,
	})

	// Phase 1: Send baton to peer and wait for durable ACK.
	wireNext := stripLocalArtifactPaths(next)
	ack, err := d.client.SendHandoff(ctx, peer.Addr, protocol.HandoffPayload{Thread: wireNext})
	if err != nil {
		return protocol.Thread{}, fmt.Errorf("handoff to %s (%s) failed: %w", peer.Name, peer.Addr, err)
	}
	if !ack.Accepted {
		return protocol.Thread{}, fmt.Errorf("peer %s rejected handoff: %s", peer.Name, ack.Message)
	}

	// Phase 2: Commit locally without clobbering a faster peer sync, then notify origin.
	if _, err := d.store.SaveThreadIfNewer(&next); err != nil {
		return next, fmt.Errorf("save local thread after handoff: %w", err)
	}
	d.notifyOriginAsync(next)
	log.Printf("[hop] handed off %s (hop %d/%d) -> %s (%s)", next.ThreadID, next.HopCount, next.MaxHops, peer.Name, peer.Addr)
	return next, nil
}

// CompleteLocal finishes a relay thread on this node and notifies origin_node.
func (d *Daemon) CompleteLocal(_ context.Context, req protocol.LocalCompleteRequest) (protocol.Thread, error) {
	th, err := d.store.GetThread(req.ThreadID)
	if err != nil {
		return protocol.Thread{}, err
	}
	now := time.Now().UTC()
	var newArts []protocol.ArtifactRef
	for _, fpath := range req.AttachFiles {
		fpath = strings.TrimSpace(fpath)
		if fpath == "" {
			continue
		}
		ref, err := d.store.PutArtifact(th.ThreadID, fpath, "file", d.cfg.Name, d.AdvertiseAddr())
		if err != nil {
			return protocol.Thread{}, fmt.Errorf("attach file %s: %w", fpath, err)
		}
		newArts = append(newArts, ref)
	}
	th.Status = protocol.StatusCompleted
	th.FinalSummary = strings.TrimSpace(req.FinalSummary)
	th.UpdatedAt = now
	th.Artifacts = append(th.Artifacts, newArts...)
	th.History = append(th.History, protocol.HopEntry{
		Hop:       th.HopCount,
		NodeID:    d.cfg.NodeID,
		NodeName:  d.cfg.Name,
		Agent:     d.primaryAgent(),
		Action:    "complete",
		Summary:   th.FinalSummary,
		Artifacts: newArts,
		Timestamp: now,
	})
	if err := d.store.SaveThread(th); err != nil {
		return protocol.Thread{}, err
	}
	d.notifyOriginAsync(*th)
	log.Printf("[hop] completed %s on %s", th.ThreadID, d.cfg.Name)
	return *th, nil
}

// PauseLocal suspends a relay thread to ask a human for approval or clarification.
func (d *Daemon) PauseLocal(_ context.Context, req protocol.LocalPauseRequest) (protocol.Thread, error) {
	th, err := d.store.GetThread(req.ThreadID)
	if err != nil {
		return protocol.Thread{}, err
	}
	now := time.Now().UTC()
	th.Status = protocol.StatusWaitingHuman
	th.HumanQuestion = strings.TrimSpace(req.Question)
	if th.HumanQuestion == "" {
		th.HumanQuestion = strings.TrimSpace(req.Reason)
	}
	th.UpdatedAt = now
	th.History = append(th.History, protocol.HopEntry{
		Hop:       th.HopCount,
		NodeID:    d.cfg.NodeID,
		NodeName:  d.cfg.Name,
		Agent:     d.primaryAgent(),
		Action:    "pause",
		Summary:   strings.TrimSpace(req.Reason),
		Timestamp: now,
	})
	if err := d.store.SaveThread(th); err != nil {
		return protocol.Thread{}, err
	}
	d.notifyOriginAsync(*th)
	log.Printf("[hop] paused %s awaiting human input: %s", th.ThreadID, th.HumanQuestion)
	return *th, nil
}

// CancelLocal marks a thread cancelled and notifies origin_node.
func (d *Daemon) CancelLocal(_ context.Context, threadID string) (protocol.Thread, error) {
	th, err := d.store.GetThread(threadID)
	if err != nil {
		return protocol.Thread{}, err
	}
	now := time.Now().UTC()
	th.Status = protocol.StatusCancelled
	th.UpdatedAt = now
	th.History = append(th.History, protocol.HopEntry{
		Hop:       th.HopCount,
		NodeID:    d.cfg.NodeID,
		NodeName:  d.cfg.Name,
		Agent:     d.primaryAgent(),
		Action:    "cancel",
		Summary:   "Cancelled by user",
		Timestamp: now,
	})
	if err := d.store.SaveThread(th); err != nil {
		return protocol.Thread{}, err
	}
	d.notifyOriginAsync(*th)
	return *th, nil
}

// acceptInboundHandoff validates, downloads artifacts, persists, and schedules execution.
func (d *Daemon) acceptInboundHandoff(ctx context.Context, incoming protocol.Thread) (protocol.HandoffAck, error) {
	if incoming.ThreadID == "" {
		return protocol.HandoffAck{Accepted: false, Message: "missing thread_id"}, fmt.Errorf("missing thread_id")
	}
	if incoming.CurrentHolderID != d.cfg.NodeID {
		return protocol.HandoffAck{Accepted: false, ThreadID: incoming.ThreadID, Message: "wrong target node"}, fmt.Errorf("wrong target node")
	}
	if incoming.MaxHops > 0 && incoming.HopCount > incoming.MaxHops {
		return protocol.HandoffAck{Accepted: false, ThreadID: incoming.ThreadID, Message: "max_hops exceeded"}, fmt.Errorf("max_hops exceeded")
	}

	// Best-effort download of remote artifacts so local Agy can read them directly from disk.
	d.downloadMissingArtifacts(ctx, &incoming)

	incoming.UpdatedAt = time.Now().UTC()
	if err := d.store.SaveThread(&incoming); err != nil {
		return protocol.HandoffAck{Accepted: false, ThreadID: incoming.ThreadID, Message: err.Error()}, err
	}

	log.Printf("[hop] received baton %s (hop %d/%d) from %s: %s",
		incoming.ThreadID, incoming.HopCount, incoming.MaxHops, incoming.OriginNodeName, incoming.CurrentInstruction)

	// Run configured local agent adapter asynchronously so sender gets instant ACK.
	go d.executeInbound(incoming)

	return protocol.HandoffAck{
		Accepted: true,
		ThreadID: incoming.ThreadID,
		HolderID: d.cfg.NodeID,
		Message:  "accepted by " + d.cfg.Name,
	}, nil
}

func (d *Daemon) executeInbound(th protocol.Thread) {
	d.activeRuns.Add(1)
	defer d.activeRuns.Add(-1)

	runCtx, cancel := context.WithTimeout(d.ctx, 15*time.Minute)
	defer cancel()

	res, err := d.adapter.Run(runCtx, &th, d.homeDir)
	if err != nil {
		log.Printf("[hop] adapter %s error on %s: %v", d.adapter.Name(), th.ThreadID, err)
		latest, loadErr := d.store.GetThread(th.ThreadID)
		if loadErr != nil {
			return
		}
		if latest.CurrentHolderID == d.cfg.NodeID && latest.Status == protocol.StatusActive {
			now := time.Now().UTC()
			latest.Status = protocol.StatusFailed
			latest.FinalSummary = err.Error()
			latest.UpdatedAt = now
			latest.History = append(latest.History, protocol.HopEntry{
				Hop:       latest.HopCount,
				NodeID:    d.cfg.NodeID,
				NodeName:  d.cfg.Name,
				Agent:     d.adapter.Name(),
				Action:    "fail",
				Summary:   err.Error(),
				Timestamp: now,
			})
			_ = d.store.SaveThread(latest)
			d.notifyOriginAsync(*latest)
		}
		return
	}

	if res.HandledAsync {
		log.Printf("[hop] baton %s ready (%s): %s", th.ThreadID, res.AgentName, res.Output)
		return
	}

	// Synchronous adapter (e.g. `agy -p` or `echo`) finished.
	// If the agent already handed off, completed, or paused via MCP, leave it untouched.
	latest, err := d.store.GetThread(th.ThreadID)
	if err != nil {
		return
	}
	if latest.CurrentHolderID != d.cfg.NodeID || latest.Status != protocol.StatusActive {
		return
	}
	summary := strings.TrimSpace(res.Output)
	if summary == "" {
		summary = fmt.Sprintf("Completed on %s via %s", d.cfg.Name, res.AgentName)
	}
	_, _ = d.CompleteLocal(context.Background(), protocol.LocalCompleteRequest{
		ThreadID:     th.ThreadID,
		FinalSummary: summary,
	})
}

func (d *Daemon) downloadMissingArtifacts(ctx context.Context, th *protocol.Thread) {
	for i := range th.Artifacts {
		art := &th.Artifacts[i]
		if existingPath, err := d.store.FindArtifactPath(th.ThreadID, art.ID); err == nil {
			art.LocalPath = existingPath
			continue
		}
		art.LocalPath = ""
		if art.SourceAddr == "" || art.SourceAddr == d.AdvertiseAddr() {
			continue
		}
		var buf bytes.Buffer
		if err := d.client.DownloadArtifact(ctx, art.SourceAddr, th.ThreadID, art.ID, &buf); err != nil {
			log.Printf("[hop] warning: could not download artifact %s from %s: %v", art.ID, art.SourceAddr, err)
			continue
		}
		saved, err := d.store.WriteArtifactWithID(th.ThreadID, art.ID, art.Name, art.Type, art.SourceNode, art.SourceAddr, &buf)
		if err != nil {
			log.Printf("[hop] warning: could not persist artifact %s: %v", art.ID, err)
			continue
		}
		if art.SHA256 != "" && saved.SHA256 != art.SHA256 {
			log.Printf("[hop] warning: artifact %s sha256 mismatch", art.ID)
		}
		art.LocalPath = saved.LocalPath
	}
}

func stripLocalArtifactPaths(th protocol.Thread) protocol.Thread {
	if len(th.Artifacts) > 0 {
		arts := make([]protocol.ArtifactRef, len(th.Artifacts))
		copy(arts, th.Artifacts)
		for i := range arts {
			arts[i].LocalPath = ""
		}
		th.Artifacts = arts
	}
	if len(th.History) > 0 {
		hist := make([]protocol.HopEntry, len(th.History))
		copy(hist, th.History)
		for i := range hist {
			if len(hist[i].Artifacts) > 0 {
				ha := make([]protocol.ArtifactRef, len(hist[i].Artifacts))
				copy(ha, hist[i].Artifacts)
				for j := range ha {
					ha[j].LocalPath = ""
				}
				hist[i].Artifacts = ha
			}
		}
		th.History = hist
	}
	return th
}

func (d *Daemon) notifyOriginAsync(th protocol.Thread) {
	if th.OriginNodeID == "" || th.OriginNodeID == d.cfg.NodeID || th.OriginAddr == "" {
		return
	}
	wire := stripLocalArtifactPaths(th)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := d.client.SendSync(ctx, wire.OriginAddr, wire); err != nil {
			log.Printf("[hop] sync to origin %s failed: %v", wire.OriginAddr, err)
		}
	}()
}

func captureGitPatch(workDir string) ([]byte, error) {
	if workDir == "" {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			return nil, err
		}
	}
	cmd := exec.Command("git", "diff", "HEAD")
	cmd.Dir = workDir
	out, err := cmd.Output()
	if err == nil && len(bytes.TrimSpace(out)) > 0 {
		return out, nil
	}
	cmd = exec.Command("git", "diff")
	cmd.Dir = workDir
	return cmd.Output()
}
