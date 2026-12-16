package xui

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
)

// TestLive_XUIDisableSurvivesQuotaSweep pins that a PSP disable holds on a
// client the panel's own quota sweep had already switched off.
//
// 3X-UI 3.12.0 re-enables such a client on /clients/update whenever the body's
// totalGB/expiryTime leave a usable window (upstream renewalReenables), and the
// cap PSP pushes always leaves one: panel counter + headroom, with a one-byte
// sentinel for an exhausted user. Both cases are driven here, through
// UpdateClient exactly as the sync pushes them. On 3.12.0 without
// confirmDisabled both came back enabled; on 3.11.0 both held.
func TestLive_XUIDisableSurvivesQuotaSweep(t *testing.T) {
	base := os.Getenv("PSP_LIVE_XUI_URL")
	token := os.Getenv("PSP_LIVE_XUI_TOKEN")
	dbPath := os.Getenv("PSP_LIVE_XUI_DB")
	if base == "" || token == "" || dbPath == "" {
		t.Skip("set PSP_LIVE_XUI_URL, PSP_LIVE_XUI_TOKEN and PSP_LIVE_XUI_DB")
	}
	jar, _ := cookiejar.New(nil)
	c := &Client{
		baseURL: strings.TrimRight(base, "/"), apiToken: token,
		http: &http.Client{Timeout: 30 * time.Second, Jar: jar}, jar: jar,
	}
	ctx := context.Background()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open panel db: %v", err)
	}
	defer db.Close()

	const GB = int64(1) << 30
	const limit = 100 * GB
	const lifetime = 100 * GB

	settings, _ := json.Marshal(map[string]any{"clients": []any{}, "decryption": "none", "fallbacks": []any{}})
	stream, _ := json.Marshal(map[string]any{"network": "tcp", "security": "none"})
	sniffing, _ := json.Marshal(map[string]any{"enabled": false, "destOverride": []string{"http", "tls"}})
	stamp := time.Now().UnixNano()
	inbID, err := c.AddInbound(ctx, ports.InboundSpec{
		Remark: fmt.Sprintf("psp-disable-%d", stamp), Enable: false, Port: scratchPort(stamp),
		Protocol: "vless", Settings: string(settings),
		StreamSettings: string(stream), Sniffing: string(sniffing),
	})
	if err != nil {
		t.Fatalf("AddInbound: %v", err)
	}
	t.Cleanup(func() { _ = c.DelInbound(context.Background(), inbID) })

	trafficEnabled := func(t *testing.T, email string) bool {
		t.Helper()
		var e bool
		if err := db.QueryRow(`SELECT enable FROM client_traffics WHERE email = ?`, email).Scan(&e); err != nil {
			t.Fatalf("read client_traffics: %v", err)
		}
		return e
	}

	for i, tc := range []struct {
		name       string
		periodUsed int64
	}{
		{"an exhausted user stays suspended", limit},
		{"an admin disable holds while quota remains", 40 * GB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			email := fmt.Sprintf("u%d-dis%d@psp.local", stamp, i)
			uuid := fmt.Sprintf("%08x-0000-4000-8000-%012d", stamp&0xffffffff, 900+i)
			if err := c.AddClientToInbounds(ctx, []int{inbID}, ports.ClientSpec{Email: email, ID: uuid, Enable: true}); err != nil {
				t.Fatalf("AddClientToInbounds: %v", err)
			}
			t.Cleanup(func() { _, _ = c.BulkDelByEmail(context.Background(), []string{email}) })

			// The user ran up to the cap the panel enforced last, and the
			// panel's sweep (@every 5s) switched them off.
			if _, err := db.Exec(`UPDATE client_traffics SET up = ?, down = ? WHERE email = ?`,
				lifetime/2, lifetime-lifetime/2, email); err != nil {
				t.Fatalf("seed usage: %v", err)
			}
			if err := c.UpdateClient(ctx, ports.ClientSpec{Email: email, ID: uuid, Enable: true, TotalGB: lifetime}); err != nil {
				t.Fatalf("UpdateClient (cap at usage): %v", err)
			}
			deadline := time.Now().Add(20 * time.Second)
			for trafficEnabled(t, email) {
				if time.Now().After(deadline) {
					t.Fatal("the panel's quota sweep never switched the client off")
				}
				time.Sleep(1500 * time.Millisecond)
			}

			// PSP now wants the user off, with the cap it really computes.
			panelCap := domain.PanelQuotaCap(user.TrafficFloorBytes(limit, tc.periodUsed), lifetime)
			if err := c.UpdateClient(ctx, ports.ClientSpec{Email: email, ID: uuid, Enable: false, TotalGB: panelCap}); err != nil {
				t.Fatalf("UpdateClient (disable): %v", err)
			}
			got, err := c.GetClient(ctx, email)
			if err != nil || got == nil {
				t.Fatalf("GetClient: %v %v", got, err)
			}
			if got.Enable || trafficEnabled(t, email) {
				t.Fatalf("pushed enable=false with totalGB=lifetime+%d: client.enable=%v traffic.enable=%v, want both off",
					panelCap-lifetime, got.Enable, trafficEnabled(t, email))
			}
		})
	}
}
