package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hop/internal/adapter"
	"hop/internal/config"
	"hop/internal/crypto"
	"hop/internal/discovery"
	"hop/internal/protocol"
	"hop/internal/store"
)

// Daemon is the background peer-to-peer relay node running on each machine.
type Daemon struct {
	homeDir    string
	cfg        *config.Config
	store      *store.Store
	registry   *discovery.Registry
	discoverer *discovery.Discoverer
	adapter    adapter.Adapter
	client     *Client
	invites    *InviteManager

	advertiseIP string
	actualPort  int
	httpServer  *http.Server
	ctx         context.Context
	cancel      context.CancelFunc
	activeRuns  atomic.Int32
	peerMu      sync.RWMutex
}

// New constructs a Daemon ready to Start.
func New(homeDir string, cfg *config.Config) (*Daemon, error) {
	st, err := store.New(homeDir)
	if err != nil {
		return nil, err
	}
	reg := discovery.NewRegistry(cfg.NodeID, cfg.ClusterID)
	d := &Daemon{
		homeDir:     homeDir,
		cfg:         cfg,
		store:       st,
		registry:    reg,
		adapter:     adapter.Resolve(cfg),
		client:      NewClient(cfg),
		invites:     &InviteManager{},
		advertiseIP: config.PrimaryLANIP(),
		actualPort:  cfg.Port,
	}
	d.discoverer = discovery.NewDiscoverer(reg, cfg.DiscoveryPort, d.beacon)
	return d, nil
}

// AdvertiseAddr returns the LAN host:port other peers should use to reach this node.
func (d *Daemon) AdvertiseAddr() string {
	return fmt.Sprintf("%s:%d", d.advertiseIP, d.actualPort)
}

// LocalAddr returns the loopback address for local CLI / MCP calls.
func (d *Daemon) LocalAddr() string {
	return fmt.Sprintf("127.0.0.1:%d", d.actualPort)
}

// AdapterName returns the active inbound agent adapter name.
func (d *Daemon) AdapterName() string {
	return d.adapter.Name()
}

// Registry exposes the peer registry (helpful for tests).
func (d *Daemon) Registry() *discovery.Registry {
	return d.registry
}

// CurrentInvite returns or rotates the temporary LAN join invite.
func (d *Daemon) CurrentInvite() protocol.InviteInfo {
	return d.invites.Current(d.AdvertiseAddr())
}

// Start binds the HTTP listener, starts LAN discovery & static peer polling, and returns immediately.
func (d *Daemon) Start(parentCtx context.Context, listenAddr string, enableDiscovery bool) error {
	d.ctx, d.cancel = context.WithCancel(parentCtx)

	if listenAddr == "" {
		listenAddr = fmt.Sprintf(":%d", d.cfg.Port)
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listenAddr, err)
	}
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		d.actualPort = tcpAddr.Port
		if tcpAddr.IP != nil && tcpAddr.IP.IsLoopback() {
			d.advertiseIP = "127.0.0.1"
		}
	}

	mux := http.NewServeMux()
	// Public / token-gated endpoints (health & one-command LAN onboarding)
	mux.HandleFunc("GET /health", d.handleHealth)
	mux.HandleFunc("GET /join.sh", d.handleJoinScript("sh"))
	mux.HandleFunc("GET /join.ps1", d.handleJoinScript("ps1"))
	mux.HandleFunc("GET /dl/{asset}", d.handleDownloadBinary)
	mux.HandleFunc("POST /api/v1/join", d.handleJoin)

	// Authenticated peer-to-peer & local cluster endpoints
	mux.HandleFunc("GET /api/v1/card", d.authed(d.handleCard))
	mux.HandleFunc("POST /api/v1/handoff", d.authed(d.handleInboundHandoff))
	mux.HandleFunc("POST /api/v1/threads/sync", d.authed(d.handleThreadSync))
	mux.HandleFunc("GET /api/v1/artifacts/{threadID}/{artID}", d.authed(d.handleGetArtifact))

	// Local CLI / MCP endpoints (still signed with cluster secret)
	mux.HandleFunc("GET /api/v1/peers", d.authed(d.handlePeers))
	mux.HandleFunc("GET /api/v1/threads", d.authed(d.handleThreads))
	mux.HandleFunc("GET /api/v1/inbox", d.authed(d.handleInbox))
	mux.HandleFunc("GET /api/v1/threads/{threadID}", d.authed(d.handleGetThread))
	mux.HandleFunc("POST /api/v1/local/handoff", d.authed(d.handleLocalHandoff))
	mux.HandleFunc("POST /api/v1/local/complete", d.authed(d.handleLocalComplete))
	mux.HandleFunc("POST /api/v1/local/pause", d.authed(d.handleLocalPause))
	mux.HandleFunc("POST /api/v1/local/cancel", d.authed(d.handleLocalCancel))
	mux.HandleFunc("POST /api/v1/local/invite", d.authed(d.handleLocalInvite))
	mux.HandleFunc("POST /api/v1/local/shutdown", d.authed(d.handleLocalShutdown))

	d.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := d.httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("[hop] http server error: %v", err)
		}
	}()

	if enableDiscovery {
		d.discoverer.Start(d.ctx)
	}
	go d.staticPeerPollLoop(d.ctx)

	return nil
}

