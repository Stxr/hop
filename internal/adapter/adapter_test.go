package adapter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hop/internal/config"
	"hop/internal/protocol"
)

func TestFormatRelayPromptIncludesGoalHistoryAndArtifacts(t *testing.T) {
	th := &protocol.Thread{
		ThreadID:           "th_abc",
		OriginNodeName:     "win-wsl",
		Goal:               "Compile iOS target",
		CurrentInstruction: "Run xcodebuild",
		HopCount:           2,
		MaxHops:            6,
		History: []protocol.HopEntry{
			{Hop: 1, NodeName: "win-wsl", Action: "handoff", Summary: "updated Swift bindings"},
		},
		Artifacts: []protocol.ArtifactRef{
			{ID: "art_1", Name: "changes.patch", Type: "git_patch", Size: 512, LocalPath: "/tmp/changes.patch"},
		},
	}
	prompt := FormatRelayPrompt(th)
	for _, want := range []string{"th_abc", "Compile iOS target", "updated Swift bindings", "/tmp/changes.patch", "hop_handoff"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("expected prompt to contain %q, got:\n%s", want, prompt)
		}
	}
}

func TestEchoAdapter(t *testing.T) {
	cfg := &config.Config{Name: "my-mac", Adapter: "echo"}
	ad := Resolve(cfg)
	if ad.Name() != "echo" {
		t.Fatalf("expected echo adapter, got %s", ad.Name())
	}
	res, err := ad.Run(context.Background(), &protocol.Thread{
		ThreadID:           "th_echo",
		HopCount:           1,
		MaxHops:            6,
		CurrentInstruction: "ping",
	}, t.TempDir())
	if err != nil {
		t.Fatalf("echo adapter error: %v", err)
	}
	if res.HandledAsync || !strings.Contains(res.Output, "my-mac") {
		t.Fatalf("unexpected echo result: %+v", res)
	}
}

func TestConversationAdapterCallsConnectEndpoint(t *testing.T) {
	var gotCSRF, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCSRF = r.Header.Get("x-antigravity-csrf-token")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"conversation":{"id":"conv_123"}}`))
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", addr)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "csrf_secret")

	ad := &ConversationAdapter{Client: srv.Client()}
	res, err := ad.Run(context.Background(), &protocol.Thread{
		ThreadID:           "th_conv",
		Goal:               "check safari",
		CurrentInstruction: "inspect layout",
		HopCount:           1,
		MaxHops:            6,
	}, t.TempDir())
	if err != nil {
		t.Fatalf("ConversationAdapter failed: %v", err)
	}
	if !res.HandledAsync || gotCSRF != "csrf_secret" || gotPath != "/product.v1.ConversationService/CreateConversation" {
		t.Fatalf("unexpected conversation dispatch: res=%+v csrf=%q path=%q", res, gotCSRF, gotPath)
	}
}
