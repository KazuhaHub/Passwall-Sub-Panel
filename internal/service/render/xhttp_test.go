package render

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

const (
	xhttpReality = `{"network":"xhttp","security":"reality",` +
		`"realitySettings":{"serverNames":["www.microsoft.com"],"shortIds":["abcd"],` +
		`"privateKey":"aPriv","settings":{"publicKey":"aPubKey","fingerprint":"chrome"}},` +
		`"xhttpSettings":{"path":"/xh","host":"origin.example.com","mode":"packet-up"}}`
	xhttpBare = `{"network":"xhttp","security":"reality",` +
		`"realitySettings":{"serverNames":["www.microsoft.com"],"shortIds":["abcd"],` +
		`"settings":{"publicKey":"aPubKey","fingerprint":"chrome"}},"xhttpSettings":{}}`
	splitHTTPTLS = `{"network":"splithttp","security":"tls",` +
		`"tlsSettings":{"serverName":"origin.example.com","settings":{"fingerprint":"chrome"}},` +
		`"splithttpSettings":{"path":"/sh","host":"origin.example.com"}}`
)

// Mihomo carries XHTTP as network xhttp plus xhttp-opts (path, host, mode).
func TestMihomoEmitsXHTTPOptions(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "origin.example.com"}
	u := &domain.User{UUID: "uuid-1"}
	got, err := emitProxy("x", n, u, cdnInbound("vless", xhttpReality), "", "", nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if got["network"] != "xhttp" {
		t.Fatalf("network = %v, want xhttp", got["network"])
	}
	opts, ok := got["xhttp-opts"].(map[string]any)
	if !ok {
		t.Fatalf("xhttp-opts missing: %#v", got)
	}
	if opts["path"] != "/xh" || opts["host"] != "origin.example.com" || opts["mode"] != "packet-up" {
		t.Errorf("xhttp-opts = %#v", opts)
	}
	if _, ok := got["reality-opts"]; !ok {
		t.Errorf("REALITY must still be carried: %#v", got)
	}

	// Unset fields: path defaults to "/", no host, no mode (the client's auto).
	got, _ = emitProxy("x", n, u, cdnInbound("vless", xhttpBare), "", "", nil, "", false)
	opts = got["xhttp-opts"].(map[string]any)
	if opts["path"] != "/" {
		t.Errorf("default path = %v, want /", opts["path"])
	}
	if _, has := opts["host"]; has {
		t.Errorf("empty host must be omitted: %#v", opts)
	}
	if _, has := opts["mode"]; has {
		t.Errorf("empty mode must be omitted: %#v", opts)
	}

	// The legacy splithttp name renders as xhttp.
	got, _ = emitProxy("x", n, u, cdnInbound("vless", splitHTTPTLS), "", "", nil, "", false)
	if got["network"] != "xhttp" || got["xhttp-opts"].(map[string]any)["path"] != "/sh" {
		t.Errorf("splithttp: %#v", got)
	}
}

// The VLESS share link carries type=xhttp with path, host and mode.
func TestURIEmitsXHTTPQuery(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "origin.example.com"}
	u := &domain.User{UUID: "uuid-1"}
	raw, err := buildURI("x", n, u, cdnInbound("vless", xhttpReality), "", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if q.Get("type") != "xhttp" || q.Get("path") != "/xh" || q.Get("host") != "origin.example.com" || q.Get("mode") != "packet-up" {
		t.Errorf("query = %v", q)
	}
	if q.Get("security") != "reality" || q.Get("pbk") != "aPubKey" {
		t.Errorf("REALITY params lost: %v", q)
	}

	raw, _ = buildURI("x", n, u, cdnInbound("vless", xhttpBare), "", "", nil, "")
	parsed, _ = url.Parse(raw)
	q = parsed.Query()
	if q.Get("path") != "/" || q.Has("host") || q.Has("mode") {
		t.Errorf("bare query = %v", q)
	}

	raw, _ = buildURI("x", n, u, cdnInbound("vless", splitHTTPTLS), "", "", nil, "")
	parsed, _ = url.Parse(raw)
	if q := parsed.Query(); q.Get("type") != "xhttp" || q.Get("path") != "/sh" {
		t.Errorf("splithttp query = %v", q)
	}
}