// Wait blocks until the daemon context is cancelled.
func (d *Daemon) Wait() {
	<-d.ctx.Done()
}

// Stop gracefully shuts down HTTP serving and background loops.
func (d *Daemon) Stop() error {
	if d.cancel != nil {
		d.cancel()
	}
	if d.httpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return d.httpServer.Shutdown(ctx)
	}
	return nil
}

func (d *Daemon) primaryAgent() string {
	if len(d.cfg.Agents) > 0 {
		return d.cfg.Agents[0]
	}
	return "agy"
}

func (d *Daemon) selfCard() protocol.Peer {
	return protocol.Peer{
		NodeID:    d.cfg.NodeID,
		Name:      d.cfg.Name,
		ClusterID: d.cfg.ClusterID,
		OS:        config.FriendlyOS(),
		Arch:      runtime.GOARCH,
		Addr:      d.AdvertiseAddr(),
		Tags:      d.cfg.Tags,
		Agents:    d.cfg.Agents,
		Adapter:   d.adapter.Name(),
		Busy:      d.activeRuns.Load() > 0,
		Version:   config.Version,
		LastSeen:  time.Now().UTC(),
	}
}

func (d *Daemon) beacon() protocol.Beacon {
	return protocol.Beacon{
		Protocol:  protocol.ProtocolVersion,
		NodeID:    d.cfg.NodeID,
		Name:      d.cfg.Name,
		ClusterID: d.cfg.ClusterID,
		OS:        config.FriendlyOS(),
		Arch:      runtime.GOARCH,
		Port:      d.actualPort,
		Tags:      d.cfg.Tags,
		Agents:    d.cfg.Agents,
		Adapter:   d.adapter.Name(),
		Busy:      d.activeRuns.Load() > 0,
		Version:   config.Version,
	}
}

func (d *Daemon) staticPeerPollLoop(ctx context.Context) {
	pollOnce := func() {
		d.peerMu.RLock()
		addrs := append([]string(nil), d.cfg.StaticPeers...)
		d.peerMu.RUnlock()
		for _, addr := range addrs {
			addr = strings.TrimSpace(addr)
			if addr == "" {
				continue
			}
			pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			card, err := d.client.GetCard(pCtx, addr)
			cancel()
			if err == nil && card.NodeID != "" && card.NodeID != d.cfg.NodeID {
				card.Addr = addr
				card.Static = true
				card.LastSeen = time.Now().UTC()
				d.registry.Upsert(card)
			}
		}
	}
	pollOnce()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pollOnce()
		}
	}
}

