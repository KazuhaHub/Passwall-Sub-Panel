package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/node"
)

func familyNodeRouter(h *AdminNodeHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.PUT("/nodes/:id", h.UpdateMetadata)
	r.POST("/nodes/import", h.ImportExisting)
	return r
}

func familyNodeHandler() *AdminNodeHandler {
	return NewAdminNodeHandler(node.New(visibilityNodes{node: storedVisibilityNode()}, nil, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil)
}

// ADR 0045: a bad family address is the administrator's mistake, a 400 before
// anything is stored.
func TestNodeFamilyAddressRejectedWith400(t *testing.T) {
	r := familyNodeRouter(familyNodeHandler())
	for name, body := range map[string]string{
		"update hostname":     `{"address_v4":"v4.example.com"}`,
		"update v6 in v4":     `{"address_v4":"2001:4860:4860::8888"}`,
		"update v4 in v6":     `{"address_v6":"8.8.8.8"}`,
		"update private":      `{"address_v4":"10.0.0.1"}`,
		"update zone":         `{"address_v6":"fe80::1%eth0"}`,
		"update mapped":       `{"address_v6":"::ffff:8.8.8.8"}`,
		"update bracketed v6": `{"address_v6":"[2001:4860:4860::8888]"}`,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/nodes/1", bytes.NewBufferString(body)))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "address_v") {
			t.Errorf("%s: status %d body %s", name, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/nodes/import",
		bytes.NewBufferString(`{"panel_id":1,"inbound_id":2,"display_name":"n","server_address":"n.example","region":"US","address_v6":"nope"}`)))
	if w.Code != http.StatusBadRequest {
		t.Errorf("import: status %d body %s", w.Code, w.Body.String())
	}
}

// An editor that does not know the fields leaves them alone; an explicit
// empty string clears one; a value is stored canonical.
func TestApplyFamilyAddressesPatchSemantics(t *testing.T) {
	n := &domain.Node{AddressV4: "8.8.8.8", AddressV6: "2001:4860:4860::8888"}
	if err := applyFamilyAddresses(n, nil, nil); err != nil || n.AddressV4 != "8.8.8.8" || n.AddressV6 != "2001:4860:4860::8888" {
		t.Fatalf("omitted fields must keep the stored values: %+v %v", n, err)
	}
	empty, upper := "", " 2001:4860:4860:0:0:0:0:ABCD "
	if err := applyFamilyAddresses(n, &empty, &upper); err != nil {
		t.Fatal(err)
	}
	if n.AddressV4 != "" || n.AddressV6 != "2001:4860:4860::abcd" {
		t.Fatalf("explicit values: %+v", n)
	}
	bad := "example.com"
	if err := applyFamilyAddresses(n, &bad, nil); err == nil || n.AddressV4 != "" || n.AddressV6 != "2001:4860:4860::abcd" {
		t.Fatalf("a rejected value must leave the node untouched: %+v %v", n, err)
	}
}

func TestNodeDTOCarriesFamilyAddresses(t *testing.T) {
	dto := (&AdminNodeHandler{}).toNodeDTO(&domain.Node{ID: 1, AddressV4: "8.8.8.8", AddressV6: "2001:4860:4860::8888"}, nil)
	raw, _ := json.Marshal(dto)
	for _, want := range []string{`"address_v4":"8.8.8.8"`, `"address_v6":"2001:4860:4860::8888"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("DTO lacks %s: %s", want, raw)
		}
	}
}

// ADR 0045 §5: admins see the per-family snapshot including the probe detail
// (the reason a v6 address was not probed is the whole point of showing it).
func TestNodeDTOCarriesFamilyHealth(t *testing.T) {
	checked := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	n := storedVisibilityNode()
	n.AddressV6 = "2001:db8::5"
	n.FamilyHealth = []domain.AddressFamilyHealth{
		{Family: "v6", Address: "2001:db8::5", Port: 443, State: domain.NodeHealthNotProbed, Detail: "PSP host has no IPv6 egress", CheckedAt: &checked},
	}
	dto := familyNodeHandler().toNodeDTO(n, nil)
	if len(dto.FamilyHealth) != 1 {
		t.Fatalf("family health = %#v", dto.FamilyHealth)
	}
	raw, _ := json.Marshal(dto.FamilyHealth[0])
	for _, want := range []string{`"family":"v6"`, `"address":"2001:db8::5"`, `"port":443`, `"state":"not_probed"`, `"detail":"PSP host has no IPv6 egress"`, `"checked_at"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %s in %s", want, raw)
		}
	}
	if dto := familyNodeHandler().toNodeDTO(storedVisibilityNode(), nil); dto.FamilyHealth != nil {
		t.Fatalf("absent snapshot must stay absent: %#v", dto.FamilyHealth)
	}
}
