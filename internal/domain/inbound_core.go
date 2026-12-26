package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Codes of InboundCoreRefusal. The form refuses the same inbounds with the
// same codes (web-react coreSupport.ts).
const (
	CodeInboundProtocolUnsupported = "inbound_protocol_unsupported"
	CodeInboundNetworkUnsupported  = "inbound_network_unsupported"
	CodeInboundRealityNetwork      = "inbound_reality_network"
	CodeInboundSSMethodUnsupported = "inbound_ss_method_unsupported"
	CodeInboundAllowInsecure       = "inbound_allow_insecure"
	CodeInboundHostHeader          = "inbound_host_header"
	CodeInboundCertificateRequired = "inbound_certificate_required"
	CodeInboundOptionUnsupported   = "inbound_option_unsupported"
	CodeInboundFlowNetwork         = "inbound_flow_network"
)

type coreHeaders struct {
	Headers map[string]any `json:"headers"`
}

func (h coreHeaders) hasHost() bool {
	for name := range h.Headers {
		if strings.EqualFold(name, "host") {
			return true
		}
	}
	return false
}

// coreXHTTP: an extra stands in for everything beside it but host, path and mode.
type coreXHTTP struct {
	coreHeaders
	Extra *coreHeaders `json:"extra"`
}

type coreTransport struct {
	AcceptProxyProtocol bool `json:"acceptProxyProtocol"`
	Header              struct {
		Type string `json:"type"`
	} `json:"header"`
}

type coreStream struct {
	Network             string        `json:"network"`
	Security            string        `json:"security"`
	TCPSettings         coreTransport `json:"tcpSettings"`
	RawSettings         coreTransport `json:"rawSettings"`
	WSSettings          coreTransport `json:"wsSettings"`
	HTTPUpgradeSettings struct {
		coreTransport
		coreHeaders
	} `json:"httpupgradeSettings"`
	XHTTPSettings     *coreXHTTP `json:"xhttpSettings"`
	SplitHTTPSettings *coreXHTTP `json:"splithttpSettings"`
	GRPCSettings      struct {
		Authority string `json:"authority"`
		MultiMode bool   `json:"multiMode"`
	} `json:"grpcSettings"`
	TLSSettings struct {
		AllowInsecure    bool `json:"allowInsecure"`
		RejectUnknownSNI bool `json:"rejectUnknownSni"`
		Certificates     []struct {
			CertificateFile string `json:"certificateFile"`
			KeyFile         string `json:"keyFile"`
			Certificate     any    `json:"certificate"`
			Key             any    `json:"key"`
		} `json:"certificates"`
	} `json:"tlsSettings"`
	RealitySettings struct {
		Xver         json.Number `json:"xver"`
		MinClientVer string      `json:"minClientVer"`
		MaxClientVer string      `json:"maxClientVer"`
	} `json:"realitySettings"`
	Sockopt struct {
		AcceptProxyProtocol bool    `json:"acceptProxyProtocol"`
		TCPUserTimeout      float64 `json:"tcpUserTimeout"`
		TProxy              string  `json:"tproxy"`
	} `json:"sockopt"`
}

// InboundCoreRefusal says why the core of a Passwall Node server could not run
// a node's inbound, or nil. The node compiles every inbound of a server into
// one configuration, so a single one its core refuses keeps the whole server
// on its last good configuration: it is refused here, where the administrator
// can see why. engine is the one the configuration is compiled for.
//
// It knows the combinations the two compilers and Xray 26.6.27 refuse, not
// every malformed value; a document that does not parse passes.
func InboundCoreRefusal(n *Node, engine NodeCoreEngine) *CodedValidationError {
	core := "Xray"
	if NormalizeNodeCoreEngine(engine) == NodeCoreSingBox {
		core = "sing-box"
	}
	refuse := func(code string, params map[string]string, format string, args ...any) *CodedValidationError {
		return &CodedValidationError{Code: code, Params: params, Msg: fmt.Sprintf(format, args...)}
	}
	option := func(name string) *CodedValidationError {
		return refuse(CodeInboundOptionUnsupported, map[string]string{"option": name, "core": core}, "%s on this server does not support %s", core, name)
	}

	protocol := lowerTrim(n.DesiredProtocol)
	switch protocol {
	case "vless", "vmess", "trojan":
	case "shadowsocks":
		var settings struct {
			Method string `json:"method"`
		}
		decodeLoose(n.InboundSettings, &settings)
		// Every user has their own key, which only the AES methods of
		// Shadowsocks 2022 support, on either core.
		if settings.Method != "2022-blake3-aes-128-gcm" && settings.Method != "2022-blake3-aes-256-gcm" {
			return refuse(CodeInboundSSMethodUnsupported, map[string]string{"method": settings.Method},
				"shadowsocks method %q does not support a separate key per user: use 2022-blake3-aes-128-gcm or 2022-blake3-aes-256-gcm", settings.Method)
		}
	default:
		return refuse(CodeInboundProtocolUnsupported, map[string]string{"protocol": n.DesiredProtocol, "core": core},
			"%s on a Passwall Node server does not run %q inbounds", core, n.DesiredProtocol)
	}

	var stream coreStream
	decodeLoose(n.StreamSettings, &stream)
	network, security := lowerTrim(stream.Network), lowerTrim(stream.Security)
	badNetwork := func() *CodedValidationError {
		return refuse(CodeInboundNetworkUnsupported, map[string]string{"network": network, "core": core},
			"%s on this server does not support the %q transport", core, network)
	}
	if core == "Xray" {
		var sniffing struct {
			DestOverride any `json:"destOverride"`
		}
		decodeLoose(n.Sniffing, &sniffing)
		if name := unknownSniffer(sniffing.DestOverride); name != "" {
			return option("sniffing.destOverride " + name)
		}
		if r := xrayRefusal(stream, network, security, refuse, option, badNetwork); r != nil {
			return r
		}
	} else if r := singBoxRefusal(n, protocol, stream, network, security, refuse, option, badNetwork); r != nil {
		return r
	}
	return VisionNetworkRefusal(n, engine)
}