func (d *Daemon) addStaticPeer(addr string) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return
	}
	d.peerMu.Lock()
	for _, existing := range d.cfg.StaticPeers {
		if existing == addr {
			d.peerMu.Unlock()
			return
		}
	}
	d.cfg.StaticPeers = append(d.cfg.StaticPeers, addr)
	cfgCopy := *d.cfg
	d.peerMu.Unlock()
	_ = config.Save(d.homeDir, &cfgCopy)
}

// authed verifies HMAC-SHA256 cluster headers and passes the raw body to handler.
func (d *Daemon) authed(next func(http.ResponseWriter, *http.Request, []byte)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		if err := crypto.VerifyRequest(r, d.cfg.ClusterID, d.cfg.ClusterSecret, body); err != nil {
			http.Error(w, "unauthorized: "+err.Error(), http.StatusUnauthorized)
			return
		}
		next(w, r, body)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (d *Daemon) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"name":    d.cfg.Name,
		"version": config.Version,
	})
}

func (d *Daemon) handleCard(w http.ResponseWriter, _ *http.Request, _ []byte) {
	writeJSON(w, http.StatusOK, d.selfCard())
}

func (d *Daemon) handleJoinScript(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimSpace(r.URL.Query().Get("t"))
		if !d.invites.Validate(tok) {
			http.Error(w, "invalid or expired invite token; run 'hop invite' on host", http.StatusUnauthorized)
			return
		}
		hostAddr := r.Host
		if hostAddr == "" {
			hostAddr = d.AdvertiseAddr()
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if kind == "ps1" {
			_, _ = io.WriteString(w, renderJoinPowerShellScript(hostAddr, tok, d.cfg.ReleaseBaseURL))
			return
		}
		_, _ = io.WriteString(w, renderJoinShellScript(hostAddr, tok, d.cfg.ReleaseBaseURL))
	}
}

func (d *Daemon) handleDownloadBinary(w http.ResponseWriter, r *http.Request) {
	asset := filepath.Base(strings.TrimSpace(r.PathValue("asset")))
	if !strings.HasPrefix(asset, "hop-") || strings.Contains(asset, "..") {
		http.Error(w, "invalid asset", http.StatusBadRequest)
		return
	}
	candidate := filepath.Join(config.DistDir(d.homeDir), asset)
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		http.ServeFile(w, r, candidate)
		return
	}
	// Fallback: if requesting the exact same OS/arch as this host, serve our running executable.
	selfAsset := fmt.Sprintf("hop-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		selfAsset += ".exe"
	}
	if asset == selfAsset {
		if exe, err := os.Executable(); err == nil {
			http.ServeFile(w, r, exe)
			return
		}
	}
	http.Error(w, "binary not staged for "+asset, http.StatusNotFound)
}

func (d *Daemon) handleJoin(w http.ResponseWriter, r *http.Request) {
	var req protocol.JoinRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if !d.invites.Validate(req.Token) {
		http.Error(w, "invalid or expired invite token", http.StatusUnauthorized)
		return
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		peerPort := req.Port
		if peerPort <= 0 {
			peerPort = protocol.DefaultPort
		}
		d.addStaticPeer(net.JoinHostPort(host, fmt.Sprintf("%d", peerPort)))
	}
	log.Printf("[hop] accepted LAN join from %s (%s/%s)", req.NodeName, req.OS, req.Arch)
	writeJSON(w, http.StatusOK, protocol.JoinResponse{
		ClusterID:     d.cfg.ClusterID,
		ClusterSecret: d.cfg.ClusterSecret,
		InviterName:   d.cfg.Name,
		InviterAddr:   d.AdvertiseAddr(),
		Peers:         d.registry.List(),
	})
}

func (d *Daemon) handleInboundHandoff(w http.ResponseWriter, r *http.Request, body []byte) {
	var payload protocol.HandoffPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "invalid handoff payload", http.StatusBadRequest)
		return
	}
	ack, err := d.acceptInboundHandoff(r.Context(), payload.Thread)
	if err != nil {
		writeJSON(w, http.StatusConflict, ack)
		return
	}
	writeJSON(w, http.StatusOK, ack)
}

