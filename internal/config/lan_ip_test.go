package config

import (
	"net"
	"testing"
)

func TestSelectBestLANIPSkipsProxyTUNAndVirtualInterfaces(t *testing.T) {
	tests := []struct {
		name       string
		candidates []LANIPCandidate
		dialHint   string
		want       string
	}{
		{
			name: "WSL mirrored with Clash TUN default route",
			candidates: []LANIPCandidate{
				{Interface: "eth0", IP: net.ParseIP("198.18.0.1"), PrefixLen: 30},
				{Interface: "eth1", IP: net.ParseIP("192.168.1.4"), PrefixLen: 24},
			},
			dialHint: "198.18.0.1",
			want:     "192.168.1.4",
		},
		{
			name: "macOS utun Clash fake-ip with Wi-Fi LAN",
			candidates: []LANIPCandidate{
				{Interface: "utun4", IP: net.ParseIP("198.18.0.1"), PrefixLen: 16},
				{Interface: "en0", IP: net.ParseIP("192.168.50.18"), PrefixLen: 24},
			},
			dialHint: "198.18.0.1",
			want:     "192.168.50.18",
		},
		{
			name: "Docker bridge + Tailscale + real 10.x LAN",
			candidates: []LANIPCandidate{
				{Interface: "docker0", IP: net.ParseIP("172.17.0.1"), PrefixLen: 16},
				{Interface: "tailscale0", IP: net.ParseIP("100.88.1.2"), PrefixLen: 32},
				{Interface: "eth0", IP: net.ParseIP("10.0.1.25"), PrefixLen: 24},
			},
			dialHint: "10.0.1.25",
			want:     "10.0.1.25",
		},
		{
			name: "Two real 192.168 LANs uses dialHint tie-breaker",
			candidates: []LANIPCandidate{
				{Interface: "eth0", IP: net.ParseIP("192.168.56.1"), PrefixLen: 24},
				{Interface: "eth1", IP: net.ParseIP("192.168.1.4"), PrefixLen: 24},
			},
			dialHint: "192.168.1.4",
			want:     "192.168.1.4",
		},
		{
			name: "Only Tailscale available falls back to Tailscale",
			candidates: []LANIPCandidate{
				{Interface: "tailscale0", IP: net.ParseIP("100.64.10.5"), PrefixLen: 32},
			},
			dialHint: "100.64.10.5",
			want:     "100.64.10.5",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SelectBestLANIP(tc.candidates, tc.dialHint)
			if got != tc.want {
				t.Fatalf("SelectBestLANIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrimaryLANIPOnCurrentHostAvoids19818(t *testing.T) {
	ip := PrimaryLANIP()
	if ip == "198.18.0.1" {
		t.Fatalf("PrimaryLANIP() should not select Clash/TUN 198.18.0.1 when a LAN IP exists")
	}
	t.Logf("PrimaryLANIP() on this host = %s", ip)
}
