package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"hop/internal/config"
	"hop/internal/crypto"
	"hop/internal/protocol"
)

// Client sends signed HTTP requests to local or remote hop daemons.
type Client struct {
	ClusterID     string
	NodeID        string
	ClusterSecret string
	HTTP          *http.Client
}

// NewClient creates a signed client from a node configuration.
func NewClient(cfg *config.Config) *Client {
	return &Client{
		ClusterID:     cfg.ClusterID,
		NodeID:        cfg.NodeID,
		ClusterSecret: cfg.ClusterSecret,
		HTTP:          &http.Client{Timeout: 30 * time.Second},
	}
}

func normalizeBaseURL(addr string) string {
	addr = strings.TrimSpace(addr)
	addr = strings.TrimSuffix(addr, "/")
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return addr
	}
	return "http://" + addr
}

func (c *Client) doJSON(ctx context.Context, method, addr, path string, reqBody, respOut any) error {
	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return err
		}
	}

	url := normalizeBaseURL(addr) + path
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	crypto.ApplyHeaders(req, c.ClusterID, c.NodeID, c.ClusterSecret, bodyBytes)

	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBytes))
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	if respOut != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, respOut); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// GetCard fetches a remote peer's live node card.
func (c *Client) GetCard(ctx context.Context, addr string) (protocol.Peer, error) {
	var p protocol.Peer
	err := c.doJSON(ctx, http.MethodGet, addr, "/api/v1/card", nil, &p)
	return p, err
}

// SendHandoff transmits a relay baton to a remote peer and awaits durable ACK.
func (c *Client) SendHandoff(ctx context.Context, addr string, payload protocol.HandoffPayload) (protocol.HandoffAck, error) {
	var ack protocol.HandoffAck
	err := c.doJSON(ctx, http.MethodPost, addr, "/api/v1/handoff", payload, &ack)
	return ack, err
}

// SendSync pushes an updated thread snapshot back to the origin node.
func (c *Client) SendSync(ctx context.Context, addr string, th protocol.Thread) error {
	return c.doJSON(ctx, http.MethodPost, addr, "/api/v1/threads/sync", protocol.ThreadSyncEvent{Thread: th}, nil)
}

// DownloadArtifact streams an artifact file from a peer into w.
func (c *Client) DownloadArtifact(ctx context.Context, addr, threadID, artID string, w io.Writer) error {
	path := fmt.Sprintf("/api/v1/artifacts/%s/%s", threadID, artID)
	url := normalizeBaseURL(addr) + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	crypto.ApplyHeaders(req, c.ClusterID, c.NodeID, c.ClusterSecret, nil)

	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("download artifact HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// --- Local CLI / MCP convenience helpers ---

func (c *Client) LocalPeers(ctx context.Context, localAddr string) ([]protocol.Peer, error) {
	var peers []protocol.Peer
	err := c.doJSON(ctx, http.MethodGet, localAddr, "/api/v1/peers", nil, &peers)
	return peers, err
}

func (c *Client) LocalThreads(ctx context.Context, localAddr string) ([]protocol.Thread, error) {
	var threads []protocol.Thread
	err := c.doJSON(ctx, http.MethodGet, localAddr, "/api/v1/threads", nil, &threads)
	return threads, err
}

func (c *Client) LocalInbox(ctx context.Context, localAddr string) ([]protocol.Thread, error) {
	var threads []protocol.Thread
	err := c.doJSON(ctx, http.MethodGet, localAddr, "/api/v1/inbox", nil, &threads)
	return threads, err
}

func (c *Client) LocalGetThread(ctx context.Context, localAddr, threadID string) (protocol.Thread, error) {
	var th protocol.Thread
	err := c.doJSON(ctx, http.MethodGet, localAddr, "/api/v1/threads/"+threadID, nil, &th)
	return th, err
}

func (c *Client) LocalHandoff(ctx context.Context, localAddr string, req protocol.LocalHandoffRequest) (protocol.Thread, error) {
	var th protocol.Thread
	err := c.doJSON(ctx, http.MethodPost, localAddr, "/api/v1/local/handoff", req, &th)
	return th, err
}

func (c *Client) LocalComplete(ctx context.Context, localAddr string, req protocol.LocalCompleteRequest) (protocol.Thread, error) {
	var th protocol.Thread
	err := c.doJSON(ctx, http.MethodPost, localAddr, "/api/v1/local/complete", req, &th)
	return th, err
}

func (c *Client) LocalPause(ctx context.Context, localAddr string, req protocol.LocalPauseRequest) (protocol.Thread, error) {
	var th protocol.Thread
	err := c.doJSON(ctx, http.MethodPost, localAddr, "/api/v1/local/pause", req, &th)
	return th, err
}

func (c *Client) LocalCancel(ctx context.Context, localAddr, threadID string) (protocol.Thread, error) {
	var th protocol.Thread
	err := c.doJSON(ctx, http.MethodPost, localAddr, "/api/v1/local/cancel", map[string]string{"thread_id": threadID}, &th)
	return th, err
}

func (c *Client) LocalInvite(ctx context.Context, localAddr string) (protocol.InviteInfo, error) {
	var info protocol.InviteInfo
	err := c.doJSON(ctx, http.MethodPost, localAddr, "/api/v1/local/invite", nil, &info)
	return info, err
}

func (c *Client) LocalShutdown(ctx context.Context, localAddr string) error {
	return c.doJSON(ctx, http.MethodPost, localAddr, "/api/v1/local/shutdown", nil, nil)
}

// JoinCluster exchanges a temporary invite token or PIN with an inviting node.
func JoinCluster(ctx context.Context, inviterAddr string, req protocol.JoinRequest) (protocol.JoinResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return protocol.JoinResponse{}, err
	}
	url := normalizeBaseURL(inviterAddr) + "/api/v1/join"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return protocol.JoinResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	hc := &http.Client{Timeout: 15 * time.Second}
	resp, err := hc.Do(httpReq)
	if err != nil {
		return protocol.JoinResponse{}, err
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return protocol.JoinResponse{}, err
	}
	if resp.StatusCode >= 300 {
		return protocol.JoinResponse{}, fmt.Errorf("join failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var out protocol.JoinResponse
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return protocol.JoinResponse{}, err
	}
	return out, nil
}
