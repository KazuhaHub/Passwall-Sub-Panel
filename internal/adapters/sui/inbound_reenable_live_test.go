package sui

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// TestLive_SUIReenablesEmptiedInbound drives S-UI 1.6.12+'s last-client rule
// (inbound_reenable.go) against a real panel. On a panel older than 1.6.12 the
// inbound is never disabled, and every assertion that follows still holds:
// nothing is edited and the inbound stays on.
func TestLive_SUIReenablesEmptiedInbound(t *testing.T) {
	c, ctx := liveClient(t)
	key := func(n int) string {
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(b)
	}
	for i, tc := range []struct {
		method string
		keyLen int
	}{{"2022-blake3-aes-128-gcm", 16}, {"2022-blake3-aes-256-gcm", 32}} {
		t.Run(tc.method, func(t *testing.T) {
			port := 45881 + i
			settings, _ := json.Marshal(map[string]any{"method": tc.method, "password": key(tc.keyLen), "network": "tcp,udp", "clients": []any{}})
			stream, _ := json.Marshal(map[string]any{"security": "none", "network": "tcp"})
			id, err := c.AddInbound(ctx, ports.InboundSpec{
				Remark: fmt.Sprintf("psp-livetest-ss2022-%d", i), Enable: true, Listen: "127.0.0.1", Port: port,
				Protocol: "shadowsocks", Settings: string(settings), StreamSettings: string(stream),
			})
			if err != nil {
				t.Fatalf("AddInbound: %v", err)
			}
			t.Cleanup(func() { _ = c.DelInbound(context.Background(), id) })
			// The panel's own stored switch is read raw, so the test does not
			// depend on the adapter's reading of it; the adapter's GetInbound
			// must agree with it.
			enabled := func(stage string) bool {
				t.Helper()
				row, err := c.fullInbound(ctx, id)
				if err != nil || row == nil {
					t.Fatalf("%s: read row: %v", stage, err)
				}
				stored, present := row["enable"].(bool)
				on := !present || stored
				got, err := c.GetInbound(ctx, id)
				if err != nil {
					t.Fatalf("%s: GetInbound: %v", stage, err)
				}
				if got.Enable != on {
					t.Fatalf("%s: GetInbound Enable = %v, panel stores %v", stage, got.Enable, on)
				}
				return on
			}
			email := func(tag string) string {
				return fmt.Sprintf("psp-livetest-%s-%d@psp.local", tag, time.Now().UnixNano())
			}

			first := email("first")
			if err := c.AddClient(ctx, id, ports.ClientSpec{Email: first, Enable: true, Password: key(tc.keyLen)}); err != nil {
				t.Fatalf("add first: %v", err)
			}
			if err := c.DelClientByEmail(ctx, first); err != nil {
				t.Fatalf("delete first: %v", err)
			}
			disabledByPanel := !enabled("after the last client was deleted")
			t.Logf("panel disabled the emptied inbound: %v", disabledByPanel)

			// A new user turns it back on: the case PSP could not recover before.
			second := email("second")
			t.Cleanup(func() { _ = c.DelClientByEmail(context.Background(), second) })
			if err := c.AddClient(ctx, id, ports.ClientSpec{Email: second, Enable: true, Password: key(tc.keyLen)}); err != nil {
				t.Fatalf("add second: %v", err)
			}
			if !enabled("after a new client was added") {
				t.Fatal("inbound still disabled after PSP added a client to it")
			}

			// Detaching the last client lets the panel disable it again, and an
			// attach brings it back, through the editbulk path.
			if err := c.DetachClient(ctx, second, []int{id}); err != nil {
				t.Fatalf("detach: %v", err)
			}
			if disabledByPanel && enabled("after the last client was detached") {
				t.Fatal("panel that disabled on delete did not disable on detach")
			}
			if err := c.AttachClient(ctx, second, []int{id}); err != nil {
				t.Fatalf("attach: %v", err)
			}
			if !enabled("after the client was attached again") {
				t.Fatal("inbound still disabled after PSP attached a client to it")
			}

			// An inbound switched off while it still has a client is left off:
			// that is an admin's decision, not the last-client rule.
			if disabledByPanel {
				row, err := c.fullInbound(ctx, id)
				if err != nil {
					t.Fatalf("read row: %v", err)
				}
				body := map[string]any{}
				for k, v := range row {
					if k != "users" {
						body[k] = v
					}
				}
				body["id"], body["enable"] = id, false
				if err := c.save(ctx, "inbounds", "edit", body); err != nil {
					t.Fatalf("switch off as an admin would: %v", err)
				}
				third := email("third")
				t.Cleanup(func() { _ = c.DelClientByEmail(context.Background(), third) })
				if err := c.AddClient(ctx, id, ports.ClientSpec{Email: third, Enable: true, Password: key(tc.keyLen)}); err != nil {
					t.Fatalf("add third: %v", err)
				}
				if enabled("after a client was added to an inbound an admin switched off") {
					t.Fatal("PSP turned on an inbound an admin switched off while it had a client")
				}
			}
		})
	}
}