// A line's Host override replaces the XHTTP host like any other transport's.
func TestRelayHostOverrideAppliesToXHTTP(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "origin.example.com"}
	u := &domain.User{UUID: "uuid-1"}
	ext := &domain.RelayLine{Address: "gz.relay.cn", Port: 20001, Host: "front.example.net", Enabled: true}
	got, _ := emitProxy("x", n, u, cdnInbound("vless", xhttpReality), "", "", ext, "", false)
	if got["xhttp-opts"].(map[string]any)["host"] != "front.example.net" {
		t.Errorf("mihomo host: %#v", got["xhttp-opts"])
	}
	raw, _ := buildURI("x", n, u, cdnInbound("vless", xhttpReality), "", "", ext, "")
	if !strings.Contains(raw, "host=front.example.net") {
		t.Errorf("uri host: %s", raw)
	}
}

// sing-box has no XHTTP transport: an XHTTP node is left out rather than
// emitted as a plain-TCP outbound that can never connect.
func TestBuildSingBoxOutboundsOmitsXHTTP(t *testing.T) {
	node := vlessRealityNode(true)
	node.StreamSettings = xhttpReality
	s := &Service{
		repos: ports.Repos{
			Settings: fakeSettings{ports.UISettings{EmailDomain: "kazuha.org"}},
			XUIPanel: renderPanelRepo{version: "26.7.28"},
		},
		pool: panicPool{},
	}
	out := s.buildSingBoxOutbounds(context.Background(), &domain.User{ID: 5, UUID: "uuid-of-user-5"},
		[]renderItem{{name: "US-1", node: node}}, nil, nil, nil, ports.UISettings{EmailDomain: "kazuha.org"})
	for _, outbound := range out {
		if outbound["tag"] == "US-1" {
			t.Fatalf("XHTTP node was emitted to sing-box: %#v", outbound)
		}
	}
}

// VMess links carry XHTTP like V2rayN stores it: path, host, and the mode in
// "type" (V2rayN's header-type slot, which holds the XHTTP mode).
func TestVMessURIEmitsXHTTP(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "origin.example.com"}
	u := &domain.User{UUID: "uuid-1"}
	stream := `{"network":"xhttp","security":"tls","tlsSettings":{"serverName":"origin.example.com"},` +
		`"xhttpSettings":{"path":"/xh","host":"origin.example.com","mode":"stream-up"}}`
	raw, err := buildURI("x", n, u, cdnInbound("vmess", stream), "", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "vmess://"))
	var cfg map[string]string
	_ = json.Unmarshal(body, &cfg)
	if cfg["net"] != "xhttp" || cfg["path"] != "/xh" || cfg["host"] != "origin.example.com" || cfg["type"] != "stream-up" {
		t.Errorf("vmess xhttp = %v", cfg)
	}
}

// Mihomo carries XHTTP for VLESS only: a VMess or Trojan XHTTP node would fall
// back to plain TCP there, so it is left out instead.
func TestMihomoOmitsNonVLESSXHTTP(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "origin.example.com"}
	u := &domain.User{UUID: "uuid-1"}
	stream := `{"network":"xhttp","security":"tls","tlsSettings":{"serverName":"origin.example.com"},"xhttpSettings":{"path":"/xh"}}`
	for _, proto := range []string{"vmess", "trojan"} {
		got, err := emitProxy("x", n, u, cdnInbound(proto, stream), "", "", nil, "", false)
		if err != nil || got != nil {
			t.Errorf("%s over xhttp emitted %#v (err %v), want skipped", proto, got, err)
		}
	}
}

// The legacy splithttp name is skipped by sing-box too.
func TestBuildSingBoxOutboundsOmitsSplitHTTP(t *testing.T) {
	node := vlessRealityNode(true)
	node.StreamSettings = splitHTTPTLS
	s := &Service{
		repos: ports.Repos{
			Settings: fakeSettings{ports.UISettings{EmailDomain: "kazuha.org"}},
			XUIPanel: renderPanelRepo{version: "26.7.28"},
		},
		pool: panicPool{},
	}
	out := s.buildSingBoxOutbounds(context.Background(), &domain.User{ID: 5, UUID: "uuid-of-user-5"},
		[]renderItem{{name: "US-1", node: node}}, nil, nil, nil, ports.UISettings{EmailDomain: "kazuha.org"})
	for _, outbound := range out {
		if outbound["tag"] == "US-1" {
			t.Fatalf("splithttp node was emitted to sing-box: %#v", outbound)
		}
	}
}
