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
	AdvertiseIP    string   `json:"advertise_ip,omitempty"` // optional manual LAN IP override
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

// LANIPCandidate represents one local IPv4 address discovered on a network interface.
type LANIPCandidate struct {
	Interface string
	IP        net.IP
	PrefixLen int
}

// PrimaryLANIP returns the best non-loopback IPv4 LAN address for advertising to peers.
// It avoids virtual proxy/TUN interfaces (such as Clash/Mihomo/sing-box 198.18.0.0/15),
// Docker bridges, and CGNAT tunnels when a real RFC 1918 LAN address is available.
func PrimaryLANIP() string {
	if env := strings.TrimSpace(os.Getenv("HOP_HOST")); env != "" {
		return env
	}

	var dialHint string
	if conn, err := net.Dial("udp4", "1.1.1.1:80"); err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil {
			if ip4 := addr.IP.To4(); ip4 != nil && !ip4.IsLoopback() {
				dialHint = ip4.String()
			}
		}
	}

	var candidates []LANIPCandidate
	ifaces, err := net.Interfaces()
	if err == nil {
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
				ones, _ := ipNet.Mask.Size()
				candidates = append(candidates, LANIPCandidate{
					Interface: iface.Name,
					IP:        ip4,
					PrefixLen: ones,
				})
			}
		}
	}

	if best := SelectBestLANIP(candidates, dialHint); best != "" {
		return best
	}
	if dialHint != "" {
		return dialHint
	}
	return "127.0.0.1"
}

// SelectBestLANIP picks the highest-priority LAN IPv4 address from interface candidates.
func SelectBestLANIP(candidates []LANIPCandidate, dialHint string) string {
	bestIP := ""
	bestScore := -1 << 30
	for _, c := range candidates {
		ip4 := c.IP.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
			continue
		}
		score := scoreLANIP(c.Interface, ip4, c.PrefixLen, dialHint)
		if score > bestScore {
			bestScore = score
			bestIP = ip4.String()
		}
	}
	return bestIP
}

func scoreLANIP(ifaceName string, ip4 net.IP, prefixLen int, dialHint string) int {
	score := 0

	// Classify IP range.
	switch {
	case isBenchmarkTUN(ip4): // 198.18.0.0/15 (Clash / Mihomo / sing-box / Surge TUN fake-ip)
		score -= 200
	case ip4[0] == 192 && ip4[1] == 168: // 192.168.0.0/16 — standard home/office LAN
		score += 100
	case ip4[0] == 10: // 10.0.0.0/8 — office/enterprise LAN
		score += 85
	case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31: // 172.16.0.0/12 — LAN or Docker/WSL NAT
		score += 65
	case ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127: // 100.64.0.0/10 — CGNAT / Tailscale
		score += 20
	default:
		score += 10
	}

	// Normal LAN subnets are typically /16../28; /30-/32 are usually point-to-point TUN/VPN links.
	if prefixLen >= 16 && prefixLen <= 28 {
		score += 20
	} else if prefixLen >= 30 || prefixLen == 0 {
		score -= 40
	}

	// Penalize well-known virtual/bridge/tunnel interface names.
	if isVirtualInterface(ifaceName) {
		score -= 70
	}

	// Prefer the OS default-route interface ONLY when it is a real RFC 1918 LAN IP (not a TUN proxy).
	if dialHint != "" && ip4.String() == dialHint && ip4.IsPrivate() && !isVirtualInterface(ifaceName) && prefixLen < 30 {
		score += 25
	}

	return score
}

func isBenchmarkTUN(ip4 net.IP) bool {
	return ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19)
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	prefixes := []string{
		"tun", "utun", "tap", "wg", "tailscale", "ts", "zt",
		"docker", "br-", "veth", "virbr", "cni", "flannel", "kube",
		"vboxnet", "vmnet", "mihomo", "clash", "sing", "meta",
		"vethernet", "wsl", "podman",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}
