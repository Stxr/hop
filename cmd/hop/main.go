package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"hop/internal/config"
	"hop/internal/daemon"
	"hop/internal/mcp"
	"hop/internal/protocol"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		return
	}

	cmd := strings.ToLower(strings.TrimSpace(os.Args[1]))
	args := os.Args[2:]

	var err error
	switch cmd {
	case "up", "start":
		err = cmdUp(args)
	case "join":
		err = cmdJoin(args)
	case "init":
		err = cmdInit(args)
	case "ls", "peers":
		err = cmdPeers(args)
	case "send", "go", "pass":
		err = cmdSend(args)
	case "log", "threads":
		err = cmdLog(args)
	case "inbox":
		err = cmdInbox(args)
	case "done":
		err = cmdDone(args)
	case "cancel":
		err = cmdCancel(args)
	case "invite":
		err = cmdInvite(args)
	case "stop":
		err = cmdStop(args)
	case "mcp":
		err = cmdMCP(args)
	case "version", "-v", "--version":
		fmt.Printf("hop v%s (%s/%s)\n", config.Version, runtime.GOOS, runtime.GOARCH)
		return
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "hop error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`hop v%s — Peer-to-peer LAN relay CLI for Agy & AI agents

Usage:
  hop up [-d] [--adapter auto|inbox|cmd|echo]   Start node (auto-inits & prints 1-line LAN join curl)
  hop join <host:port> --token <pin-or-token>   Join an existing LAN cluster & register Agy MCP
  hop ls                                        List online LAN agents & capability tags
  hop send <peer-or-tag> <instruction>          Send or pass a relay baton (supports --git, --file, -t)
  hop log [thread_id]                           List relay threads or inspect full hop history
  hop inbox                                     List active relay batons waiting on this machine
  hop done <thread_id> <summary>                Complete a relay baton and notify origin node
  hop invite                                    Generate a fresh 10-min 1-line curl join command
  hop stop                                      Stop the running background hop daemon
  hop init [--name N] [--tags a,b] [--cmd ...]  Configure node & register Agy MCP/Skill
  hop mcp                                       Run stdio MCP server (used automatically by Agy)
`, config.Version)
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	name := fs.String("name", "", "Node display name (defaults to hostname)")
	tags := fs.String("tags", "", "Extra comma-separated capability tags (e.g. xcode,gpu)")
	adapterMode := fs.String("adapter", "", "Inbound adapter: auto | inbox | cmd | conversation | echo")
	agentCmd := fs.String("cmd", "", "Custom agent command template (e.g. 'agy -p {{prompt}}')")
	port := fs.Int("port", 0, "HTTP port (default 42700)")
	host := fs.String("host", "", "Override advertised LAN IP (or 'auto' to auto-detect)")
	workDir := fs.String("workdir", "", "Default working directory for inbound agent runs")
	skipAgy := fs.Bool("no-agy", false, "Skip registering MCP server & skill into ~/.gemini/config")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	home, err := config.HomeDir()
	if err != nil {
		return err
	}
	cfg, created, err := config.EnsureDefault(home)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*name) != "" {
		cfg.Name = strings.TrimSpace(*name)
	}
	if strings.TrimSpace(*tags) != "" {
		cfg.Tags = config.MergeTags(cfg.Tags, *tags)
	}
	if strings.TrimSpace(*adapterMode) != "" {
		cfg.Adapter = strings.TrimSpace(*adapterMode)
	}
	if strings.TrimSpace(*agentCmd) != "" {
		cfg.AgentCmd = strings.Fields(*agentCmd)
		if cfg.Adapter == "auto" {
			cfg.Adapter = "cmd"
		}
	}
	if *port > 0 {
		cfg.Port = *port
	}
	if h := strings.TrimSpace(*host); h != "" {
		if strings.EqualFold(h, "auto") {
			cfg.AdvertiseIP = ""
		} else {
			cfg.AdvertiseIP = h
		}
	}
	if strings.TrimSpace(*workDir) != "" {
		cfg.WorkDir = strings.TrimSpace(*workDir)
	}
	if err := config.Save(home, cfg); err != nil {
		return err
	}

	var agyRes *config.AgyIntegrationResult
	if !*skipAgy {
		agyRes, err = config.RegisterAgy("", "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "[hop] warning: could not auto-register Agy MCP: %v\n", err)
		}
	}

	action := "Updated"
	if created {
		action = "Initialized"
	}
	fmt.Printf("%s hop node %q (%s)\n", action, cfg.Name, cfg.NodeID)
	fmt.Printf("  Cluster:  %s\n", cfg.ClusterID)
	fmt.Printf("  Tags:     %s\n", strings.Join(cfg.Tags, ", "))
	fmt.Printf("  Adapter:  %s\n", cfg.Adapter)
	if agyRes != nil {
		fmt.Printf("  Agy MCP:  %s\n", agyRes.MCPConfigPath)
		fmt.Printf("  Agy Skill:%s\n", agyRes.SkillPath)
	}
	fmt.Println("\nNext step: run `hop up` to join the LAN and get a 1-line curl invite for your other machine.")
	return nil
}

func cmdUp(args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	detach := fs.Bool("d", false, "Run daemon in background")
	name := fs.String("name", "", "Override node name")
	tags := fs.String("tags", "", "Extra comma-separated capability tags")
	adapterMode := fs.String("adapter", "", "Inbound adapter: auto | inbox | cmd | conversation | echo")
	port := fs.Int("port", 0, "Override HTTP listen port")
	host := fs.String("host", "", "Override advertised LAN IP (or 'auto' to auto-detect)")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	home, err := config.HomeDir()
	if err != nil {
		return err
	}
	cfg, created, err := config.EnsureDefault(home)
	if err != nil {
		return err
	}

	dirty := false
	if strings.TrimSpace(*name) != "" {
		cfg.Name = strings.TrimSpace(*name)
		dirty = true
	}
	if strings.TrimSpace(*tags) != "" {
		cfg.Tags = config.MergeTags(cfg.Tags, *tags)
		dirty = true
	}
	if strings.TrimSpace(*adapterMode) != "" {
		cfg.Adapter = strings.TrimSpace(*adapterMode)
		dirty = true
	}
	if *port > 0 {
		cfg.Port = *port
		dirty = true
	}
	if h := strings.TrimSpace(*host); h != "" {
		if strings.EqualFold(h, "auto") {
			cfg.AdvertiseIP = ""
		} else {
			cfg.AdvertiseIP = h
		}
		dirty = true
	}
	if dirty {
		if err := config.Save(home, cfg); err != nil {
			return err
		}
	}

	// Zero-friction onboarding: auto-register Agy MCP + Skill on first run.
	var agyNote string
	if created {
		if res, regErr := config.RegisterAgy("", ""); regErr == nil {
			agyNote = res.MCPConfigPath
		}
	}

	if *detach {
		return startBackground(home, cfg)
	}

	d, err := daemon.New(home, cfg)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := d.Start(ctx, fmt.Sprintf(":%d", cfg.Port), true); err != nil {
		return err
	}
	_ = os.WriteFile(config.PIDPath(home), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	defer os.Remove(config.PIDPath(home))

	inv := d.CurrentInvite()
	fmt.Printf("hop v%s is live!\n", config.Version)
	fmt.Printf("  Node:     %s (%s/%s)\n", cfg.Name, config.FriendlyOS(), runtime.GOARCH)
	fmt.Printf("  Address:  %s\n", d.AdvertiseAddr())
	fmt.Printf("  Adapter:  %s\n", d.AdapterName())
	fmt.Printf("  Tags:     %s\n", strings.Join(cfg.Tags, ", "))
	if agyNote != "" {
		fmt.Printf("  Agy MCP:  registered (%s)\n", agyNote)
	}
	fmt.Println()
	printInviteBanner(inv)
	fmt.Println("Press Ctrl+C to stop (or run `hop up -d` for background mode).")

	d.Wait()
	_ = d.Stop()
	return nil
}

func startBackground(home string, cfg *config.Config) error {
	client := daemon.NewClient(cfg)
	localAddr := fmt.Sprintf("127.0.0.1:%d", cfg.Port)

	// Avoid spawning a duplicate daemon if one is already live on this port.
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	existingInv, checkErr := client.LocalInvite(checkCtx, localAddr)
	checkCancel()
	if checkErr == nil {
		fmt.Printf("hop daemon is already running on %s\n\n", localAddr)
		printInviteBanner(existingInv)
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logPath := filepath.Join(home, "daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "up")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return err
	}
	_ = logFile.Close()

	// Wait briefly until local daemon responds, then display live invite info.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		inv, err := client.LocalInvite(ctx, localAddr)
		cancel()
		if err == nil {
			fmt.Printf("hop daemon started in background (pid %d, log: %s)\n\n", cmd.Process.Pid, logPath)
			printInviteBanner(inv)
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	fmt.Printf("hop daemon started (pid %d, log: %s)\n", cmd.Process.Pid, logPath)
	return nil
}

// parseFlagsInterspersed allows flags to appear before or after positional arguments
// (e.g. `hop join http://host:42700 --token 123456 --start` or `hop send mac "hi" --git`).
func parseFlagsInterspersed(fs *flag.FlagSet, args []string) error {
	type boolFlag interface {
		IsBoolFlag() bool
	}
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if len(arg) > 1 && arg[0] == '-' {
			trimmed := strings.TrimLeft(arg, "-")
			name, _, hasEq := strings.Cut(trimmed, "=")
			f := fs.Lookup(name)
			if f == nil {
				// Let fs.Parse report the standard unknown flag error.
				flagArgs = append(flagArgs, arg)
				continue
			}
			flagArgs = append(flagArgs, arg)
			isBool := false
			if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
				isBool = true
			}
			if !hasEq && !isBool && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			posArgs = append(posArgs, arg)
		}
	}
	reordered := append(flagArgs, posArgs...)
	return fs.Parse(reordered)
}

