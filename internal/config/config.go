package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"hop/internal/crypto"
	"hop/internal/protocol"
)

var (
	Version               = "0.1.0"
	DefaultReleaseBaseURL = "https://github.com/Stxr/hop/releases/latest/download"
)

// Config holds persistent node settings under ~/.hop/config.json.
type Config struct {
	NodeID         string   `json:"node_id"`
	Name           string   `json:"name"`
	ClusterID      string   `json:"cluster_id"`
	ClusterSecret  string   `json:"cluster_secret"`
	Port           int      `json:"port"`
	DiscoveryPort  int      `json:"discovery_port"`
	Tags           []string `json:"tags"`
	Agents         []string `json:"agents"`
	Adapter        string   `json:"adapter"`          // auto | inbox | cmd | conversation | echo
	AgentCmd       []string `json:"agent_cmd"`        // optional command template e.g. ["agy", "-p", "{{prompt}}"]
	WorkDir        string   `json:"work_dir"`         // default workspace for inbound relay execution
	StaticPeers    []string `json:"static_peers"`     // optional fallback host:port addresses
	ReleaseBaseURL string   `json:"release_base_url"` // optional GitHub Releases base URL
}

// HomeDir returns ~/.hop or $HOP_HOME.
func HomeDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("HOP_HOME")); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".hop"), nil
}

// ConfigPath returns the path to config.json.
func ConfigPath(homeDir string) string {
	return filepath.Join(homeDir, "config.json")
}

// DistDir returns ~/.hop/dist where cross-compiled LAN binaries can be served.
func DistDir(homeDir string) string {
	return filepath.Join(homeDir, "dist")
}

// PIDPath returns ~/.hop/daemon.pid.
func PIDPath(homeDir string) string {
	return filepath.Join(homeDir, "daemon.pid")
}

// Load reads config.json from homeDir.
func Load(homeDir string) (*Config, error) {
	data, err := os.ReadFile(ConfigPath(homeDir))
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if cfg.Port == 0 {
		cfg.Port = protocol.DefaultPort
	}
	if cfg.DiscoveryPort == 0 {
		cfg.DiscoveryPort = protocol.DiscoveryPort
	}
	if cfg.Adapter == "" {
		cfg.Adapter = "auto"
	}
	if cfg.ReleaseBaseURL == "" {
		cfg.ReleaseBaseURL = DefaultReleaseBaseURL
	}
	return &cfg, nil
}

// Save atomically persists config.json with restrictive permissions.
func Save(homeDir string, cfg *Config) error {
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := ConfigPath(homeDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// EnsureDefault loads an existing config or auto-generates a new one.
func EnsureDefault(homeDir string) (*Config, bool, error) {
	cfg, err := Load(homeDir)
	if err == nil {
		return cfg, false, nil
	}
	if !os.IsNotExist(err) {
		return nil, false, err
	}
	cfg, err = NewAutoConfig()
	if err != nil {
		return nil, false, err
	}
	if err := Save(homeDir, cfg); err != nil {
		return nil, false, err
	}
	return cfg, true, nil
}

// NewAutoConfig inspects the local host and builds a zero-config node profile.
func NewAutoConfig() (*Config, error) {
	secret, err := crypto.RandomHex(32)
	if err != nil {
		return nil, err
	}
	agents := DetectAgents()
	tags := DetectTags(agents)
	return &Config{
		NodeID:         crypto.RandomID("node"),
		Name:           DefaultNodeName(),
		ClusterID:      crypto.RandomID("cl"),
		ClusterSecret:  secret,
		Port:           protocol.DefaultPort,
		DiscoveryPort:  protocol.DiscoveryPort,
		Tags:           tags,
		Agents:         agents,
		Adapter:        "auto",
		ReleaseBaseURL: DefaultReleaseBaseURL,
	}, nil
}

// FriendlyOS maps Go's GOOS to user-friendly OS labels.
func FriendlyOS() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

// DefaultNodeName returns a clean lowercase hostname suitable for CLI usage.
func DefaultNodeName() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		return FriendlyOS() + "-node"
	}
	host = strings.TrimSuffix(host, ".local")
	host = strings.ToLower(strings.TrimSpace(host))
	var b strings.Builder
	for _, r := range host {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '.' {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return FriendlyOS() + "-node"
	}
	return out
}

// DetectAgents scans PATH and known Antigravity directories for installed AI agents.
func DetectAgents() []string {
	var agents []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			agents = append(agents, name)
		}
	}

	if _, err := exec.LookPath("agy"); err == nil {
		add("agy")
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, p := range []string{
			filepath.Join(home, ".local", "bin", "agy"),
			filepath.Join(home, ".gemini", "antigravity"),
			filepath.Join(home, ".gemini", "config"),
		} {
			if _, err := os.Stat(p); err == nil {
				add("agy")
				break
			}
		}
	}
	for _, tool := range []string{"claude", "codex", "gemini"} {
		if _, err := exec.LookPath(tool); err == nil {
			add(tool)
		}
	}
	if len(agents) == 0 {
		add("agy")
	}
	return agents
}

// DetectTags discovers OS, architecture, and local developer capability tags.
func DetectTags(agents []string) []string {
	var tags []string
	seen := map[string]bool{}
	add := func(t string) {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" && !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}

	add(FriendlyOS())
	add(runtime.GOARCH)
	for _, a := range agents {
		add(a)
	}

	probes := []struct {
		bin string
		tag string
	}{
		{"git", "git"},
		{"xcodebuild", "xcode"},
		{"swift", "swift"},
		{"docker", "docker"},
		{"go", "go"},
		{"python3", "python"},
		{"python", "python"},
		{"node", "node"},
		{"cargo", "rust"},
		{"nvidia-smi", "gpu"},
	}
	for _, p := range probes {
		if _, err := exec.LookPath(p.bin); err == nil {
			add(p.tag)
		}
	}
	return tags
}

// MergeTags deduplicates and combines existing and extra comma-separated tags.
func MergeTags(existing []string, extraCSV string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, t := range existing {
		add(t)
	}
	for _, part := range strings.Split(extraCSV, ",") {
		add(part)
	}
	return out
}

// PrimaryLANIP returns the best non-loopback IPv4 LAN address for advertising to peers.
func PrimaryLANIP() string {
	if conn, err := net.Dial("udp4", "1.1.1.1:80"); err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil && !addr.IP.IsLoopback() {
			if ip4 := addr.IP.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if ip4.IsPrivate() {
				return ip4.String()
			}
			if fallback == "" {
				fallback = ip4.String()
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "127.0.0.1"
}
