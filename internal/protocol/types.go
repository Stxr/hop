package protocol

import "time"

const (
	ProtocolVersion = "hop/1"
	DefaultPort     = 42700
	DiscoveryPort   = 42701
	MulticastGroup  = "239.255.77.77"
	DefaultMaxHops  = 6
)

type ThreadStatus string

const (
	StatusActive       ThreadStatus = "active"
	StatusWaitingHuman ThreadStatus = "waiting_human"
	StatusCompleted    ThreadStatus = "completed"
	StatusFailed       ThreadStatus = "failed"
	StatusCancelled    ThreadStatus = "cancelled"
)

// Peer represents another hop node discovered on the LAN or paired directly.
type Peer struct {
	NodeID    string    `json:"node_id"`
	Name      string    `json:"name"`
	ClusterID string    `json:"cluster_id"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
	Addr      string    `json:"addr"` // host:port
	Tags      []string  `json:"tags"`
	Agents    []string  `json:"agents"`
	Adapter   string    `json:"adapter"`
	Busy      bool      `json:"busy"`
	Version   string    `json:"version"`
	LastSeen  time.Time `json:"last_seen"`
	Static    bool      `json:"static,omitempty"`
}

// Beacon is broadcast over LAN UDP multicast/broadcast for zero-config discovery.
type Beacon struct {
	Protocol  string   `json:"proto"`
	NodeID    string   `json:"node_id"`
	Name      string   `json:"name"`
	ClusterID string   `json:"cluster_id"`
	OS        string   `json:"os"`
	Arch      string   `json:"arch"`
	Port      int      `json:"port"`
	Tags      []string `json:"tags"`
	Agents    []string `json:"agents"`
	Adapter   string   `json:"adapter"`
	Busy      bool     `json:"busy"`
	Version   string   `json:"version"`
}

// ArtifactRef points to a file or git patch attached to a relay baton.
type ArtifactRef struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"` // file | git_patch | log | screenshot
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	SourceNode string `json:"source_node"`
	SourceAddr string `json:"source_addr"`
	LocalPath  string `json:"local_path,omitempty"`
}

// HopEntry records one completed leg of a peer-to-peer relay.
type HopEntry struct {
	Hop        int           `json:"hop"`
	NodeID     string        `json:"node_id"`
	NodeName   string        `json:"node_name"`
	Agent      string        `json:"agent"`
	Action     string        `json:"action"` // handoff | complete | pause | fail | note
	Summary    string        `json:"summary"`
	NextTarget string        `json:"next_target,omitempty"`
	Artifacts  []ArtifactRef `json:"artifacts,omitempty"`
	Timestamp  time.Time     `json:"timestamp"`
}

// Thread is the "relay baton" (Task Envelope) passed from peer to peer.
type Thread struct {
	ThreadID           string        `json:"thread_id"`
	OriginNodeID       string        `json:"origin_node_id"`
	OriginNodeName     string        `json:"origin_node_name"`
	OriginAddr         string        `json:"origin_addr"`
	CurrentHolderID    string        `json:"current_holder_id"`
	CurrentHolderName  string        `json:"current_holder_name"`
	Status             ThreadStatus  `json:"status"`
	Goal               string        `json:"goal"`
	CurrentInstruction string        `json:"current_instruction"`
	HopCount           int           `json:"hop_count"`
	MaxHops            int           `json:"max_hops"`
	HumanQuestion      string        `json:"human_question,omitempty"`
	FinalSummary       string        `json:"final_summary,omitempty"`
	Artifacts          []ArtifactRef `json:"artifacts,omitempty"`
	History            []HopEntry    `json:"history"`
	CreatedAt          time.Time     `json:"created_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
}

// HandoffPayload is sent over HTTP from the current holder to the next peer.
type HandoffPayload struct {
	Thread Thread `json:"thread"`
}

// HandoffAck confirms the receiving peer has durably persisted the baton.
type HandoffAck struct {
	Accepted bool   `json:"accepted"`
	ThreadID string `json:"thread_id"`
	HolderID string `json:"holder_id"`
	Message  string `json:"message,omitempty"`
}

// LocalHandoffRequest is sent from local CLI or MCP server to the local daemon.
type LocalHandoffRequest struct {
	ThreadID    string   `json:"thread_id,omitempty"`
	Target      string   `json:"target"` // peer name, node_id, or "tag:<capability>"
	Goal        string   `json:"goal"`
	MySummary   string   `json:"my_summary"`
	NextStep    string   `json:"next_step"`
	MaxHops     int      `json:"max_hops,omitempty"`
	AttachFiles []string `json:"attach_files,omitempty"`
	AttachGit   bool     `json:"attach_git,omitempty"`
	WorkDir     string   `json:"work_dir,omitempty"`
}

// LocalCompleteRequest marks a thread completed and notifies origin_node.
type LocalCompleteRequest struct {
	ThreadID     string   `json:"thread_id"`
	FinalSummary string   `json:"final_summary"`
	AttachFiles  []string `json:"attach_files,omitempty"`
}

// LocalPauseRequest pauses a thread to ask a human for input.
type LocalPauseRequest struct {
	ThreadID string `json:"thread_id"`
	Reason   string `json:"reason"`
	Question string `json:"question"`
}

// ThreadSyncEvent is pushed to origin_node whenever baton state changes.
type ThreadSyncEvent struct {
	Thread Thread `json:"thread"`
}

// JoinRequest exchanges a short-lived invite token for cluster credentials.
type JoinRequest struct {
	Token    string `json:"token"`
	NodeName string `json:"node_name"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Port     int    `json:"port,omitempty"`
}

// JoinResponse returns the cluster pairing credentials and known peers.
type JoinResponse struct {
	ClusterID     string `json:"cluster_id"`
	ClusterSecret string `json:"cluster_secret"`
	InviterName   string `json:"inviter_name"`
	InviterAddr   string `json:"inviter_addr"`
	Peers         []Peer `json:"peers,omitempty"`
}

// InviteInfo describes an active temporary join window on the local daemon.
type InviteInfo struct {
	Token     string    `json:"token"`
	PIN       string    `json:"pin"`
	Addr      string    `json:"addr"`
	ExpiresAt time.Time `json:"expires_at"`
	UnixCmd   string    `json:"unix_cmd"`
	WinCmd    string    `json:"win_cmd"`
}
