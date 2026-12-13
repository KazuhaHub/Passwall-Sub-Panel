package render

import "strings"

// Partial JSON shapes that mirror what 3X-UI stores in inbound.settings and
// inbound.streamSettings. We decode only the fields the renderer cares
// about; anything else passes through silently.

type xuiInboundSettings struct {
	// SS / SS-2022 — settings.method / settings.password are root-level
	// in 3X-UI's ShadowsocksSettings model.
	Method   string `json:"method"`
	Password string `json:"password"`
	Network  string `json:"network"`

	PaddingScheme         []string `json:"padding_scheme"`
	CongestionControl     string   `json:"congestion_control"`
	AuthTimeout           string   `json:"auth_timeout"`
	ZeroRTTHandshake      bool     `json:"zero_rtt_handshake"`
	Heartbeat             string   `json:"heartbeat"`
	QUICCongestionControl string   `json:"quic_congestion_control"`
}

type xuiStreamSettings struct {
	Network         string              `json:"network"`
	Security        string              `json:"security"`
	RealitySettings *xuiRealitySettings `json:"realitySettings"`
	TLSSettings     *xuiTLSSettings     `json:"tlsSettings"`
	WSSettings      *xuiWSSettings      `json:"wsSettings"`
	GRPCSettings    *xuiGRPCSettings    `json:"grpcSettings"`
	// HTTPUpgradeSettings is the HTTPUpgrade transport (path + Host).
	HTTPUpgradeSettings *xuiHTTPUpgradeSettings `json:"httpupgradeSettings"`
	// XHTTPSettings is Xray's XHTTP transport. SplitHTTPSettings is the same
	// transport under its pre-rename key (network "splithttp");
	// normalizeTransport folds it into XHTTPSettings so the builders read one.
	XHTTPSettings     *xuiXHTTPSettings `json:"xhttpSettings"`
	SplitHTTPSettings *xuiXHTTPSettings `json:"splithttpSettings"`
	// Finalmask is the xray-core extension where 3X-UI stores Hysteria 2
	// salamander obfs (under .udp[] as type=salamander). Documented in
	// frontend/src/models/inbound.js FinalMaskStreamSettings.
	FinalMask *xuiFinalMask `json:"finalmask,omitempty"`

	// cdn marks the stream of a CDN line (effectiveEndpoint sets it): the
	// builders then also carry the landing's TLS fingerprint, which the client
	// presents to the CDN.
	cdn bool
}

// cdnFingerprint is the TLS fingerprint a CDN line's client presents: the
// landing's own, and empty for every other entry (whose output is unchanged).
func (s xuiStreamSettings) cdnFingerprint() string {
	if !s.cdn || s.TLSSettings == nil {
		return ""
	}
	return s.TLSSettings.Settings.Fingerprint
}

type xuiFinalMask struct {
	TCP []xuiMaskEntry `json:"tcp"`
	UDP []xuiMaskEntry `json:"udp"`
}

type xuiMaskEntry struct {
	Type     string         `json:"type"`
	Settings map[string]any `json:"settings"`
}

type xuiRealitySettings struct {
	Show        bool     `json:"show"`
	Xver        int      `json:"xver"`
	Dest        string   `json:"dest"`
	ServerNames []string `json:"serverNames"`
	PrivateKey  string   `json:"privateKey"`
	ShortIds    []string `json:"shortIds"`
	Settings    struct {
		PublicKey   string `json:"publicKey"`
		Fingerprint string `json:"fingerprint"`
		ServerName  string `json:"serverName"`
		SpiderX     string `json:"spiderX"`
	} `json:"settings"`
}

type xuiTLSSettings struct {
	ServerName string   `json:"serverName"`
	ALPN       []string `json:"alpn"`
	// AllowInsecure mirrors 3X-UI's tlsSettings.allowInsecure — when true the
	// client must skip cert verification (self-signed / mismatched SNI). Maps
	// to skip-cert-verify (Clash), insecure (sing-box), allowInsecure (URI).
	AllowInsecure bool `json:"allowInsecure"`
	Settings      struct {
		Fingerprint string `json:"fingerprint"`
	} `json:"settings"`
}

type xuiWSSettings struct {
	Path string `json:"path"`
	// Host is Xray's own wsSettings.host, which a headers.Host overrides.
	Host    string            `json:"host"`
	Headers map[string]string `json:"headers"`
}

type xuiGRPCSettings struct {
	ServiceName string `json:"serviceName"`
	// MultiMode is Xray's multi mode (otherwise gun).
	MultiMode bool `json:"multiMode"`
	// Authority is the gRPC :authority (xray's grpcSettings.authority).
	Authority string `json:"authority"`
}

// xuiXHTTPSettings is the part of Xray's xhttpSettings a client needs to
// reach the server: path, host and mode. Everything else (padding, xmux,
// downloadSettings, ...) lives in Xray's "extra" object and is not carried:
// the admin form does not set it, and a client left on its defaults still
// connects to a server that is.
type xuiXHTTPSettings struct {
	Path string `json:"path"`
	Host string `json:"host"`
	// Mode is auto, packet-up, stream-up or stream-one; empty means auto.
	Mode string `json:"mode"`
}

type xuiHTTPUpgradeSettings struct {
	Path    string            `json:"path"`
	Host    string            `json:"host"`
	Headers map[string]string `json:"headers"`
}

// headerHost returns the Host entry of a header map, matching the key
// case-insensitively as Xray does.
func headerHost(h map[string]string) string {
	for k, v := range h {
		if strings.EqualFold(k, "host") && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// setHeaderHost removes every case variant of the Host key and, when host is
// not empty, sets a single "Host". It returns the (possibly new) map.
func setHeaderHost(h map[string]string, host string) map[string]string {
	for k := range h {
		if strings.EqualFold(k, "host") {
			delete(h, k)
		}
	}
	if host == "" {
		return h
	}
	if h == nil {
		h = map[string]string{}
	}
	h["Host"] = host
	return h
}

// host is the Host an HTTPUpgrade client sends: the host field, else the Host
// header.
func (h xuiHTTPUpgradeSettings) host() string {
	if strings.TrimSpace(h.Host) != "" {
		return strings.TrimSpace(h.Host)
	}
	return headerHost(h.Headers)
}

// normalizeTransport folds the legacy splithttp name into xhttp, and gives an
// xhttp stream settings to read even when the inbound stored none (Xray then
// serves path "/"), so a line's Host override always has somewhere to land.
func (s *xuiStreamSettings) normalizeTransport() {
	if s.Network == "splithttp" {
		s.Network = "xhttp"
		if s.XHTTPSettings == nil {
			s.XHTTPSettings = s.SplitHTTPSettings
		}
	}
	if s.Network == "xhttp" {
		if s.XHTTPSettings == nil {
			s.XHTTPSettings = &xuiXHTTPSettings{}
		}
		s.XHTTPSettings.Host = strings.TrimSpace(s.XHTTPSettings.Host)
	}
}

// usesXHTTP reports whether the stream runs over XHTTP, under either name.
func (s xuiStreamSettings) usesXHTTP() bool {
	return s.Network == "xhttp" || s.Network == "splithttp"
}

// normalizeHosts settles the Host of each transport the way Xray does: the
// host field wins and the (deprecated) Host header is only the fallback. The
// result is a single "Host" header, which the builders read.
func (s *xuiStreamSettings) normalizeHosts() {
	if w := s.WSSettings; w != nil {
		host := strings.TrimSpace(w.Host)
		if host == "" {
			host = headerHost(w.Headers)
		}
		w.Headers = setHeaderHost(w.Headers, host)
	}
}
