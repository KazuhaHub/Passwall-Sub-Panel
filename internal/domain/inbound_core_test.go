package domain

import (
	"errors"
	"testing"
)

func TestInboundCoreRefusal(t *testing.T) {
	const (
		cert  = `"certificates":[{"certificateFile":"/a.pem","keyFile":"/a.key"}]`
		short = `"realitySettings":{"target":"a.example:443","serverNames":["a.example"],"privateKey":"k","shortIds":["ab"]`
	)
	ss := func(method string) string { return `{"method":"` + method + `","password":"p"}` }
	for _, c := range []struct {
		name     string
		engine   NodeCoreEngine
		protocol string
		settings string
		stream   string
		sniffing string
		allocate string
		code     string // "" is accepted
		param    string // the value the message names
	}{
		{name: "vless over xhttp", engine: NodeCoreXray, stream: `{"network":"xhttp","security":"reality",` + short + `}}`},
		{name: "raw is tcp", engine: NodeCoreXray, stream: `{"network":"raw","security":"reality",` + short + `}}`},
		{name: "mkcp", engine: NodeCoreXray, stream: `{"network":"kcp"}`},
		{name: "no stream at all", engine: NodeCoreXray},
		{name: "unset engine is Xray", stream: `{"network":"http"}`, code: CodeInboundNetworkUnsupported, param: "http"},
		{name: "removed http", engine: NodeCoreXray, stream: `{"network":"http"}`, code: CodeInboundNetworkUnsupported, param: "http"},
		{name: "removed h2, any case", engine: NodeCoreXray, stream: `{"Network":"H2"}`, code: CodeInboundNetworkUnsupported, param: "h2"},
		{name: "removed quic", engine: NodeCoreXray, stream: `{"network":"quic"}`, code: CodeInboundNetworkUnsupported, param: "quic"},
		{name: "reality over ws", engine: NodeCoreXray, stream: `{"network":"ws","security":"reality",` + short + `}}`, code: CodeInboundRealityNetwork, param: "ws"},
		{name: "allowInsecure", engine: NodeCoreXray, stream: `{"network":"tcp","security":"tls","tlsSettings":{"allowInsecure":true}}`, code: CodeInboundAllowInsecure},
		{name: "allowInsecure of unused TLS settings", engine: NodeCoreXray, stream: `{"network":"tcp","security":"none","tlsSettings":{"allowInsecure":true}}`},
		{name: "removed xtls", engine: NodeCoreXray, stream: `{"network":"tcp","security":"xtls"}`, code: CodeInboundOptionUnsupported, param: "security xtls"},
		{name: "host header of httpupgrade", engine: NodeCoreXray, stream: `{"network":"httpupgrade","httpupgradeSettings":{"headers":{"Host":"a"}}}`, code: CodeInboundHostHeader, param: "httpupgradeSettings.headers"},
		{name: "host header left in unused settings", engine: NodeCoreXray, stream: `{"network":"tcp","httpupgradeSettings":{"headers":{"host":"a"}}}`, code: CodeInboundHostHeader, param: "httpupgradeSettings.headers"},
		{name: "host header of xhttp", engine: NodeCoreXray, stream: `{"network":"xhttp","xhttpSettings":{"headers":{"HOST":"a"}}}`, code: CodeInboundHostHeader, param: "xhttpSettings.headers"},
		{name: "host header of the xhttp extra", engine: NodeCoreXray, stream: `{"network":"xhttp","xhttpSettings":{"extra":{"headers":{"Host":"a"}}}}`, code: CodeInboundHostHeader, param: "xhttpSettings.extra.headers"},
		{name: "headers an xhttp extra replaces", engine: NodeCoreXray, stream: `{"network":"xhttp","xhttpSettings":{"headers":{"Host":"a"},"extra":{}}}`},
		{name: "host header of splithttp", engine: NodeCoreXray, stream: `{"network":"xhttp","splithttpSettings":{"headers":{"Host":"a"}}}`, code: CodeInboundHostHeader, param: "splithttpSettings.headers"},
		{name: "splithttp that xhttp replaces", engine: NodeCoreXray, stream: `{"network":"xhttp","xhttpSettings":{},"splithttpSettings":{"headers":{"Host":"a"}}}`},
		{name: "a key without a certificate", engine: NodeCoreXray, stream: `{"security":"tls","tlsSettings":{"certificates":[{"certificateFile":"/a.pem"},{"keyFile":"/b.key"}]}}`, code: CodeInboundCertificateRequired},
		{name: "no certificate at all", engine: NodeCoreXray, stream: `{"security":"tls","tlsSettings":{"certificates":[]}}`},
		{name: "unknown sniffer", engine: NodeCoreXray, sniffing: `{"enabled":false,"destOverride":["http","dns"]}`, code: CodeInboundOptionUnsupported, param: "sniffing.destOverride dns"},
		{name: "every sniffer Xray knows", engine: NodeCoreXray, sniffing: `{"enabled":true,"destOverride":["HTTP","tls","https","ssl","quic","fakedns","fakedns+others"]}`},
		{name: "sniffers as one string", engine: NodeCoreXray, sniffing: `{"destOverride":"http,tls"}`},
		{name: "host header of ws", engine: NodeCoreXray, stream: `{"network":"ws","wsSettings":{"headers":{"Host":"a"}}}`},
		{name: "hysteria2 on Xray", engine: NodeCoreXray, protocol: "hysteria2", code: CodeInboundProtocolUnsupported, param: "hysteria2"},
		{name: "hysteria2 on sing-box", engine: NodeCoreSingBox, protocol: "hysteria2", code: CodeInboundProtocolUnsupported, param: "hysteria2"},
		{name: "ss aes on Xray", engine: NodeCoreXray, protocol: "shadowsocks", settings: ss("2022-blake3-aes-128-gcm")},
		{name: "ss aes on sing-box", engine: NodeCoreSingBox, protocol: "shadowsocks", settings: ss("2022-blake3-aes-256-gcm")},
		{name: "ss chacha on Xray", engine: NodeCoreXray, protocol: "shadowsocks", settings: ss("2022-blake3-chacha20-poly1305"), code: CodeInboundSSMethodUnsupported, param: "2022-blake3-chacha20-poly1305"},
		{name: "ss chacha on sing-box", engine: NodeCoreSingBox, protocol: "shadowsocks", settings: ss("2022-blake3-chacha20-poly1305"), code: CodeInboundSSMethodUnsupported, param: "2022-blake3-chacha20-poly1305"},
		{name: "legacy ss", engine: NodeCoreXray, protocol: "shadowsocks", settings: ss("aes-256-gcm"), code: CodeInboundSSMethodUnsupported, param: "aes-256-gcm"},
		{name: "everything Xray reads", engine: NodeCoreXray, sniffing: `{"enabled":true,"destOverride":["http"]}`, allocate: `{"strategy":"always"}`,
			stream: `{"network":"tcp","security":"tls","tlsSettings":{"rejectUnknownSni":true},"tcpSettings":{"acceptProxyProtocol":true,"header":{"type":"http"}},"sockopt":{"tproxy":"tproxy","tcpUserTimeout":5}}`},

		{name: "sing-box http", engine: NodeCoreSingBox, stream: `{"network":"http","security":"tls","tlsSettings":{"allowInsecure":true,` + cert + `}}`},
		{name: "sing-box plain sockopt", engine: NodeCoreSingBox, stream: `{"sockopt":{"mark":1,"tcpFastOpen":true,"tproxy":"off"}}`, sniffing: `{"enabled":false,"destOverride":[]}`},
		{name: "sing-box reality over ws", engine: NodeCoreSingBox, stream: `{"network":"ws","security":"reality",` + short + `,"minClientVer":"1.0.0"}}`},
		{name: "sing-box xhttp", engine: NodeCoreSingBox, stream: `{"network":"xhttp"}`, code: CodeInboundNetworkUnsupported, param: "xhttp"},
		{name: "sing-box tls without a certificate", engine: NodeCoreSingBox, stream: `{"security":"tls"}`, code: CodeInboundCertificateRequired},
		{name: "sing-box tls with half a certificate", engine: NodeCoreSingBox, stream: `{"security":"tls","tlsSettings":{"certificates":[{"certificate":["PEM"]}]}}`, code: CodeInboundCertificateRequired},
		{name: "sing-box inline certificate", engine: NodeCoreSingBox, stream: `{"security":"tls","tlsSettings":{"certificates":[{"certificate":["PEM"],"key":"KEY"}]}}`},
		{name: "sing-box trojan without tls", engine: NodeCoreSingBox, protocol: "trojan", stream: `{"network":"tcp"}`, code: CodeInboundCertificateRequired},
		{name: "sing-box sniffing", engine: NodeCoreSingBox, sniffing: `{"enabled":true}`, code: CodeInboundOptionUnsupported, param: "sniffing"},
		{name: "sing-box sniffing list, off", engine: NodeCoreSingBox, sniffing: `{"enabled":false,"destOverride":["http"]}`, code: CodeInboundOptionUnsupported, param: "sniffing"},
		{name: "sing-box allocate", engine: NodeCoreSingBox, allocate: `{"strategy":"always"}`, code: CodeInboundOptionUnsupported, param: "allocate"},
		{name: "sing-box empty allocate", engine: NodeCoreSingBox, allocate: `{}`},
		{name: "sing-box proxy protocol", engine: NodeCoreSingBox, stream: `{"network":"ws","wsSettings":{"acceptProxyProtocol":true}}`, code: CodeInboundOptionUnsupported, param: "acceptProxyProtocol"},
		{name: "sing-box tcp header", engine: NodeCoreSingBox, stream: `{"network":"tcp","tcpSettings":{"header":{"type":"http"}}}`, code: CodeInboundOptionUnsupported, param: "tcpSettings.header"},
		{name: "sing-box grpc authority", engine: NodeCoreSingBox, stream: `{"network":"grpc","grpcSettings":{"authority":"a"}}`, code: CodeInboundOptionUnsupported, param: "authority"},
		{name: "sing-box grpc multiMode", engine: NodeCoreSingBox, stream: `{"network":"grpc","grpcSettings":{"multiMode":true}}`, code: CodeInboundOptionUnsupported, param: "multiMode"},
		{name: "sing-box rejectUnknownSni", engine: NodeCoreSingBox, stream: `{"security":"tls","tlsSettings":{"rejectUnknownSni":true,` + cert + `}}`, code: CodeInboundOptionUnsupported, param: "rejectUnknownSni"},
		{name: "sing-box reality xver", engine: NodeCoreSingBox, stream: `{"security":"reality",` + short + `,"xver":1}}`, code: CodeInboundOptionUnsupported, param: "xver"},
		{name: "sing-box reality version", engine: NodeCoreSingBox, stream: `{"security":"reality",` + short + `,"minClientVer":"26.0.0"}}`, code: CodeInboundOptionUnsupported, param: "minClientVer"},
		{name: "sing-box vmess reality", engine: NodeCoreSingBox, protocol: "vmess", stream: `{"security":"reality",` + short + `}}`, code: CodeInboundOptionUnsupported, param: "security reality"},
		{name: "sing-box tproxy", engine: NodeCoreSingBox, stream: `{"sockopt":{"tproxy":"tproxy"}}`, code: CodeInboundOptionUnsupported, param: "sockopt.tproxy"},
		{name: "sing-box user timeout", engine: NodeCoreSingBox, stream: `{"sockopt":{"tcpUserTimeout":10}}`, code: CodeInboundOptionUnsupported, param: "sockopt.tcpUserTimeout"},
		{name: "sing-box ss with tls", engine: NodeCoreSingBox, protocol: "shadowsocks", settings: ss("2022-blake3-aes-128-gcm"), stream: `{"security":"tls","tlsSettings":{` + cert + `}}`, code: CodeInboundOptionUnsupported, param: "security tls"},
		{name: "sing-box ss over ws", engine: NodeCoreSingBox, protocol: "shadowsocks", settings: ss("2022-blake3-aes-128-gcm"), stream: `{"network":"ws"}`, code: CodeInboundNetworkUnsupported, param: "ws"},
	} {
		protocol := c.protocol
		if protocol == "" {
			protocol = "vless"
		}
		err := InboundCoreRefusal(&Node{DesiredProtocol: protocol, InboundSettings: c.settings, StreamSettings: c.stream, Sniffing: c.sniffing, Allocate: c.allocate}, c.engine)
		if c.code == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err == nil || err.Code != c.code || !errors.Is(err, ErrValidation) {
			t.Errorf("%s: err = %v, want %s", c.name, err, c.code)
			continue
		}
		found := c.param == ""
		for _, v := range err.Params {
			found = found || v == c.param
		}
		if !found {
			t.Errorf("%s: params %v lack %q", c.name, err.Params, c.param)
		}
	}
	if err := InboundCoreRefusal(&Node{DesiredProtocol: "vless", StreamSettings: `{`}, NodeCoreXray); err != nil {
		t.Errorf("a document that does not parse is another check's to refuse: %v", err)
	}
}

