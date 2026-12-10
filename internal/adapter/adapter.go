package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"hop/internal/config"
	"hop/internal/protocol"
)

// Result describes the outcome of invoking a local agent adapter on an inbound baton.
type Result struct {
	HandledAsync bool   // true if baton was queued (inbox / conversation) and will be finished later
	Output       string // captured text output when adapter ran synchronously
	AgentName    string
}

// Adapter wakes up a local AI agent when this node receives a relay baton.
type Adapter interface {
	Name() string
	Run(ctx context.Context, thread *protocol.Thread, hopHome string) (Result, error)
}

// Resolve selects the concrete Adapter for the current machine configuration.
func Resolve(cfg *config.Config) Adapter {
	mode := strings.ToLower(strings.TrimSpace(cfg.Adapter))
	switch mode {
	case "echo":
		return &EchoAdapter{NodeName: cfg.Name}
	case "inbox":
		return &InboxAdapter{}
	case "conversation":
		return &ConversationAdapter{}
	case "cmd":
		if len(cfg.AgentCmd) > 0 {
			return &CmdAdapter{CmdTemplate: cfg.AgentCmd, WorkDir: cfg.WorkDir}
		}
		if agyBin := FindAgyBinary(); agyBin != "" {
			return &CmdAdapter{CmdTemplate: []string{agyBin, "-p", "{{prompt}}"}, WorkDir: cfg.WorkDir}
		}
		return &InboxAdapter{}
	default: // "auto"
		if len(cfg.AgentCmd) > 0 {
			return &CmdAdapter{CmdTemplate: cfg.AgentCmd, WorkDir: cfg.WorkDir}
		}
		if agyBin := FindAgyBinary(); agyBin != "" {
			return &CmdAdapter{CmdTemplate: []string{agyBin, "-p", "{{prompt}}"}, WorkDir: cfg.WorkDir}
		}
		if os.Getenv("ANTIGRAVITY_LS_ADDRESS") != "" && os.Getenv("ANTIGRAVITY_CSRF_TOKEN") != "" {
			return &ConversationAdapter{}
		}
		return &InboxAdapter{}
	}
}

// FindAgyBinary looks for the `agy` CLI on PATH or ~/.local/bin/agy.
func FindAgyBinary() string {
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, candidate := range []string{
			filepath.Join(home, ".local", "bin", "agy"),
			filepath.Join(home, ".local", "bin", "agy.exe"),
		} {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	return ""
}

// FormatRelayPrompt builds a concise, structured relay prompt for any local agent.
func FormatRelayPrompt(t *protocol.Thread) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You received a peer-to-peer LAN relay baton (hop %d/%d).\n", t.HopCount, t.MaxHops)
	fmt.Fprintf(&b, "Thread ID: %s\n", t.ThreadID)
	fmt.Fprintf(&b, "Origin Node: %s\n", t.OriginNodeName)
	fmt.Fprintf(&b, "Overall Goal: %s\n\n", t.Goal)

	if len(t.History) > 0 {
		b.WriteString("Previous Relay History:\n")
		for _, h := range t.History {
			fmt.Fprintf(&b, "- [Hop %d | %s | %s] %s\n", h.Hop, h.NodeName, h.Action, h.Summary)
		}
		b.WriteString("\n")
	}

	if len(t.Artifacts) > 0 {
		b.WriteString("Attached Artifacts (downloaded locally):\n")
		for _, a := range t.Artifacts {
			loc := a.LocalPath
			if loc == "" {
				loc = a.Name
			}
			fmt.Fprintf(&b, "- %s (%s, %d bytes): %s\n", a.Name, a.Type, a.Size, loc)
		}
		b.WriteString("\n")
	}

	fmt.Fprintf(&b, "Your Task for This Leg:\n%s\n\n", t.CurrentInstruction)
	b.WriteString("Instructions:\n")
	b.WriteString("- If another LAN machine should take the next step, call MCP tool `hop_handoff` with thread_id=\"" + t.ThreadID + "\".\n")
	b.WriteString("- If the overall goal is now complete, call MCP tool `hop_complete` with thread_id=\"" + t.ThreadID + "\" (or simply return your final answer).\n")
	b.WriteString("- If you need human approval or clarification, call MCP tool `hop_pause` with thread_id=\"" + t.ThreadID + "\".\n")
	return b.String()
}

// CmdAdapter executes a local CLI agent (such as `agy -p {{prompt}}` or `claude -p {{prompt}}`).
type CmdAdapter struct {
	CmdTemplate []string
	WorkDir     string
}

