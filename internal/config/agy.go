package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AgyIntegrationResult reports what files were configured for Antigravity.
type AgyIntegrationResult struct {
	MCPConfigPath string
	SkillPath     string
}

// RegisterAgy registers `hop mcp` into ~/.gemini/config/mcp_config.json and
// installs the progressive-disclosure skill into ~/.gemini/config/skills/hop/SKILL.md.
func RegisterAgy(userHome, hopBinary string) (*AgyIntegrationResult, error) {
	if userHome == "" {
		var err error
		userHome, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	if hopBinary == "" {
		var err error
		hopBinary, err = os.Executable()
		if err != nil {
			hopBinary = "hop"
		}
	}
	if abs, err := filepath.Abs(hopBinary); err == nil {
		hopBinary = abs
	}

	geminiCfgDir := filepath.Join(userHome, ".gemini", "config")
	if err := os.MkdirAll(geminiCfgDir, 0o755); err != nil {
		return nil, fmt.Errorf("create gemini config dir: %w", err)
	}

	mcpPath := filepath.Join(geminiCfgDir, "mcp_config.json")
	if err := upsertMCPServer(mcpPath, hopBinary); err != nil {
		return nil, fmt.Errorf("update mcp_config.json: %w", err)
	}

	skillDir := filepath.Join(geminiCfgDir, "skills", "hop")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return nil, fmt.Errorf("create hop skill dir: %w", err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte(hopSkillMarkdown), 0o644); err != nil {
		return nil, fmt.Errorf("write hop skill: %w", err)
	}

	return &AgyIntegrationResult{
		MCPConfigPath: mcpPath,
		SkillPath:     skillPath,
	}, nil
}

func upsertMCPServer(mcpPath, hopBinary string) error {
	root := map[string]any{}
	raw, err := os.ReadFile(mcpPath)
	if err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &root); err != nil {
			return fmt.Errorf("existing mcp_config.json is invalid JSON: %w", err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}

	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
	}

	servers["hop"] = map[string]any{
		"command": hopBinary,
		"args":    []string{"mcp"},
	}
	root["mcpServers"] = servers

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	tmp := mcpPath + ".tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, mcpPath)
}

const hopSkillMarkdown = `---
name: hop
description: >-
  Peer-to-peer LAN relay between Antigravity (Agy) and other agents across
  machines on the local network (e.g., Windows <-> Mac). Use when the user wants
  to discover other agents on the LAN, hand off a task baton to another machine,
  check incoming relay tasks in the inbox, or complete a multi-machine relay.
---

# Hop — Peer-to-Peer LAN Agent Relay

You have access to the ` + "`hop`" + ` MCP tools to collaborate as equal peers with other
agents running on machines in the same LAN (such as your user's Mac or Windows PC).

## Workflow

1. **Discover peers first**: Call ` + "`hop_peers`" + ` to see online machines, their OS,
   capability tags (e.g. ` + "`macos`" + `, ` + "`xcode`" + `, ` + "`windows`" + `, ` + "`gpu`" + `), and busy status.
2. **Hand off a relay baton**: Call ` + "`hop_handoff`" + ` when another machine should take
   over the next leg of a task:
   - Set ` + "`target`" + ` to a peer name (e.g. ` + "`my-mac`" + `) or a capability selector (` + "`tag:macos`" + `, ` + "`tag:xcode`" + `).
   - Provide a clear ` + "`goal`" + ` (overall objective), ` + "`my_summary`" + ` (what you completed),
     and ` + "`next_step`" + ` (exact instruction for the next peer).
   - Optionally pass ` + "`attach_files`" + ` (logs, screenshots, build outputs) or ` + "`attach_git: true`" + `
     with ` + "`work_dir`" + ` to bundle local git changes automatically over LAN.
   - Once ` + "`hop_handoff`" + ` succeeds, your leg is done—do not busy-wait unless the user asks.
3. **Pick up incoming batons**: Call ` + "`hop_inbox`" + ` to see active relay threads currently
   assigned to this machine, and ` + "`hop_thread`" + ` to inspect full relay history and
   local artifact paths.
4. **Finish or pause**:
   - Call ` + "`hop_complete`" + ` when the overall ` + "`goal`" + ` is achieved so the origin machine
     is notified immediately.
   - Call ` + "`hop_pause`" + ` if human approval, credentials, or clarification is needed.
`