func printInviteBanner(inv protocol.InviteInfo) {
	fmt.Printf("Add another machine on your LAN with 1 command (valid until %s, PIN: %s):\n",
		inv.ExpiresAt.Local().Format("15:04:05"), inv.PIN)
	fmt.Printf("  Mac/Linux:  %s\n", inv.UnixCmd)
	fmt.Printf("  Windows:    %s\n\n", inv.WinCmd)
}

func cmdJoin(args []string) error {
	fs := flag.NewFlagSet("join", flag.ContinueOnError)
	token := fs.String("token", "", "Invite token or 6-digit PIN from inviter")
	name := fs.String("name", "", "Optional custom name for this node")
	tags := fs.String("tags", "", "Extra comma-separated capability tags")
	start := fs.Bool("start", false, "Automatically start background daemon after joining")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) < 1 {
		return errors.New("usage: hop join <inviter-ip:42700> --token <pin-or-token>")
	}
	inviterAddr := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(rest[0]), "http://"), "https://")
	inviterAddr = strings.TrimSuffix(inviterAddr, "/")
	if !strings.Contains(inviterAddr, ":") {
		inviterAddr = fmt.Sprintf("%s:%d", inviterAddr, protocol.DefaultPort)
	}
	tok := strings.TrimSpace(*token)
	if tok == "" && len(rest) >= 2 {
		tok = strings.TrimSpace(rest[1])
	}
	if tok == "" {
		return errors.New("missing --token (6-digit PIN or invite token)")
	}

	home, err := config.HomeDir()
	if err != nil {
		return err
	}
	cfg, _, err := config.EnsureDefault(home)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*name) != "" {
		cfg.Name = strings.TrimSpace(*name)
	}
	if strings.TrimSpace(*tags) != "" {
		cfg.Tags = config.MergeTags(cfg.Tags, *tags)
	}

	oldCfg := *cfg
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := daemon.JoinCluster(ctx, inviterAddr, protocol.JoinRequest{
		Token:    tok,
		NodeName: cfg.Name,
		OS:       config.FriendlyOS(),
		Arch:     runtime.GOARCH,
		Port:     cfg.Port,
	})
	if err != nil {
		return err
	}

	cfg.ClusterID = resp.ClusterID
	cfg.ClusterSecret = resp.ClusterSecret
	cfg.StaticPeers = appendUnique(cfg.StaticPeers, inviterAddr)
	for _, p := range resp.Peers {
		if p.Addr != "" {
			cfg.StaticPeers = appendUnique(cfg.StaticPeers, p.Addr)
		}
	}
	if err := config.Save(home, cfg); err != nil {
		return err
	}

	agyRes, regErr := config.RegisterAgy("", "")
	fmt.Printf("Joined LAN cluster %s via %s (%s)!\n", cfg.ClusterID, resp.InviterName, inviterAddr)
	fmt.Printf("  This node: %s (%s/%s)\n", cfg.Name, config.FriendlyOS(), runtime.GOARCH)
	fmt.Printf("  Tags:      %s\n", strings.Join(cfg.Tags, ", "))
	if regErr == nil {
		fmt.Printf("  Agy MCP:   registered (%s)\n", agyRes.MCPConfigPath)
	}

	if *start {
		// Stop any previous daemon running with old cluster credentials before starting.
		_ = daemon.NewClient(&oldCfg).LocalShutdown(context.Background(), fmt.Sprintf("127.0.0.1:%d", oldCfg.Port))
		time.Sleep(200 * time.Millisecond)
		return startBackground(home, cfg)
	}
	fmt.Println("\nNext step: run `hop up` (or `hop up -d`) and restart/reload Agy MCP.")
	return nil
}

