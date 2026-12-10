package crypto

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSignAndVerifyRequest(t *testing.T) {
	body := []byte(`{"hello":"relay"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/handoff", nil)
	ApplyHeaders(req, "cl_test", "node_1", "supersecret", body)

	if err := VerifyRequest(req, "cl_test", "supersecret", body); err != nil {
		t.Fatalf("VerifyRequest failed on valid request: %v", err)
	}
	if err := VerifyRequest(req, "cl_wrong", "supersecret", body); err == nil {
		t.Fatalf("expected cluster mismatch error")
	}
	if err := VerifyRequest(req, "cl_test", "wrongsecret", body); err == nil {
		t.Fatalf("expected invalid signature error")
	}
	if err := VerifyRequest(req, "cl_test", "supersecret", []byte(`{"tampered":true}`)); err == nil {
		t.Fatalf("expected tampered body to fail verification")
	}
}
