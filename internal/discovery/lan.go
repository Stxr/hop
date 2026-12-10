package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"hop/internal/protocol"
)

const (
	beaconInterval = 2 * time.Second
	peerTTL        = 15 * time.Second
	staticPeerTTL  = 30 * time.Second
)

// Registry maintains the live table of peers in the same cluster.
type Registry struct {
	mu        sync.RWMutex
	selfID    string
	clusterID string
	peers     map[string]protocol.Peer
}

// NewRegistry creates a peer table scoped to a cluster.
func NewRegistry(selfID, clusterID string) *Registry {
	return &Registry{
		selfID:    selfID,
		clusterID: clusterID,
		peers:     make(map[string]protocol.Peer),
	}
}

// Upsert records or refreshes a peer in the registry.
func (r *Registry) Upsert(p protocol.Peer) {
	if p.NodeID == "" || p.NodeID == r.selfID {
		return
	}
	if r.clusterID != "" && p.ClusterID != r.clusterID {
		return
	}
	if p.LastSeen.IsZero() {
		p.LastSeen = time.Now().UTC()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.peers[p.NodeID]; ok && existing.Static {
		p.Static = true
	}
	r.peers[p.NodeID] = p
}

// List returns currently online peers sorted alphabetically by name.
func (r *Registry) List() []protocol.Peer {
	r.mu.RLock()
	defer r.mu.RUnlock()

	now := time.Now().UTC()
	var out []protocol.Peer
	for _, p := range r.peers {
		ttl := peerTTL
		if p.Static {
			ttl = staticPeerTTL
		}
		if now.Sub(p.LastSeen) > ttl {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].NodeID < out[j].NodeID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Prune removes stale non-static peers.
func (r *Registry) Prune() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	for id, p := range r.peers {
		if !p.Static && now.Sub(p.LastSeen) > peerTTL*2 {
			delete(r.peers, id)
		}
	}
}

// Resolve finds the best matching peer by exact NodeID, peer Name, or capability tag.
// Tag selectors can be written as "tag:xcode" or directly as "xcode" if no peer shares that name.
func (r *Registry) Resolve(target string) (protocol.Peer, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return protocol.Peer{}, fmt.Errorf("empty target peer")
	}
	peers := r.List()
	if len(peers) == 0 {
		return protocol.Peer{}, fmt.Errorf("no online peers discovered on LAN")
	}

	// Explicit tag selector: tag:<capability>
	if strings.HasPrefix(strings.ToLower(target), "tag:") {
		tag := strings.ToLower(strings.TrimSpace(target[4:]))
		if p, ok := pickByTag(peers, tag); ok {
			return p, nil
		}
		return protocol.Peer{}, fmt.Errorf("no online peer matches tag %q", tag)
	}

	// Exact NodeID or Name match (case-insensitive).
	lower := strings.ToLower(target)
	for _, p := range peers {
		if p.NodeID == target || strings.ToLower(p.Name) == lower {
			return p, nil
		}
	}

	// Fallback: treat bare target as a capability tag (e.g. "macos" or "xcode").
	if p, ok := pickByTag(peers, lower); ok {
		return p, nil
	}
	return protocol.Peer{}, fmt.Errorf("peer or tag %q not found among %d online peer(s)", target, len(peers))
}

func pickByTag(peers []protocol.Peer, tag string) (protocol.Peer, bool) {
	var fallback *protocol.Peer
	for i := range peers {
		if hasTag(peers[i], tag) {
			if !peers[i].Busy {
				return peers[i], true
			}
			if fallback == nil {
				fallback = &peers[i]
			}
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return protocol.Peer{}, false
}

func hasTag(p protocol.Peer, tag string) bool {
	if strings.EqualFold(p.OS, tag) || strings.EqualFold(p.Arch, tag) {
		return true
	}
	for _, t := range p.Tags {
		if strings.EqualFold(t, tag) {
			return true
		}
	}
	for _, a := range p.Agents {
		if strings.EqualFold(a, tag) {
			return true
		}
	}
	return false
}

// BeaconFunc returns the current local Beacon snapshot to advertise on LAN.
type BeaconFunc func() protocol.Beacon

// Discoverer broadcasts local presence and listens for peer beacons over UDP.
type Discoverer struct {
	registry      *Registry
	discoveryPort int
	beaconFn      BeaconFunc
}

// NewDiscoverer constructs a zero-dependency LAN UDP discoverer.
func NewDiscoverer(registry *Registry, discoveryPort int, beaconFn BeaconFunc) *Discoverer {
	if discoveryPort == 0 {
		discoveryPort = protocol.DiscoveryPort
	}
	return &Discoverer{
		registry:      registry,
		discoveryPort: discoveryPort,
		beaconFn:      beaconFn,
	}
}

// Start runs multicast/broadcast listeners and periodic beacon announcements until ctx is done.
func (d *Discoverer) Start(ctx context.Context) {
	go d.listenMulticast(ctx)
	go d.listenBroadcast(ctx)
	go d.broadcastLoop(ctx)
}

func (d *Discoverer) listenMulticast(ctx context.Context) {
	groupAddr, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("%s:%d", protocol.MulticastGroup, d.discoveryPort))
	if err != nil {
		return
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, groupAddr)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(64 * 1024)
	d.readLoop(ctx, conn)
}

func (d *Discoverer) listenBroadcast(ctx context.Context) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: d.discoveryPort})
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(64 * 1024)
	d.readLoop(ctx, conn)
}

