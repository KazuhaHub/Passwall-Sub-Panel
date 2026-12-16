package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

func putSettings(t *testing.T, stored ports.UISettings, body map[string]any) (int, ports.UISettings, string) {
	t.Helper()
	repo := &policySettingsRepo{settings: stored}
	body["login_mode"] = "local_only"
	payload, _ := json.Marshal(body)
	rec := requestRiskPolicy(riskPolicyRouter(repo), http.MethodPut, "/api/admin/settings/ui", string(payload))
	got, _, _ := repo.snapshot()
	return rec.Code, got, rec.Body.String()
}

// ADR 0045: the global default address-family preference is validated, stored
// canonical, and a client that does not send it leaves the stored value alone.
func TestSettingsPut_SubAddressFamily(t *testing.T) {
	stored := ports.UISettings{SubAddressFamily: "v4"}

	code, got, body := putSettings(t, stored, map[string]any{"sub_address_family": " Both "})
	if code != http.StatusOK || got.SubAddressFamily != "both" {
		t.Fatalf("both: %d %q %s", code, got.SubAddressFamily, body)
	}

	code, got, body = putSettings(t, stored, map[string]any{"site_title": "x"})
	if code != http.StatusOK || got.SubAddressFamily != "v4" {
		t.Fatalf("an omitted field must keep the stored value: %d %q %s", code, got.SubAddressFamily, body)
	}

	code, got, _ = putSettings(t, stored, map[string]any{"sub_address_family": "ipv6"})
	if code != http.StatusBadRequest || got.SubAddressFamily != "v4" {
		t.Fatalf("an unknown value is a 400 and is not stored: %d %q", code, got.SubAddressFamily)
	}

	var answer struct {
		SubAddressFamily string `json:"sub_address_family"`
	}
	repo := &policySettingsRepo{settings: ports.UISettings{SubAddressFamily: "v6"}}
	rec := requestRiskPolicy(riskPolicyRouter(repo), http.MethodPut, "/api/admin/settings/ui", `{"login_mode":"local_only","sub_address_family":"v6"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer.SubAddressFamily != "v6" {
		t.Fatalf("the answer carries the value: %v %s", err, rec.Body.String())
	}
}
