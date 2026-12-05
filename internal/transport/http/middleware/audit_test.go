package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/jwtutil"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/audit"
)

// captureBodyFor builds a test gin.Context around a request with the given
// content type + raw body and returns what parseAuditBody records.
func captureBodyFor(t *testing.T, contentType, body string) any {
	t.Helper()
	return parseAuditBody([]byte(body), contentType)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

// Regression (M2): a non-JSON request body must never be stored verbatim in the
// operator-readable audit log. A form-encoded login carries upn+password to the
// unauthenticated /api/auth/local/login; the password must be redacted.
func TestParseAuditBody_FormEncodedRedactsPassword(t *testing.T) {
	got := captureBodyFor(t, "application/x-www-form-urlencoded", "upn=alice@example.com&password=hunter2")
	s := mustJSON(t, got)
	if strings.Contains(s, "hunter2") {
		t.Fatalf("plaintext password leaked into audit body: %s", s)
	}
	if !strings.Contains(s, "[REDACTED]") {
		t.Fatalf("password key must be redacted, got %s", s)
	}
	if !strings.Contains(s, "alice@example.com") {
		t.Fatalf("non-sensitive upn should be visible for the audit trail, got %s", s)
	}
}

// A non-JSON, non-form body (e.g. malformed JSON with a trailing comma) must
// fall back to a shape-only placeholder, never the raw bytes.
func TestParseAuditBody_MalformedJSONNotStoredRaw(t *testing.T) {
	got := captureBodyFor(t, "application/json", `{"password":"hunter2",}`)
	s := mustJSON(t, got)
	if strings.Contains(s, "hunter2") {
		t.Fatalf("malformed-JSON body stored raw, leaking secret: %s", s)
	}
	if !strings.Contains(s, "unparsed_body") {
		t.Fatalf("want shape-only placeholder, got %s", s)
	}
}

// Valid JSON keeps the existing key-redaction behavior.
func TestParseAuditBody_ValidJSONRedacts(t *testing.T) {
	got := captureBodyFor(t, "application/json", `{"upn":"bob","password":"hunter2"}`)
	s := mustJSON(t, got)
	if strings.Contains(s, "hunter2") {
		t.Fatalf("JSON password not redacted: %s", s)
	}
	if !strings.Contains(s, "bob") {
		t.Fatalf("non-sensitive field dropped: %s", s)
	}
}

func TestParseAuditBody_NativeCredentialBackfillRedactedRecursively(t *testing.T) {
	got := captureBodyFor(t, "application/json", `{"credential":"private-node-secret","nested":[{"node_credential":"second-private-secret"}],"version":"v0.1.0"}`)
	s := mustJSON(t, got)
	if strings.Contains(s, "private-node-secret") || strings.Contains(s, "second-private-secret") || !strings.Contains(s, "[REDACTED]") || !strings.Contains(s, "v0.1.0") {
		t.Fatalf("native credential audit redaction failed: %s", s)
	}
}

func TestShouldAuditPath_AdminWrites(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
	}{
		{"POST", "/api/admin/users", true},
		{"PUT", "/api/admin/settings/ui", true},
		{"PATCH", "/api/admin/nodes/1", true},
		{"DELETE", "/api/admin/users/5", true},
		// Reads must NOT trigger audit — the table would explode and
		// page-load traffic isn't security-interesting.
		{"GET", "/api/admin/users", false},
		{"HEAD", "/api/admin/users", false},
	}
	for _, c := range cases {
		if got := shouldAuditPath(c.path, c.method); got != c.want {
			t.Errorf("%s %s = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

func TestShouldAuditPath_LoginNotInGenericAudit(t *testing.T) {
	// Login moved to the first-class auth_events log (all methods, success +
	// failure), so the generic write-audit must NOT also record it — otherwise
	// every login is double-logged.
	if shouldAuditPath("/api/auth/local/login", "POST") {
		t.Fatal("login POST must NOT be in the generic audit — it's recorded in auth_events")
	}
	if shouldAuditPath("/api/auth/methods", "GET") {
		t.Fatal("auth methods discovery is read-only public; should not audit")
	}
}

func TestShouldAuditPath_TokenRefresh(t *testing.T) {
	if !shouldAuditPath("/api/auth/refresh", "POST") {
		t.Fatal("token refresh POST must audit — it mints fresh access+refresh credentials (the re-issuance event a post-incident review needs alongside login)")
	}
}

func TestShouldAuditPath_UserSelfServiceWrites(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
	}{
		{"POST", "/api/user/me/change-password", true},
		{"POST", "/api/user/me/emergency-access", true},
		{"POST", "/api/user/me/reset-credentials", true},
		{"PUT", "/api/user/me/rules", true},
		// Profile / traffic / history reads — too noisy to audit.
		{"GET", "/api/user/me", false},
		{"GET", "/api/user/me/traffic", false},
		{"GET", "/api/user/me/rules", false},
	}
	for _, c := range cases {
		if got := shouldAuditPath(c.path, c.method); got != c.want {
			t.Errorf("%s %s = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

func TestShouldAuditPath_NonAuditedTraffic(t *testing.T) {
	cases := []string{
		"/sub/abc123",
		"/health",
		"/assets/index.js",
		"/admin", // SPA routes — embedded UI, not API
		"/",
	}
	for _, path := range cases {
		// Even with POST these should not be audited.
		if shouldAuditPath(path, "POST") {
			t.Errorf("non-API path %s must not audit", path)
		}
	}
}

// resolveAuditActor logic without standing up a real gin context where
// possible. The "claims absent + login body" branch is the most-likely
// regression site since the previous middleware defaulted actor to
// "admin" which is wrong for an anonymous login attempt.
func TestResolveAuditActor_LoginBodyFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	// No claims set — anonymous request hitting /api/auth/local/login.
	body := map[string]any{"upn": "alice@example.com", "password": "[REDACTED]"}
	got := resolveAuditActor(c, "/api/auth/local/login", body)
	if got != "alice@example.com" {
		t.Fatalf("actor = %q, want alice@example.com (extracted from body)", got)
	}
}

func TestResolveAuditActor_FallsBackToAnonymousWhenNoClaimsNoBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	got := resolveAuditActor(c, "/api/admin/users", nil)
	if got != "anonymous" {
		t.Fatalf("actor = %q, want anonymous (previous default of \"admin\" was misleading)", got)
	}
}

func TestResolveAuditActor_LoginBodyWithoutUPNStaysAnonymous(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	// Malformed login body — still shouldn't crash, just falls back.
	got := resolveAuditActor(c, "/api/auth/local/login", map[string]any{"password": "x"})
	if got != "anonymous" {
		t.Fatalf("actor = %q, want anonymous for malformed login body", got)
	}
}

func TestActionName(t *testing.T) {
	// Sanity: the action verb mapping covers all methods the gate accepts.
	cases := []struct {
		method   string
		expected string
	}{
		{http.MethodPost, "create_or_run /x"},
		{http.MethodPut, "update /x"},
		{http.MethodPatch, "update /x"},
		{http.MethodDelete, "delete /x"},
	}
	for _, c := range cases {
		if got := actionName(c.method, "/x"); got != c.expected {
			t.Errorf("actionName(%s) = %q, want %q", c.method, got, c.expected)
		}
	}
}

func TestIsSensitiveKey(t *testing.T) {
	for _, k := range []string{"password", "api_token", "sub_token", "credential", "node_credential", "uuid", "client_secret", "private_key", "PASSWORD", "RefreshToken"} {
		if !isSensitiveKey(k) {
			t.Errorf("key %q should be sensitive (case-insensitive match)", k)
		}
	}
	for _, k := range []string{"upn", "email", "display_name", "remark"} {
		if isSensitiveKey(k) {
			t.Errorf("key %q must NOT be redacted — admins need to see who/what", k)
		}
	}
}

type recordingAuditRepo struct {
	ports.AuditRepo
	entries []*domain.AuditEntry
}

func (r *recordingAuditRepo) Insert(_ context.Context, e *domain.AuditEntry) error {
	r.entries = append(r.entries, e)
	return nil
}

// ADR 0042 §5: a preview is exempt because its route is marked, not because
// its path looks like one. The same path without the marker is audited, and
// the body is still read before the handler runs either way.
func TestAuditReadOnlyMarkerSkipsTheEntry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &recordingAuditRepo{}
	r := gin.New()
	r.Use(AuditWrites(audit.New(repo), nil))
	var seenBody string
	read := func(c *gin.Context) {
		body, _ := io.ReadAll(c.Request.Body)
		seenBody = string(body)
		c.Status(http.StatusOK)
	}
	r.POST("/api/admin/nodes/:id/line-visibility", AuditReadOnly(), read)
	r.POST("/api/admin/nodes/:id/metadata", read)
	post := func(path string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"region":"HK"}`)))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	post("/api/admin/nodes/1/line-visibility")
	if len(repo.entries) != 0 || seenBody != `{"region":"HK"}` {
		t.Fatalf("marked preview: entries=%d body=%q", len(repo.entries), seenBody)
	}
	post("/api/admin/nodes/1/metadata")
	if len(repo.entries) != 1 {
		t.Fatalf("an unmarked write was not audited: %d", len(repo.entries))
	}
	// No path is exempt by its shape any more.
	for _, path := range []string{"/api/admin/dest/lists/preview", "/api/admin/dest/policies/preview", "/api/admin/nodes/1/line-visibility"} {
		if !shouldAuditPath(path, http.MethodPost) {
			t.Errorf("%s is exempt by path; only the route marker may exempt it", path)
		}
	}
}

// auditRig runs one request through AuditWrites (synchronous insert) and
// returns the recorded entries.
func auditRig(t *testing.T, limit int64, register func(r *gin.Engine), method, path, body string) (*httptest.ResponseRecorder, []*domain.AuditEntry) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &recordingAuditRepo{}
	r := gin.New()
	if limit > 0 {
		r.Use(BodyLimitByPathPrefix(limit, nil, nil))
	}
	r.Use(AuditWrites(audit.New(repo), nil))
	register(r)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w, repo.entries
}

func auditRequestField(t *testing.T, e *domain.AuditEntry) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(e.BeforeJSON), &m); err != nil {
		t.Fatalf("BeforeJSON not JSON: %v (%q)", err, e.BeforeJSON)
	}
	return m
}

// An unauthenticated request answered 401 is still recorded (method, path,
// status, IP) but its payload is neither stored nor parsed: anyone can send it.
func TestAuditUnauthenticated401RecordsNoBody(t *testing.T) {
	parses := 0
	auditBodyParseHook = func() { parses++ }
	defer func() { auditBodyParseHook = nil }()
	w, entries := auditRig(t, 0, func(r *gin.Engine) {
		r.POST("/api/admin/users", func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) })
	}, http.MethodPost, "/api/admin/users", `{"password":"hunter2","note":"attacker payload"}`)
	if w.Code != http.StatusUnauthorized || len(entries) != 1 {
		t.Fatalf("code=%d entries=%d", w.Code, len(entries))
	}
	req := auditRequestField(t, entries[0])
	if _, has := req["body"]; has {
		t.Fatalf("401 row must carry no body: %s", entries[0].BeforeJSON)
	}
	if req["method"] != "POST" || req["path"] != "/api/admin/users" || entries[0].IP == "" {
		t.Fatalf("attempt must stay visible: %s ip=%q", entries[0].BeforeJSON, entries[0].IP)
	}
	if !strings.Contains(entries[0].AfterJSON, "401") {
		t.Fatalf("status missing: %s", entries[0].AfterJSON)
	}
	if parses != 0 {
		t.Fatalf("401 body was parsed %d times", parses)
	}
}

// /api/auth/refresh is audited with its (redacted) body even on 401: that is
// the deliberate exception to the no-body rule above.
func TestAuditRefresh401KeepsRedactedBody(t *testing.T) {
	_, entries := auditRig(t, 0, func(r *gin.Engine) {
		r.POST("/api/auth/refresh", func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) })
	}, http.MethodPost, "/api/auth/refresh", `{"refresh_token":"abc","device":"phone"}`)
	if len(entries) != 1 {
		t.Fatalf("entries=%d", len(entries))
	}
	s := entries[0].BeforeJSON
	if strings.Contains(s, "abc") || !strings.Contains(s, "[REDACTED]") || !strings.Contains(s, "phone") {
		t.Fatalf("refresh 401 body: %s", s)
	}
}

// A read-only preview never pays for parsing/redacting its (up to 8 MiB) body,
// and the handler still gets the bytes.
func TestAuditReadOnlyRouteNeverParsesBody(t *testing.T) {
	parses := 0
	auditBodyParseHook = func() { parses++ }
	defer func() { auditBodyParseHook = nil }()
	var seen string
	const body = `{not json at all`
	w, entries := auditRig(t, 0, func(r *gin.Engine) {
		r.POST("/api/admin/rules/x/preview", AuditReadOnly(), func(c *gin.Context) {
			b, _ := io.ReadAll(c.Request.Body)
			seen = string(b)
			c.Status(http.StatusOK)
		})
	}, http.MethodPost, "/api/admin/rules/x/preview", body)
	if w.Code != http.StatusOK || len(entries) != 0 || seen != body {
		t.Fatalf("code=%d entries=%d seen=%q", w.Code, len(entries), seen)
	}
	if parses != 0 {
		t.Fatalf("read-only body parsed %d times", parses)
	}
}

// An ordinary authenticated write keeps its redacted body, and the handler
// receives the original bytes untouched.
func TestAuditAuthenticatedWriteKeepsRedactedBodyAndHandlerSeesOriginal(t *testing.T) {
	const body = `{"upn":"bob","password":"hunter2"}`
	var seen string
	w, entries := auditRig(t, 0, func(r *gin.Engine) {
		r.POST("/api/admin/users", func(c *gin.Context) {
			b, _ := io.ReadAll(c.Request.Body)
			seen = string(b)
			c.Status(http.StatusOK)
		})
	}, http.MethodPost, "/api/admin/users", body)
	if w.Code != http.StatusOK || len(entries) != 1 {
		t.Fatalf("code=%d entries=%d", w.Code, len(entries))
	}
	if seen != body {
		t.Fatalf("handler saw %q, want original", seen)
	}
	s := entries[0].BeforeJSON
	if strings.Contains(s, "hunter2") || !strings.Contains(s, "[REDACTED]") || !strings.Contains(s, "bob") {
		t.Fatalf("redaction regressed: %s", s)
	}
}

// A redacted body over auditBodyMaxBytes is replaced by a small placeholder so
// big rule-set saves cannot put megabytes into audit_log; the handler still
// receives the full original body.
func TestAuditLargeBodyReplacedByPlaceholder(t *testing.T) {
	items := make([]string, 200)
	for i := range items {
		items[i] = strings.Repeat("r", 1000)
	}
	raw, _ := json.Marshal(map[string]any{"rules": items, "password": "hunter2"})
	var seenLen int
	_, entries := auditRig(t, 0, func(r *gin.Engine) {
		r.PUT("/api/admin/rules/x", func(c *gin.Context) {
			b, _ := io.ReadAll(c.Request.Body)
			seenLen = len(b)
			c.Status(http.StatusOK)
		})
	}, http.MethodPut, "/api/admin/rules/x", string(raw))
	if seenLen != len(raw) {
		t.Fatalf("handler saw %d bytes, want %d", seenLen, len(raw))
	}
	if len(entries) != 1 {
		t.Fatalf("entries=%d", len(entries))
	}
	if len(entries[0].BeforeJSON) > 2048 {
		t.Fatalf("audit row still large: %d bytes", len(entries[0].BeforeJSON))
	}
	body, _ := auditRequestField(t, entries[0])["body"].(map[string]any)
	if body["truncated"] != true || body["sha256"] == nil || body["bytes"] == nil {
		t.Fatalf("placeholder missing: %v", body)
	}
	if strings.Contains(entries[0].BeforeJSON, "hunter2") {
		t.Fatalf("secret leaked: %s", entries[0].BeforeJSON)
	}
}

// Over the body cap the request is still refused with 413 and the refused
// attempt is still audited.
func TestAuditOversizeBodyStill413AndAudited(t *testing.T) {
	called := false
	w, entries := auditRig(t, 16, func(r *gin.Engine) {
		r.POST("/api/admin/users", func(c *gin.Context) { called = true; c.Status(http.StatusOK) })
	}, http.MethodPost, "/api/admin/users", `{"a":"`+strings.Repeat("x", 100)+`"}`)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code=%d", w.Code)
	}
	if len(entries) != 1 {
		t.Fatalf("entries=%d", len(entries))
	}
	if !strings.Contains(entries[0].AfterJSON, "413") {
		t.Fatalf("after: %s", entries[0].AfterJSON)
	}
	if called {
		t.Fatal("handler ran on the 413 path")
	}
}

// Any request answered 401 is recorded without its body, authenticated or not
// (a wrong 2FA `code` is not in the sensitive-key list); the actor stays.
func TestAudit401WithClaimsKeepsActorDropsBody(t *testing.T) {
	_, entries := auditRig(t, 0, func(r *gin.Engine) {
		r.POST("/api/user/me/2fa/verify", func(c *gin.Context) {
			c.Set(CtxClaims, &jwtutil.Claims{UPN: "alice"})
			c.AbortWithStatus(http.StatusUnauthorized)
		})
	}, http.MethodPost, "/api/user/me/2fa/verify", `{"code":"123456"}`)
	if len(entries) != 1 {
		t.Fatalf("entries=%d", len(entries))
	}
	if entries[0].Actor != "alice" {
		t.Fatalf("actor = %q", entries[0].Actor)
	}
	if strings.Contains(entries[0].BeforeJSON, "123456") || strings.Contains(entries[0].BeforeJSON, `"body"`) {
		t.Fatalf("body stored on 401: %s", entries[0].BeforeJSON)
	}
}

// The whole stored document (body plus method/path/route/params/query) must fit
// MySQL TEXT (65,535 bytes), so a body just under the cap, with a long path and
// query, still yields a row that inserts.
func TestAuditBodyJustUnderCapFitsMySQLText(t *testing.T) {
	// {"d":"<x>"} with the string sized so the redacted JSON is cap-100 bytes;
	// strings are cut at 8192 by redact, so spread over many keys.
	m := map[string]any{}
	for i := 0; ; i++ {
		m[fmt.Sprintf("k%03d", i)] = strings.Repeat("x", 4000)
		b, _ := json.Marshal(m)
		if len(b) >= auditBodyMaxBytes-5000 {
			break
		}
	}
	raw, _ := json.Marshal(m)
	seg := strings.Repeat("p", 1500)
	_, entries := auditRig(t, 0, func(r *gin.Engine) {
		r.POST("/api/admin/x/:seg", func(c *gin.Context) { c.Status(http.StatusOK) })
	}, http.MethodPost, "/api/admin/x/"+seg+"?q="+strings.Repeat("q", 1500), string(raw))
	if len(entries) != 1 {
		t.Fatalf("entries=%d", len(entries))
	}
	if n := len(entries[0].BeforeJSON); n >= 65535 {
		t.Fatalf("BeforeJSON is %d bytes, exceeds MySQL TEXT", n)
	}
}