func (d *Daemon) handleThreadSync(w http.ResponseWriter, r *http.Request, body []byte) {
	var ev protocol.ThreadSyncEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		http.Error(w, "invalid sync payload", http.StatusBadRequest)
		return
	}
	if ev.Thread.ThreadID == "" {
		http.Error(w, "missing thread_id", http.StatusBadRequest)
		return
	}
	if existing, err := d.store.GetThread(ev.Thread.ThreadID); err == nil {
		if existing.HopCount > ev.Thread.HopCount {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "ignored": true})
			return
		}
		if existing.HopCount == ev.Thread.HopCount && existing.UpdatedAt.After(ev.Thread.UpdatedAt) {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "ignored": true})
			return
		}
	}
	d.downloadMissingArtifacts(r.Context(), &ev.Thread)
	if err := d.store.SaveThread(&ev.Thread); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if ev.Thread.Status == protocol.StatusCompleted {
		log.Printf("[hop] thread %s COMPLETED by %s: %s", ev.Thread.ThreadID, ev.Thread.CurrentHolderName, ev.Thread.FinalSummary)
	} else if ev.Thread.Status == protocol.StatusWaitingHuman {
		log.Printf("[hop] thread %s PAUSED awaiting human input: %s", ev.Thread.ThreadID, ev.Thread.HumanQuestion)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (d *Daemon) handleGetArtifact(w http.ResponseWriter, r *http.Request, _ []byte) {
	path, err := d.store.FindArtifactPath(r.PathValue("threadID"), r.PathValue("artID"))
	if err != nil {
		http.Error(w, "artifact not found", http.StatusNotFound)
		return
	}
	http.ServeFile(w, r, path)
}

func (d *Daemon) handlePeers(w http.ResponseWriter, _ *http.Request, _ []byte) {
	writeJSON(w, http.StatusOK, d.registry.List())
}

func (d *Daemon) handleThreads(w http.ResponseWriter, _ *http.Request, _ []byte) {
	list, err := d.store.ListThreads()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]protocol.Thread, 0, len(list))
	for _, t := range list {
		out = append(out, *t)
	}
	writeJSON(w, http.StatusOK, out)
}

func (d *Daemon) handleInbox(w http.ResponseWriter, _ *http.Request, _ []byte) {
	list, err := d.store.ListInbox(d.cfg.NodeID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]protocol.Thread, 0, len(list))
	for _, t := range list {
		out = append(out, *t)
	}
	writeJSON(w, http.StatusOK, out)
}

func (d *Daemon) handleGetThread(w http.ResponseWriter, r *http.Request, _ []byte) {
	th, err := d.store.GetThread(r.PathValue("threadID"))
	if err != nil {
		http.Error(w, "thread not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, th)
}

func (d *Daemon) handleLocalHandoff(w http.ResponseWriter, r *http.Request, body []byte) {
	var req protocol.LocalHandoffRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	th, err := d.HandoffLocal(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, th)
}

func (d *Daemon) handleLocalComplete(w http.ResponseWriter, r *http.Request, body []byte) {
	var req protocol.LocalCompleteRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	th, err := d.CompleteLocal(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, th)
}

func (d *Daemon) handleLocalPause(w http.ResponseWriter, r *http.Request, body []byte) {
	var req protocol.LocalPauseRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	th, err := d.PauseLocal(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, th)
}

func (d *Daemon) handleLocalCancel(w http.ResponseWriter, r *http.Request, body []byte) {
	var req struct {
		ThreadID string `json:"thread_id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	th, err := d.CancelLocal(r.Context(), req.ThreadID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, th)
}

func (d *Daemon) handleLocalInvite(w http.ResponseWriter, _ *http.Request, _ []byte) {
	info := d.invites.Rotate(d.AdvertiseAddr(), defaultInviteTTL)
	writeJSON(w, http.StatusOK, info)
}

func (d *Daemon) handleLocalShutdown(w http.ResponseWriter, _ *http.Request, _ []byte) {
	writeJSON(w, http.StatusOK, map[string]bool{"stopping": true})
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = d.Stop()
	}()
}
