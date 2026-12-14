package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// ADR 0045: the admin's user view carries the user's own preference ("" =
// follows the default), and the edit request maps onto the service patch with
// nil = leave alone.
func TestAdminUserDTOAndRequestCarryAddressFamily(t *testing.T) {
	h := &AdminUserHandler{}
	dto := h.toDTOWith(&domain.User{ID: 1, SubAddressFamily: "both"}, ports.UISettings{}, time.UTC, "", false)
	raw, _ := json.Marshal(dto)
	if !strings.Contains(string(raw), `"sub_address_family":"both"`) {
		t.Fatalf("DTO lacks the preference: %s", raw)
	}
	dto = h.toDTOWith(&domain.User{ID: 1}, ports.UISettings{}, time.UTC, "", false)
	raw, _ = json.Marshal(dto)
	if !strings.Contains(string(raw), `"sub_address_family":""`) {
		t.Fatalf("an inheriting user shows the empty string: %s", raw)
	}

	var req updateUserRequest
	if err := json.Unmarshal([]byte(`{"remark":"r"}`), &req); err != nil || req.SubAddressFamily != nil {
		t.Fatalf("an omitted field must stay nil: %+v %v", req.SubAddressFamily, err)
	}
	if err := json.Unmarshal([]byte(`{"sub_address_family":""}`), &req); err != nil || req.SubAddressFamily == nil || *req.SubAddressFamily != "" {
		t.Fatalf("an explicit empty string must survive as inherit: %+v %v", req.SubAddressFamily, err)
	}
}