// Vision hands the connection's TLS records through, which only some transports
// give it: elsewhere the core loads the inbound and then fails every user of it.
// Checked against Xray 26.6.27 and sing-box 1.14.0.
func TestInboundCoreRefusalOfVisionByTransport(t *testing.T) {
	const vision = "xtls-rprx-vision"
	for _, c := range []struct {
		engine   NodeCoreEngine
		protocol string
		flow     string
		settings string
		network  string
		refused  bool
	}{
		{engine: NodeCoreXray, flow: vision, network: ""},
		{engine: NodeCoreXray, flow: vision, network: "tcp"},
		{engine: NodeCoreXray, flow: vision, network: "raw"},
		{engine: NodeCoreXray, flow: vision, network: "xhttp", refused: true},
		{engine: NodeCoreXray, flow: vision, network: "grpc", refused: true},
		{engine: NodeCoreXray, flow: vision, network: "ws", refused: true},
		{engine: NodeCoreXray, flow: vision, network: "httpupgrade", refused: true},
		{engine: NodeCoreXray, flow: vision, network: "xhttp", settings: `{"decryption":"none"}`, refused: true},
		// VLESS Encryption carries Vision over every transport.
		{engine: NodeCoreXray, flow: vision, network: "xhttp", settings: `{"decryption":"mlkem768x25519plus.native.600s.key"}`},
		{engine: NodeCoreXray, flow: "", network: "xhttp"},
		{engine: NodeCoreXray, protocol: "vmess", flow: vision, network: "ws"},
		{engine: NodeCoreSingBox, flow: vision, network: "tcp"},
		// sing-box hands HTTPUpgrade's TLS connection on as it is.
		{engine: NodeCoreSingBox, flow: vision, network: "httpupgrade"},
		{engine: NodeCoreSingBox, flow: vision, network: "ws", refused: true},
		{engine: NodeCoreSingBox, flow: vision, network: "grpc", refused: true},
		{engine: NodeCoreSingBox, flow: vision, network: "http", refused: true},
		{engine: NodeCoreSingBox, flow: "", network: "ws"},
	} {
		if c.protocol == "" {
			c.protocol = "vless"
		}
		n := &Node{DesiredProtocol: c.protocol, Flow: c.flow, InboundSettings: c.settings, StreamSettings: `{"network":"` + c.network + `"}`}
		got := InboundCoreRefusal(n, c.engine)
		switch {
		case !c.refused && got != nil:
			t.Errorf("%+v: refused: %v", c, got)
		case c.refused && (got == nil || got.Code != CodeInboundFlowNetwork || got.Params["network"] != c.network || got.Params["core"] == ""):
			t.Errorf("%+v: got %+v", c, got)
		}
		if alone := VisionNetworkRefusal(n, c.engine); (alone != nil) != c.refused {
			t.Errorf("%+v: alone: %+v", c, alone)
		}
	}
}
