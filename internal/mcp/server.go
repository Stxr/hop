package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"hop/internal/config"
	"hop/internal/daemon"
	"hop/internal/protocol"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server exposes peer-to-peer LAN relay tools to Antigravity (Agy) over MCP stdio.
type Server struct {
	homeDir   string
	client    *daemon.Client
	localAddr string
}

// NewServer creates an MCP server backed by the local hop daemon.
func NewServer(cfg *config.Config) *Server {
	return &Server{
		client:    daemon.NewClient(cfg),
		localAddr: fmt.Sprintf("127.0.0.1:%d", cfg.Port),
	}
}

// NewServerFromHome reloads ~/.hop/config.json dynamically on each tool call so
// pairing via `hop join` takes effect immediately without restarting Agy.
func NewServerFromHome(homeDir string) *Server {
	return &Server{homeDir: homeDir}
}

// NewServerWithAddr creates an MCP server targeting a custom daemon address (useful for tests).
func NewServerWithAddr(client *daemon.Client, addr string) *Server {
	return &Server{client: client, localAddr: addr}
}

func (s *Server) currentClient() (*daemon.Client, string, error) {
	if s.homeDir != "" {
		cfg, _, err := config.EnsureDefault(s.homeDir)
		if err != nil {
			return nil, "", err
		}
		return daemon.NewClient(cfg), fmt.Sprintf("127.0.0.1:%d", cfg.Port), nil
	}
	return s.client, s.localAddr, nil
}

// Serve runs the newline-delimited JSON-RPC 2.0 loop over r and w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		// JSON-RPC notifications omit "id" and expect no reply.
		if len(req.ID) == 0 || string(req.ID) == "null" && strings.HasPrefix(req.Method, "notifications/") {
			continue
		}
		resp := s.handle(ctx, req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handle(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		protoVer := "2024-11-05"
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(req.Params, &p); err == nil && p.ProtocolVersion != "" {
			protoVer = p.ProtocolVersion
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protoVer,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "hop",
					"version": config.Version,
				},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": toolDefinitions()},
		}
	case "tools/call":
		return s.handleToolCall(ctx, req)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) handleToolCall(ctx context.Context, req rpcRequest) rpcResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid tool call params"},
		}
	}

	text, isErr := s.executeTool(ctx, params.Name, params.Arguments)
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
			"isError": isErr,
		},
	}
}

func (s *Server) executeTool(ctx context.Context, name string, rawArgs json.RawMessage) (string, bool) {
	pretty := func(v any) (string, bool) {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err.Error(), true
		}
		return string(b), false
	}
	daemonErr := func(err error) (string, bool) {
		return fmt.Sprintf("hop daemon error (%v). Make sure `hop up` is running on this machine.", err), true
	}

	client, localAddr, err := s.currentClient()
	if err != nil {
		return daemonErr(err)
	}

	switch name {
	case "hop_peers":
		peers, err := client.LocalPeers(ctx, localAddr)
		if err != nil {
			return daemonErr(err)
		}
		return pretty(peers)

	case "hop_inbox":
		inbox, err := client.LocalInbox(ctx, localAddr)
		if err != nil {
			return daemonErr(err)
		}
		return pretty(inbox)

	case "hop_thread":
		var args struct {
			ThreadID string `json:"thread_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.ThreadID) == "" {
			return "thread_id is required", true
		}
		th, err := client.LocalGetThread(ctx, localAddr, args.ThreadID)
		if err != nil {
			return daemonErr(err)
		}
		return pretty(th)

	case "hop_handoff":
		var args protocol.LocalHandoffRequest
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		th, err := client.LocalHandoff(ctx, localAddr, args)
		if err != nil {
			return daemonErr(err)
		}
		return pretty(th)

	case "hop_complete":
		var args protocol.LocalCompleteRequest
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		th, err := client.LocalComplete(ctx, localAddr, args)
		if err != nil {
			return daemonErr(err)
		}
		return pretty(th)

	case "hop_pause":
		var args protocol.LocalPauseRequest
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		th, err := client.LocalPause(ctx, localAddr, args)
		if err != nil {
			return daemonErr(err)
		}
		return pretty(th)

	default:
		return "unknown tool: " + name, true
	}
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "hop_peers",
			"description": "Discover online peer agents on the local network (LAN), including their OS, capability tags (e.g. macos, xcode, windows, gpu), and busy status.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "hop_handoff",
			"description": "Hand off a peer-to-peer relay baton to another LAN agent by peer name or capability tag (e.g. 'my-mac' or 'tag:xcode'). Non-blocking: once accepted, this machine's leg is complete.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"target", "next_step"},
				"properties": map[string]any{
					"thread_id": map[string]any{
						"type":        "string",
						"description": "Existing thread ID when continuing a relay; omit to start a new relay thread.",
					},
					"target": map[string]any{
						"type":        "string",
						"description": "Target peer name (e.g. 'my-mac'), node_id, or tag selector (e.g. 'tag:macos', 'tag:xcode').",
					},
					"goal": map[string]any{
						"type":        "string",
						"description": "Overall objective preserved across all relay hops.",
					},
					"my_summary": map[string]any{
						"type":        "string",
						"description": "Concise summary of what this machine accomplished before handing off.",
					},
					"next_step": map[string]any{
						"type":        "string",
						"description": "Specific instruction for the next peer agent to execute.",
					},
					"max_hops": map[string]any{
						"type":        "integer",
						"description": "Optional safety cap on total relay hops (default 6).",
					},
					"attach_files": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional local file paths (logs, screenshots, build outputs) to transfer over LAN.",
					},
					"attach_git": map[string]any{
						"type":        "boolean",
						"description": "If true, automatically capture and attach the local git diff patch.",
					},
					"work_dir": map[string]any{
						"type":        "string",
						"description": "Optional repository path used when attach_git is true.",
					},
				},
			},
		},
		{
			"name":        "hop_inbox",
			"description": "List active peer-to-peer relay batons currently assigned to this machine.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "hop_thread",
			"description": "Inspect a relay thread's full hop history, current holder, status, and local downloaded artifact paths.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"thread_id"},
				"properties": map[string]any{
					"thread_id": map[string]any{
						"type":        "string",
						"description": "Thread ID to inspect.",
					},
				},
			},
		},
		{
			"name":        "hop_complete",
			"description": "Mark a relay thread as completed and immediately notify the originating machine with the final summary.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"thread_id", "final_summary"},
				"properties": map[string]any{
					"thread_id": map[string]any{
						"type":        "string",
						"description": "Thread ID to complete.",
					},
					"final_summary": map[string]any{
						"type":        "string",
						"description": "Final answer, build result, or completion summary.",
					},
					"attach_files": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional final output files to attach.",
					},
				},
			},
		},
		{
			"name":        "hop_pause",
			"description": "Pause a relay thread and alert the human when approval, credentials, or clarification is needed.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"thread_id", "question"},
				"properties": map[string]any{
					"thread_id": map[string]any{
						"type":        "string",
						"description": "Thread ID to pause.",
					},
					"reason": map[string]any{
						"type":        "string",
						"description": "Short reason for pausing.",
					},
					"question": map[string]any{
						"type":        "string",
						"description": "Clear question or confirmation prompt for the human user.",
					},
				},
			},
		},
	}
}