// VisionNetworkRefusal is the part of InboundCoreRefusal about the VLESS flow,
// on its own for a save that changes only the flow: whatever else is stored
// wrong must not stop the flow from being changed.
//
// Vision hands the connection's TLS records through, so it needs the transport
// to give it that connection. Unlike the other refusals the core loads such an
// inbound and then fails every user of it: a client with the flow cannot use
// the transport, and one without it is rejected.
func VisionNetworkRefusal(n *Node, engine NodeCoreEngine) *CodedValidationError {
	// The flow the panel provisions is this one or none (clientplan).
	if lowerTrim(n.DesiredProtocol) != "vless" || n.Flow != "xtls-rprx-vision" {
		return nil
	}
	var stream coreStream
	decodeLoose(n.StreamSettings, &stream)
	network := lowerTrim(stream.Network)
	switch network {
	case "", "raw", "tcp":
		return nil
	}
	core := "Xray"
	if NormalizeNodeCoreEngine(engine) == NodeCoreSingBox {
		// sing-box passes HTTPUpgrade's TLS connection on as it is.
		if network == "httpupgrade" {
			return nil
		}
		core = "sing-box"
	} else {
		// With VLESS Encryption Vision works on Xray's own layer, over any transport.
		var settings struct {
			Decryption string `json:"decryption"`
		}
		decodeLoose(n.InboundSettings, &settings)
		if settings.Decryption != "" && settings.Decryption != "none" {
			return nil
		}
	}
	return &CodedValidationError{
		Code: CodeInboundFlowNetwork, Params: map[string]string{"network": network, "core": core},
		Msg: fmt.Sprintf("%s does not carry the xtls-rprx-vision flow over %q: use TCP or remove the flow", core, network),
	}
}

func xrayRefusal(stream coreStream, network, security string, refuse func(string, map[string]string, string, ...any) *CodedValidationError,
	option func(string) *CodedValidationError, badNetwork func() *CodedValidationError) *CodedValidationError {
	reality := false // whether REALITY runs over it
	switch network {
	case "", "raw", "tcp", "xhttp", "splithttp", "grpc":
		reality = true
	case "ws", "websocket", "httpupgrade", "kcp", "mkcp", "hysteria":
	default:
		return badNetwork()
	}
	switch security {
	case "", "none":
	case "tls":
		if stream.TLSSettings.AllowInsecure {
			return refuse(CodeInboundAllowInsecure, map[string]string{}, "Xray no longer accepts allowInsecure in tlsSettings: turn it off")
		}
		for _, c := range stream.TLSSettings.Certificates {
			if c.CertificateFile == "" && !hasText(c.Certificate) {
				return refuse(CodeInboundCertificateRequired, map[string]string{"core": "Xray"}, "Xray does not load a key without its certificate")
			}
		}
	case "reality":
		if !reality {
			return refuse(CodeInboundRealityNetwork, map[string]string{"network": network}, "Xray does not run REALITY over %q: use TCP, XHTTP or gRPC", network)
		}
	default:
		return option("security " + security)
	}
	// Xray builds the settings of every transport present, used or not; of the
	// two names of XHTTP's, the first one there.
	xhttp, name := stream.XHTTPSettings, "xhttpSettings"
	if xhttp == nil {
		xhttp, name = stream.SplitHTTPSettings, "splithttpSettings"
	}
	for _, s := range []struct {
		name string
		has  bool
	}{
		{"httpupgradeSettings.headers", stream.HTTPUpgradeSettings.hasHost()},
		{name + ".headers", xhttp != nil && xhttp.Extra == nil && xhttp.hasHost()},
		{name + ".extra.headers", xhttp != nil && xhttp.Extra != nil && xhttp.Extra.hasHost()},
	} {
		if s.has {
			return refuse(CodeInboundHostHeader, map[string]string{"option": s.name}, "Xray does not accept a Host header in %s: use its host field", s.name)
		}
	}
	return nil
}

