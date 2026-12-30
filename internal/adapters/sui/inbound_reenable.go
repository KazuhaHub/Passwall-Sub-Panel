package sui

import (
	"context"
	"fmt"
	"sort"
)

// S-UI 1.6.12 (upstream a4480f5) DISABLES an inbound whose last assigned client
// is deleted or unassigned, when that inbound type would otherwise run with an
// empty user list and accept connections it used to refuse
// (service/inbounds.go lostLastClient / opensWithoutUsers). The flag is stored,
// and from the same release an edit that omits `enable` keeps the stored value
// (EnableSet, upstream b4cc6e0), so neither a client added later nor PSP's own
// UpdateInbound turns the inbound back on: the next user PSP puts on it is
// accepted by the panel and can never connect.
//
// PSP's own writes cause the disable — every user leaving an SS-2022 node is a
// PSP delete or detach — so PSP undoes it, under the narrowest rule that still
// covers the case:
//
//   - only an inbound of a type the upstream rule disables (opensWithoutUsers);
//   - only while it is stored as disabled;
//   - only when the clients PSP is writing right now are the ONLY clients
//     assigned to it: before the write no other client was there, so the panel
//     had nothing on it to protect, and after the write it has a user, so the
//     upstream safety reason no longer holds (the panel's own post-save check
//     would disable it again if it did not);
//   - never for an inbound that still has another client: an admin who switched
//     off an inbound in use did that on purpose.
//
// The one case this cannot tell apart is an admin who switched off an inbound
// of one of these types while it had no clients at all, and then let PSP put a
// user on it: the database stores the same row either way. PSP turns that one
// back on, because the inbound is one PSP is placing a user on and S-UI's
// enable switch is not something PSP's node model can express.

// opensWithoutUsers mirrors S-UI's InboundService.opensWithoutUsers.
func opensWithoutUsers(raw map[string]any) bool {
	switch stringValue(raw["type"]) {
	case "mixed", "socks", "http", "snell":
		return true
	case "shadowsocks":
		method := stringValue(raw["method"])
		return !boolValue(raw["managed"]) &&
			(method == "2022-blake3-aes-128-gcm" || method == "2022-blake3-aes-256-gcm")
	}
	return false
}

// storedDisabled reports whether the row says enable=false. A row without the
// key (S-UI before the switch existed) is enabled.
func storedDisabled(raw map[string]any) bool {
	v, ok := raw["enable"].(bool)
	return ok && !v
}

// inboundEnabled is the value PSP reports for an S-UI inbound.
func inboundEnabled(raw map[string]any) bool { return !storedDisabled(raw) }

// soleClientInbounds returns the inbounds in targets that no client other than
// the ones named in writing is assigned to, read from the client list taken
// before the write.
func soleClientInbounds(before []clientModel, writing map[string]bool, targets []int) []int {
	others := make(map[int]int)
	for _, client := range before {
		if writing[client.Name] {
			continue
		}
		for _, id := range client.Inbounds {
			others[id]++
		}
	}
	seen := make(map[int]bool, len(targets))
	out := make([]int, 0, len(targets))
	for _, id := range targets {
		if id <= 0 || seen[id] || others[id] > 0 {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

// reenableEmptiedInbounds turns back on each candidate that S-UI stores as
// disabled and whose type is one the upstream rule disables. Called with
// writeMu held, after the client write succeeded. An error names the inbound;
// the client write itself has already landed.
func (c *Client) reenableEmptiedInbounds(ctx context.Context, candidates []int) error {
	if len(candidates) == 0 {
		return nil
	}
	rows, err := c.fullInbounds(ctx, candidates)
	if err != nil {
		return fmt.Errorf("S-UI: read inbounds to re-enable: %w", err)
	}
	for _, id := range candidates {
		row := rows[id]
		if row == nil || !storedDisabled(row) || !opensWithoutUsers(row) {
			continue
		}
		body := make(map[string]any, len(row))
		for key, value := range row {
			if key != "users" {
				body[key] = value
			}
		}
		body["id"] = id
		body["enable"] = true
		if err := c.save(ctx, "inbounds", "edit", body); err != nil {
			return fmt.Errorf("S-UI inbound %d was disabled by the panel when its last client left; re-enabling it failed: %w", id, err)
		}
	}
	return nil
}

func namesOf(models []clientModel) map[string]bool {
	out := make(map[string]bool, len(models))
	for _, m := range models {
		out[m.Name] = true
	}
	return out
}

func inboundsOf(models []clientModel) []int {
	var out []int
	for _, m := range models {
		out = append(out, m.Inbounds...)
	}
	return out
}
