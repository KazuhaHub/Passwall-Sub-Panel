package xui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

func TestIsInboundConflict(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"", false},
		{"some other error", false},
		{"email already in use: u1@psp.local", false},
		{"POST /panel/api/clients/update/u1: Something went wrong (UNIQUE constraint failed: client_inbounds.client_id, client_inbounds.inbound_id)", true},
		{"UNIQUE constraint failed: CLIENT_INBOUNDS", true}, // case-insensitive
	}
	for _, tc := range cases {
		var err error
		if tc.msg != "" {
			err = &stringErr{tc.msg}
		}
		if got := isInboundConflict(err); got != tc.want {
			t.Errorf("isInboundConflict(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

type stringErr struct{ s string }

func (e *stringErr) Error() string { return e.s }

func TestIsPermanentPanelMsg(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"", false},
		{"connection reset by peer", false},
		{"Duplicate email: u1@psp.local", true},
		{"email already exists", true},
		{"port already exists", true}, // legacy AddInbound wording (via "already exist")
		// AddInbound port conflict, 3X-UI >= 3.4.2 wording — LIVE-observed on 3.5.0.
		{"Something went wrong (port 443 (tcp) already used by inbound 'USA NY - Host' (#1) on *\n)", true},
		{"PORT 443 (TCP) ALREADY USED BY INBOUND", true}, // case-insensitive
		{"client not found", true},
		{"not found in inbound", true},
		// finalmask rejections are CONFIG-invalid, not transient: 3X-UI refuses
		// the write every time, so retrying just burns the sync task's attempt
		// budget and spams the audit log. Both wordings are verbatim from
		// 3X-UI source (internal/web/service/inbound.go).
		//
		// >= 3.5.0: the REALITY combo reject (commit 7db92d63). This one is a
		// PRE-EXISTING gap — PSP has been retrying it since 3.5.0 shipped.
		{"Finalmask is not supported with REALITY security — it crashes Xray-core on the first connection (see XTLS/Xray-core#6453). Remove the finalmask configuration or switch security to tls/none.", true},
		// >= 3.6.0: the XMC profile reject, added when xray-core 26.7.28
		// replaced XMC.Usernames with XMC.Profiles.
		{"XMC finalmask requires at least one complete Minecraft profile — each needs a username (3-16 of A-Z a-z 0-9 _), a UUID, and both texture fields from Mojang's session server (XTLS/Xray-core#6487). Complete the profiles or remove the XMC mask.", true},
		// >= 3.10.0: SS-2022's chacha20 method is refused on an inbound with
		// users (the multi-user identity header is AES-only). Verbatim from
		// 3X-UI source (internal/web/service/client_crud.go). Without this the
		// message matched no marker and was classified transient.
		{"Something went wrong (shadowsocks inbound method 2022-blake3-chacha20-poly1305 does not support multiple users, use a 2022-blake3-aes method)", true},
		{"Something went wrong (shadowsocks inbound password: 2022-blake3-aes-128-gcm needs a 16-byte key, base64 encoded)", true},
		{"Something went wrong (shadowsocks inbound password: 2022-blake3-aes-256-gcm needs a 32-byte key, base64 encoded)", true},
		// >= 3.10.0 salamander reject — caught by the pre-existing "finalmask"
		// marker above; pinned here so a future edit to that marker cannot drop it.
		{"Something went wrong (salamander finalmask password must be at least 4 bytes; xray-core refuses a shorter one)", true},
		// >= 3.13.0 save-time validators, verbatim from 3X-UI v3.13.0
		// (internal/web/service/inbound_tls.go, inbound_protocol.go,
		// inbound.go). The invalid-PEM one was reproduced against a real
		// 3.13.0 panel with exactly this wrapping.
		{"Something went wrong (TLS certificate 1 certificate has invalid PEM)", true},
		{"Something went wrong (TLS certificate 1 is missing. Configure a certificate file path or certificate content before saving the inbound.)", true},
		{"Something went wrong (TLS certificate 2 is missing its private key. Configure a private key file path or private key content before saving the inbound.)", true},
		{"Something went wrong (TLS certificate 1 private key is invalid or does not match the certificate)", true},
		{"Something went wrong (VLESS testseed[1] and testseed[3] must be positive integers (0 panics Xray-core XtlsPadding))", true},
		{"Something went wrong (VLESS testseed[0] must be a non-negative 32-bit integer)", true},
		{"Something went wrong (TUN guid: invalid GUID)", true},
		{"Something went wrong (TUN autoSystemWfpBlockLeak: must be a boolean)", true},
		{`Something went wrong (clientAllowedIPs: invalid entry "10.0.0.0/33")`, true},
		{"Something went wrong (Shadowsocks REALITY requires the RAW/TCP transport)", true},
		{`Something went wrong (Shadowsocks REALITY requires settings.network="tcp"; native UDP is not protected by REALITY)`, true},
		{"Something went wrong (invalid Shadowsocks streamSettings: unexpected end of JSON input)", true},
		// Transient failures that mention TLS or a certificate keep retrying.
		{"tls handshake timeout", false},
		{"remote error: tls: bad certificate", false},
		{"x509: certificate has expired or is not yet valid", false},
	}
	for _, tc := range cases {
		if got := isPermanentPanelMsg(tc.msg); got != tc.want {
			t.Errorf("isPermanentPanelMsg(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

// conflictServer returns a 3X-UI-shaped server that replies with the transient
// client_inbounds conflict for the first failFor calls, then success.
func conflictServer(failFor int, calls *int32) *httptest.Server {
	const conflict = `{"success":false,"msg":"Something went wrong (UNIQUE constraint failed: client_inbounds.client_id, client_inbounds.inbound_id)"}`
	const ok = `{"success":true,"msg":"ok"}`
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if int(n) <= failFor {
			_, _ = w.Write([]byte(conflict))
		} else {
			_, _ = w.Write([]byte(ok))
		}
	}))
}

// TestMutateWithRetry_RecoversFromCrossProcessConflict pins the v3.9.0-beta.7 fix:
// a transient client_inbounds conflict (a cross-process / multi-instance race the
// per-email lock can't cover) must be retried until it clears, so the migrate task
// succeeds instead of looping forever.
func TestMutateWithRetry_RecoversFromCrossProcessConflict(t *testing.T) {
	var calls int32
	srv := conflictServer(2, &calls) // conflict twice, then succeed
	defer srv.Close()
	c := &Client{baseURL: srv.URL, apiToken: "t", http: srv.Client()}

	if err := c.UpdateClient(context.Background(), ports.ClientSpec{Email: "u1@psp.local", Enable: true}); err != nil {
		t.Fatalf("expected success after retries, got: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("expected 3 attempts (2 conflicts + 1 success), got %d", got)
	}
}

func TestMutateWithRetry_GivesUpAfterMaxAttempts(t *testing.T) {
	var calls int32
	srv := conflictServer(99, &calls) // always conflict
	defer srv.Close()
	c := &Client{baseURL: srv.URL, apiToken: "t", http: srv.Client()}

	err := c.UpdateClient(context.Background(), ports.ClientSpec{Email: "u1@psp.local"})
	if err == nil || !strings.Contains(err.Error(), "client_inbounds") {
		t.Fatalf("expected the client_inbounds error to surface after exhausting retries, got: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 5 {
		t.Fatalf("expected 5 bounded attempts, got %d", got)
	}
}

func TestMutateWithRetry_DoesNotRetryOtherErrors(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"success":false,"msg":"email already in use: u1@psp.local"}`))
	}))
	defer srv.Close()
	c := &Client{baseURL: srv.URL, apiToken: "t", http: srv.Client()}

	if err := c.UpdateClient(context.Background(), ports.ClientSpec{Email: "u1@psp.local"}); err == nil {
		t.Fatal("expected an error")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("a non-conflict error must NOT be retried: got %d calls, want 1", got)
	}
}
