package sui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// fakeReenablePanel is a stateful /apiv2 stand-in with S-UI 1.6.12+'s rules
// that matter here: deleting or detaching an inbound's last client disables an
// opensWithoutUsers inbound, an edit keeps the stored enable unless the body
// gives one, and nothing else touches the switch.
type fakeReenablePanel struct {
	t        *testing.T
	mu       sync.Mutex
	inbounds map[int]map[string]any
	clients  map[int]*clientModel
	nextID   int
	edits    []map[string]any
	failEdit bool
}

func newFakeReenablePanel(t *testing.T, inbounds ...map[string]any) *fakeReenablePanel {
	p := &fakeReenablePanel{t: t, inbounds: map[int]map[string]any{}, clients: map[int]*clientModel{}, nextID: 100}
	for _, in := range inbounds {
		p.inbounds[intValue(in["id"])] = in
	}
	return p
}

func (p *fakeReenablePanel) assigned(id int) int {
	n := 0
	for _, c := range p.clients {
		for _, in := range c.Inbounds {
			if in == id {
				n++
			}
		}
	}
	return n
}

func (p *fakeReenablePanel) disableEmptied() {
	for id, in := range p.inbounds {
		if opensWithoutUsers(in) && p.assigned(id) == 0 {
			in["enable"] = false
		}
	}
}

func (p *fakeReenablePanel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.t
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/apiv2/clients":
		var out []any
		want := r.URL.Query().Get("id")
		for id, c := range p.clients {
			if want == "" || want == strconv.Itoa(id) {
				out = append(out, c)
			}
		}
		writeObject(t, w, map[string]any{"clients": out})
	case r.Method == http.MethodGet && r.URL.Path == "/apiv2/tls":
		writeObject(t, w, map[string]any{"tls": []any{}})
	case r.Method == http.MethodGet && r.URL.Path == "/apiv2/inbounds":
		var out []any
		for _, s := range strings.Split(r.URL.Query().Get("id"), ",") {
			id, _ := strconv.Atoi(s)
			if in, ok := p.inbounds[id]; ok {
				out = append(out, in)
			}
		}
		writeObject(t, w, map[string]any{"inbounds": out})
	case r.Method == http.MethodPost && r.URL.Path == "/apiv2/save":
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		data := []byte(r.Form.Get("data"))
		switch r.Form.Get("object") + "/" + r.Form.Get("action") {
		case "clients/new":
			var m clientModel
			_ = json.Unmarshal(data, &m)
			p.nextID++
			m.ID = p.nextID
			p.clients[m.ID] = &m
		case "clients/addbulk":
			var ms []clientModel
			_ = json.Unmarshal(data, &ms)
			for i := range ms {
				p.nextID++
				ms[i].ID = p.nextID
				p.clients[ms[i].ID] = &ms[i]
			}
		case "clients/edit":
			var m clientModel
			_ = json.Unmarshal(data, &m)
			p.clients[m.ID] = &m
		case "clients/editbulk":
			var ms []clientModel
			_ = json.Unmarshal(data, &ms)
			for i := range ms {
				p.clients[ms[i].ID] = &ms[i]
			}
			p.disableEmptied()
		case "clients/del":
			var id int
			_ = json.Unmarshal(data, &id)
			delete(p.clients, id)
			p.disableEmptied()
		case "inbounds/edit":
			if p.failEdit {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": "boom"})
				return
			}
			var body map[string]any
			_ = json.Unmarshal(data, &body)
			p.edits = append(p.edits, body)
			id := intValue(body["id"])
			stored := p.inbounds[id]
			for k, v := range body {
				stored[k] = v
			}
		default:
			t.Errorf("unexpected save %s/%s", r.Form.Get("object"), r.Form.Get("action"))
			http.NotFound(w, r)
			return
		}
		writeObject(t, w, nil)
	default:
		t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		http.NotFound(w, r)
	}
}

func ss2022(id int, method string, managed bool, enabled bool) map[string]any {
	return map[string]any{
		"id": id, "type": "shadowsocks", "tag": "ss-" + strconv.Itoa(id), "listen": "::", "listen_port": 40000 + id,
		"method": method, "password": "server-key", "managed": managed, "enable": enabled,
		"users": []any{"locked"}, "out_json": map[string]any{"keep": "me"},
	}
}

func reenableClient(t *testing.T, p *fakeReenablePanel) *Client {
	t.Helper()
	server := httptest.NewServer(p)
	t.Cleanup(server.Close)
	return testClient(server)
}

func spec(email string) ports.ClientSpec {
	return ports.ClientSpec{Email: email, Enable: true, Password: "user-key"}
}

func TestReenableAfterLastClientLeftAndANewOneArrives(t *testing.T) {
	for _, method := range []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm"} {
		t.Run(method, func(t *testing.T) {
			p := newFakeReenablePanel(t, ss2022(1, method, false, true))
			c := reenableClient(t, p)
			ctx := context.Background()
			if err := c.AddClient(ctx, 1, spec("a@psp")); err != nil {
				t.Fatalf("add a: %v", err)
			}
			if err := c.DelClientByEmail(ctx, "a@psp"); err != nil {
				t.Fatalf("del a: %v", err)
			}
			if got, _ := c.GetInbound(ctx, 1); got == nil || got.Enable {
				t.Fatalf("after the last client left, GetInbound must report the panel's disable; got %+v", got)
			}
			if err := c.AddClient(ctx, 1, spec("b@psp")); err != nil {
				t.Fatalf("add b: %v", err)
			}
			if len(p.edits) != 1 {
				t.Fatalf("inbound edits = %d, want 1", len(p.edits))
			}
			edit := p.edits[0]
			if edit["enable"] != true || intValue(edit["id"]) != 1 {
				t.Fatalf("edit = %#v", edit)
			}
			if _, ok := edit["users"]; ok {
				t.Fatalf("edit sent users back: %#v", edit)
			}
			if edit["method"] != method || edit["password"] != "server-key" || edit["out_json"] == nil {
				t.Fatalf("edit did not keep the stored row: %#v", edit)
			}
			if got, _ := c.GetInbound(ctx, 1); got == nil || !got.Enable {
				t.Fatalf("inbound not back on: %+v", got)
			}
		})
	}
}