func singBoxRefusal(n *Node, protocol string, stream coreStream, network, security string, refuse func(string, map[string]string, string, ...any) *CodedValidationError,
	option func(string) *CodedValidationError, badNetwork func() *CodedValidationError) *CodedValidationError {
	var allocate map[string]any
	if decodeLoose(n.Allocate, &allocate); len(allocate) > 0 {
		return option("allocate")
	}
	var sniffing struct {
		Enabled      bool `json:"enabled"`
		MetadataOnly bool `json:"metadataOnly"`
		RouteOnly    bool `json:"routeOnly"`
		DestOverride any  `json:"destOverride"`
	}
	decodeLoose(n.Sniffing, &sniffing)
	if sniffing.Enabled || sniffing.MetadataOnly || sniffing.RouteOnly || hasText(sniffing.DestOverride) {
		return option("sniffing")
	}

	var transport coreTransport
	switch network {
	case "", "tcp":
		transport = stream.TCPSettings
	case "raw":
		transport = stream.RawSettings
	default:
		if protocol == "shadowsocks" {
			return badNetwork()
		}
		switch network {
		case "ws":
			transport.AcceptProxyProtocol = stream.WSSettings.AcceptProxyProtocol
		case "httpupgrade":
			transport.AcceptProxyProtocol = stream.HTTPUpgradeSettings.AcceptProxyProtocol
		case "grpc":
			if stream.GRPCSettings.Authority != "" {
				return option("authority")
			}
			if stream.GRPCSettings.MultiMode {
				return option("multiMode")
			}
		case "http", "h2":
		default:
			return badNetwork()
		}
	}
	if protocol != "shadowsocks" {
		if transport.AcceptProxyProtocol {
			return option("acceptProxyProtocol")
		}
		if header := lowerTrim(transport.Header.Type); header != "" && header != "none" {
			return option("tcpSettings.header")
		}
	}

	switch {
	case security == "" || security == "none":
		if protocol == "trojan" {
			return refuse(CodeInboundCertificateRequired, map[string]string{"core": "sing-box"}, "sing-box needs TLS with a certificate and its private key for Trojan")
		}
	case security == "tls" && protocol != "shadowsocks":
		if stream.TLSSettings.RejectUnknownSNI {
			return option("rejectUnknownSni")
		}
		complete := false
		if certs := stream.TLSSettings.Certificates; len(certs) > 0 {
			c := certs[0]
			files, inline := c.CertificateFile != "" && c.KeyFile != "", hasText(c.Certificate) && hasText(c.Key)
			complete = (files || inline) && (c.CertificateFile == "") == (c.KeyFile == "") && hasText(c.Certificate) == hasText(c.Key)
		}
		if !complete {
			return refuse(CodeInboundCertificateRequired, map[string]string{"core": "sing-box"}, "sing-box needs a certificate and its private key for a TLS inbound")
		}
	case security == "reality" && protocol == "vless":
		r := stream.RealitySettings
		if r.Xver != "" && r.Xver != "0" {
			return option("xver")
		}
		if r.MaxClientVer != "" {
			return option("maxClientVer")
		}
		if r.MinClientVer != "" && r.MinClientVer != "1.0.0" {
			return option("minClientVer")
		}
	default:
		return option("security " + security)
	}

	if stream.Sockopt.AcceptProxyProtocol {
		return option("sockopt.acceptProxyProtocol")
	}
	if stream.Sockopt.TCPUserTimeout > 0 {
		return option("sockopt.tcpUserTimeout")
	}
	if mode := strings.TrimSpace(stream.Sockopt.TProxy); mode != "" && mode != "off" {
		return option("sockopt.tproxy")
	}
	return nil
}

// unknownSniffer is the first entry of a destOverride, a list or one
// comma-separated string, that Xray does not know. It refuses to load such an
// inbound even with sniffing off.
func unknownSniffer(v any) string {
	var names []string
	switch v := v.(type) {
	case string:
		names = strings.Split(v, ",")
	case []any:
		for _, item := range v {
			if name, ok := item.(string); ok {
				names = append(names, name)
			}
		}
	}
	for _, name := range names {
		switch strings.ToLower(name) {
		case "http", "tls", "https", "ssl", "quic", "fakedns", "fakedns+others":
		default:
			return name
		}
	}
	return ""
}

func lowerTrim(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// decodeLoose fills what it can: a field of an unexpected type is left at its
// zero value, and a document that does not parse leaves everything there.
func decodeLoose(raw string, into any) { _ = json.Unmarshal([]byte(raw), into) }

// hasText reports a non-empty string, or a list holding one.
func hasText(v any) bool {
	switch v := v.(type) {
	case string:
		return v != ""
	case []any:
		for _, item := range v {
			if hasText(item) {
				return true
			}
		}
	}
	return false
}