func appendUnique(list []string, item string) []string {
	for _, x := range list {
		if x == item {
			return list
		}
	}
	return append(list, item)
}

func loadLocalClient() (*config.Config, *daemon.Client, string, error) {
	home, err := config.HomeDir()
	if err != nil {
		return nil, nil, "", err
	}
	cfg, err := config.Load(home)
	if err != nil {
		return nil, nil, "", fmt.Errorf("not initialized yet; run `hop up` first (%w)", err)
	}
	return cfg, daemon.NewClient(cfg), fmt.Sprintf("127.0.0.1:%d", cfg.Port), nil
}

func cmdPeers(_ []string) error {
	cfg, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	peers, err := client.LocalPeers(ctx, addr)
	if err != nil {
		return fmt.Errorf("cannot reach local hop daemon (%v). Run `hop up` first", err)
	}
	if len(peers) == 0 {
		fmt.Printf("No other peers online in cluster %s yet.\n", cfg.ClusterID)
		fmt.Println("Run `hop invite` to get a 1-line curl command for another machine.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tOS/ARCH\tADDRESS\tADAPTER\tSTATE\tTAGS")
	for _, p := range peers {
		state := "idle"
		if p.Busy {
			state = "busy"
		}
		fmt.Fprintf(w, "%s\t%s/%s\t%s\t%s\t%s\t%s\n",
			p.Name, p.OS, p.Arch, p.Addr, p.Adapter, state, strings.Join(p.Tags, ","))
	}
	return w.Flush()
}

type multiString []string

func (m *multiString) String() string { return strings.Join(*m, ",") }
func (m *multiString) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func cmdSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	threadID := fs.String("t", "", "Existing thread ID to pass forward")
	goal := fs.String("goal", "", "Overall objective across hops")
	summary := fs.String("summary", "", "Summary of work done on this machine")
	attachGit := fs.Bool("git", false, "Attach local git diff patch")
	maxHops := fs.Int("max-hops", 0, "Maximum relay hops (default 6)")
	var files multiString
	fs.Var(&files, "file", "Attach local file path (repeatable)")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) < 2 {
		return errors.New("usage: hop send [-t thread_id] [--git] [--file path] <peer-or-tag> <instruction>")
	}
	target := rest[0]
	instruction := strings.Join(rest[1:], " ")

	_, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	wd, _ := os.Getwd()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	th, err := client.LocalHandoff(ctx, addr, protocol.LocalHandoffRequest{
		ThreadID:    *threadID,
		Target:      target,
		Goal:        *goal,
		MySummary:   *summary,
		NextStep:    instruction,
		MaxHops:     *maxHops,
		AttachFiles: files,
		AttachGit:   *attachGit,
		WorkDir:     wd,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Passed baton %s (hop %d/%d) -> %s\n", th.ThreadID, th.HopCount, th.MaxHops, th.CurrentHolderName)
	fmt.Printf("Track progress: hop log %s\n", th.ThreadID)
	return nil
}

func cmdLog(args []string) error {
	_, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if len(args) >= 1 {
		th, err := client.LocalGetThread(ctx, addr, strings.TrimSpace(args[0]))
		if err != nil {
			return err
		}
		printThreadDetail(th)
		return nil
	}

	threads, err := client.LocalThreads(ctx, addr)
	if err != nil {
		return err
	}
	if len(threads) == 0 {
		fmt.Println("No relay threads yet. Start one with `hop send <peer> <instruction>`.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "THREAD\tSTATUS\tHOPS\tHOLDER\tGOAL")
	for _, t := range threads {
		fmt.Fprintf(w, "%s\t%s\t%d/%d\t%s\t%s\n",
			t.ThreadID, t.Status, t.HopCount, t.MaxHops, t.CurrentHolderName, truncate(t.Goal, 56))
	}
	return w.Flush()
}

func cmdInbox(_ []string) error {
	_, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	inbox, err := client.LocalInbox(ctx, addr)
	if err != nil {
		return err
	}
	if len(inbox) == 0 {
		fmt.Println("Inbox is empty — no batons currently waiting on this node.")
		return nil
	}
	for _, t := range inbox {
		fmt.Printf("[%s] (%s | hop %d/%d from %s)\n  Goal: %s\n  Next: %s\n\n",
			t.ThreadID, t.Status, t.HopCount, t.MaxHops, t.OriginNodeName, t.Goal, t.CurrentInstruction)
	}
	return nil
}

func printThreadDetail(t protocol.Thread) {
	fmt.Printf("Thread:  %s\n", t.ThreadID)
	fmt.Printf("Status:  %s (hop %d/%d)\n", t.Status, t.HopCount, t.MaxHops)
	fmt.Printf("Origin:  %s\n", t.OriginNodeName)
	fmt.Printf("Holder:  %s\n", t.CurrentHolderName)
	fmt.Printf("Goal:    %s\n", t.Goal)
	if t.CurrentInstruction != "" {
		fmt.Printf("Current: %s\n", t.CurrentInstruction)
	}
	if t.HumanQuestion != "" {
		fmt.Printf("Needs Human: %s\n", t.HumanQuestion)
	}
	if t.FinalSummary != "" {
		fmt.Printf("Result:  %s\n", t.FinalSummary)
	}
	if len(t.Artifacts) > 0 {
		fmt.Println("\nArtifacts:")
		for _, a := range t.Artifacts {
			loc := a.LocalPath
			if loc == "" {
				loc = "(remote on " + a.SourceNode + ")"
			}
			fmt.Printf("  - %s [%s, %dB] %s\n", a.Name, a.Type, a.Size, loc)
		}
	}
	if len(t.History) > 0 {
		fmt.Println("\nRelay Trail:")
		for _, h := range t.History {
			arrow := ""
			if h.NextTarget != "" {
				arrow = " -> " + h.NextTarget
			}
			fmt.Printf("  [%s] hop %d | %s (%s)%s: %s\n",
				h.Timestamp.Local().Format("15:04:05"), h.Hop, h.NodeName, h.Action, arrow, h.Summary)
		}
	}
}

func cmdDone(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: hop done <thread_id> <final summary>")
	}
	_, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	th, err := client.LocalComplete(ctx, addr, protocol.LocalCompleteRequest{
		ThreadID:     args[0],
		FinalSummary: strings.Join(args[1:], " "),
	})
	if err != nil {
		return err
	}
	fmt.Printf("Completed thread %s and notified %s.\n", th.ThreadID, th.OriginNodeName)
	return nil
}

func cmdCancel(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: hop cancel <thread_id>")
	}
	_, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	th, err := client.LocalCancel(ctx, addr, args[0])
	if err != nil {
		return err
	}
	fmt.Printf("Cancelled thread %s.\n", th.ThreadID)
	return nil
}

func cmdInvite(_ []string) error {
	_, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	inv, err := client.LocalInvite(ctx, addr)
	if err != nil {
		return fmt.Errorf("cannot reach local hop daemon (%v). Run `hop up` first", err)
	}
	printInviteBanner(inv)
	return nil
}

func cmdStop(_ []string) error {
	_, client, addr, err := loadLocalClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.LocalShutdown(ctx, addr); err != nil {
		return err
	}
	fmt.Println("hop daemon stopped.")
	return nil
}

func cmdMCP(_ []string) error {
	log.SetOutput(os.Stderr)
	home, err := config.HomeDir()
	if err != nil {
		return err
	}
	if _, _, err := config.EnsureDefault(home); err != nil {
		return err
	}
	srv := mcp.NewServerFromHome(home)
	return srv.Serve(context.Background(), os.Stdin, os.Stdout)
}

func truncate(s string, max int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max-1]) + "…"
}