func TestReenableLeavesInboundsAlone(t *testing.T) {
	cases := []struct {
		name    string
		inbound map[string]any
		other   bool // another client is already assigned
	}{
		{"another client still assigned", ss2022(1, "2022-blake3-aes-128-gcm", false, false), true},
		{"managed shadowsocks", ss2022(1, "2022-blake3-aes-128-gcm", true, false), false},
		{"non-2022 shadowsocks", ss2022(1, "aes-128-gcm", false, false), false},
		{"vless", map[string]any{"id": 1, "type": "vless", "tag": "v", "enable": false}, false},
		{"row without enable", map[string]any{"id": 1, "type": "shadowsocks", "tag": "s", "method": "2022-blake3-aes-128-gcm"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeReenablePanel(t, tc.inbound)
			if tc.other {
				p.clients[7] = &clientModel{ID: 7, Name: "admin-user", Inbounds: []int{1}}
			}
			c := reenableClient(t, p)
			if err := c.AddClient(context.Background(), 1, spec("b@psp")); err != nil {
				t.Fatalf("add: %v", err)
			}
			if len(p.edits) != 0 {
				t.Fatalf("inbound was edited: %#v", p.edits)
			}
		})
	}
}

func TestReenableOnAttachBulkCreateAndRetriedUpdate(t *testing.T) {
	ctx := context.Background()

	t.Run("attach", func(t *testing.T) {
		p := newFakeReenablePanel(t, ss2022(1, "2022-blake3-aes-256-gcm", false, false),
			map[string]any{"id": 2, "type": "vless", "tag": "v", "enable": true})
		p.clients[7] = &clientModel{ID: 7, Name: "u@psp", Inbounds: []int{2}}
		c := reenableClient(t, p)
		if _, err := c.BulkAttach(ctx, []string{"u@psp"}, []int{1}); err != nil {
			t.Fatalf("attach: %v", err)
		}
		if len(p.edits) != 1 || p.inbounds[1]["enable"] != true {
			t.Fatalf("edits = %#v, stored = %#v", p.edits, p.inbounds[1])
		}
	})

	t.Run("detach does not re-enable", func(t *testing.T) {
		p := newFakeReenablePanel(t, ss2022(1, "2022-blake3-aes-256-gcm", false, true))
		p.clients[7] = &clientModel{ID: 7, Name: "u@psp", Inbounds: []int{1}}
		c := reenableClient(t, p)
		if err := c.DetachClient(ctx, "u@psp", []int{1}); err != nil {
			t.Fatalf("detach: %v", err)
		}
		if len(p.edits) != 0 || p.inbounds[1]["enable"] != false {
			t.Fatalf("edits = %#v, stored = %#v", p.edits, p.inbounds[1])
		}
	})

	t.Run("bulk create", func(t *testing.T) {
		p := newFakeReenablePanel(t, ss2022(1, "2022-blake3-aes-128-gcm", false, false))
		c := reenableClient(t, p)
		_, err := c.BulkCreateClients(ctx, []ports.BulkCreateClientItem{
			{Spec: spec("a@psp"), InboundIDs: []int{1}}, {Spec: spec("b@psp"), InboundIDs: []int{1}},
		})
		if err != nil {
			t.Fatalf("bulk create: %v", err)
		}
		if len(p.edits) != 1 {
			t.Fatalf("edits = %#v", p.edits)
		}
	})

	t.Run("an add retried as an update still re-enables", func(t *testing.T) {
		p := newFakeReenablePanel(t, ss2022(1, "2022-blake3-aes-128-gcm", false, false))
		p.clients[7] = &clientModel{ID: 7, Name: "a@psp", Inbounds: []int{1}}
		c := reenableClient(t, p)
		if err := c.UpdateClient(ctx, spec("a@psp")); err != nil {
			t.Fatalf("update: %v", err)
		}
		if len(p.edits) != 1 {
			t.Fatalf("edits = %#v", p.edits)
		}
	})
}

func TestReenableFailureIsReported(t *testing.T) {
	p := newFakeReenablePanel(t, ss2022(1, "2022-blake3-aes-128-gcm", false, false))
	p.failEdit = true
	c := reenableClient(t, p)
	err := c.AddClient(context.Background(), 1, spec("b@psp"))
	if err == nil || !strings.Contains(err.Error(), "re-enabling it failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestListInboundsReportsStoredEnable(t *testing.T) {
	if inboundEnabled(map[string]any{"enable": false}) {
		t.Fatal("enable=false reported as enabled")
	}
	if !inboundEnabled(map[string]any{}) {
		t.Fatal("a row without enable (S-UI before the switch) must read as enabled")
	}
}