func (a *CmdAdapter) Name() string {
	if len(a.CmdTemplate) > 0 {
		return "cmd:" + filepath.Base(a.CmdTemplate[0])
	}
	return "cmd"
}

func (a *CmdAdapter) Run(ctx context.Context, t *protocol.Thread, hopHome string) (Result, error) {
	if len(a.CmdTemplate) == 0 {
		return Result{}, fmt.Errorf("empty agent_cmd template")
	}
	prompt := FormatRelayPrompt(t)

	args := make([]string, 0, len(a.CmdTemplate)-1)
	usedPromptArg := false
	for _, raw := range a.CmdTemplate[1:] {
		if strings.Contains(raw, "{{prompt}}") {
			usedPromptArg = true
		}
		r := strings.NewReplacer(
			"{{prompt}}", prompt,
			"{{thread_id}}", t.ThreadID,
			"{{goal}}", t.Goal,
		).Replace(raw)
		args = append(args, r)
	}

	cmd := exec.CommandContext(ctx, a.CmdTemplate[0], args...)
	if a.WorkDir != "" {
		cmd.Dir = a.WorkDir
	}
	cmd.Env = append(os.Environ(),
		"HOP_THREAD_ID="+t.ThreadID,
		"HOP_GOAL="+t.Goal,
		"HOP_ORIGIN_NODE="+t.OriginNodeName,
		"HOP_HOME="+hopHome,
	)
	if !usedPromptArg {
		cmd.Stdin = strings.NewReader(prompt)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return Result{Output: out, AgentName: a.Name()}, fmt.Errorf("%s failed: %w (%s)", a.Name(), err, errMsg)
		}
		return Result{Output: out, AgentName: a.Name()}, fmt.Errorf("%s failed: %w", a.Name(), err)
	}
	return Result{
		HandledAsync: false,
		Output:       out,
		AgentName:    a.Name(),
	}, nil
}

// ConversationAdapter dispatches the baton to a running Antigravity Language Server
// via the documented Connect HTTP+JSON ConversationService API.
type ConversationAdapter struct {
	Client *http.Client
}

func (a *ConversationAdapter) Name() string { return "antigravity-conversation" }

func (a *ConversationAdapter) Run(ctx context.Context, t *protocol.Thread, _ string) (Result, error) {
	addr := strings.TrimSpace(os.Getenv("ANTIGRAVITY_LS_ADDRESS"))
	token := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
	if addr == "" || token == "" {
		return Result{HandledAsync: true, AgentName: a.Name()}, fmt.Errorf("ANTIGRAVITY_LS_ADDRESS or ANTIGRAVITY_CSRF_TOKEN not set")
	}

	payload := map[string]any{
		"title":  "[hop] " + t.Goal,
		"tags":   []string{"hop", t.ThreadID},
		"prompt": []map[string]string{{"text": FormatRelayPrompt(t)}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Result{}, err
	}

	url := fmt.Sprintf("http://%s/product.v1.ConversationService/CreateConversation", addr)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-antigravity-csrf-token", token)

	hc := a.Client
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("CreateConversation HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return Result{
		HandledAsync: true,
		Output:       fmt.Sprintf("dispatched to Antigravity conversation (%s)", strings.TrimSpace(string(respBody))),
		AgentName:    a.Name(),
	}, nil
}

// InboxAdapter queues batons locally so an interactive Agy session can claim them via MCP.
type InboxAdapter struct{}

func (a *InboxAdapter) Name() string { return "inbox" }

func (a *InboxAdapter) Run(_ context.Context, t *protocol.Thread, _ string) (Result, error) {
	return Result{
		HandledAsync: true,
		Output:       fmt.Sprintf("queued thread %s in local inbox", t.ThreadID),
		AgentName:    a.Name(),
	}, nil
}

// EchoAdapter is a zero-LLM adapter useful for instant LAN connectivity smoke tests.
type EchoAdapter struct {
	NodeName string
}

func (a *EchoAdapter) Name() string { return "echo" }

func (a *EchoAdapter) Run(_ context.Context, t *protocol.Thread, _ string) (Result, error) {
	return Result{
		HandledAsync: false,
		Output: fmt.Sprintf("echo from %s: received hop %d/%d for %q (%d artifacts)",
			a.NodeName, t.HopCount, t.MaxHops, t.CurrentInstruction, len(t.Artifacts)),
		AgentName: a.Name(),
	}, nil
}