func (d *Discoverer) readLoop(ctx context.Context, conn *net.UDPConn) {
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	buf := make([]byte, 8192)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		d.handlePacket(buf[:n], src)
	}
}

func (d *Discoverer) handlePacket(data []byte, src *net.UDPAddr) {
	if src == nil || src.IP == nil {
		return
	}
	var b protocol.Beacon
	if err := json.Unmarshal(data, &b); err != nil {
		return
	}
	if b.Protocol != protocol.ProtocolVersion || b.NodeID == "" || b.Port <= 0 {
		return
	}
	peer := protocol.Peer{
		NodeID:    b.NodeID,
		Name:      b.Name,
		ClusterID: b.ClusterID,
		OS:        b.OS,
		Arch:      b.Arch,
		Addr:      fmt.Sprintf("%s:%d", src.IP.String(), b.Port),
		Tags:      b.Tags,
		Agents:    b.Agents,
		Adapter:   b.Adapter,
		Busy:      b.Busy,
		Version:   b.Version,
		LastSeen:  time.Now().UTC(),
	}
	d.registry.Upsert(peer)
}

func (d *Discoverer) broadcastLoop(ctx context.Context) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return
	}
	defer conn.Close()

	sendOnce := func() {
		b := d.beaconFn()
		b.Protocol = protocol.ProtocolVersion
		payload, err := json.Marshal(b)
		if err != nil {
			return
		}
		for _, target := range broadcastTargets(d.discoveryPort) {
			_, _ = conn.WriteToUDP(payload, target)
		}
		d.registry.Prune()
	}

	sendOnce()
	ticker := time.NewTicker(beaconInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sendOnce()
		}
	}
}

func broadcastTargets(port int) []*net.UDPAddr {
	seen := map[string]bool{}
	var targets []*net.UDPAddr
	add := func(ip net.IP) {
		if ip == nil {
			return
		}
		key := ip.String()
		if seen[key] {
			return
		}
		seen[key] = true
		targets = append(targets, &net.UDPAddr{IP: ip, Port: port})
	}

	add(net.ParseIP(protocol.MulticastGroup))
	add(net.IPv4bcast)

	ifaces, err := net.Interfaces()
	if err != nil {
		return targets
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagBroadcast == 0 {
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
			if ip4 == nil || len(ipNet.Mask) != 4 {
				continue
			}
			bcast := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				bcast[i] = ip4[i] | ^ipNet.Mask[i]
			}
			add(bcast)
		}
	}
	return targets
}
