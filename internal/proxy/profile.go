package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yungor-ai/yungor-keydock-connect/internal/connect"
	"gopkg.in/yaml.v3"
)

const profileLimit = 512 << 10
const tunDeviceName = "KeyDockTun"
const windowsTUNMTU = 1500
const proxyHealthURL = "https://www.gstatic.com/generate_204"
const proxyHealthInterval = 300

// Decode only fields that the KeyDock subscription may configure.
// Credentials are passed to the core on stdin. They never enter logs or argv.
type proxyNode struct {
	Name           string       `yaml:"name"`
	Type           string       `yaml:"type"`
	Server         string       `yaml:"server"`
	Port           int          `yaml:"port"`
	Cipher         string       `yaml:"cipher,omitempty"`
	Password       string       `yaml:"password,omitempty"`
	UDP            bool         `yaml:"udp,omitempty"`
	SNI            string       `yaml:"sni,omitempty"`
	Fingerprint    string       `yaml:"fingerprint,omitempty"`
	SkipCertVerify bool         `yaml:"skip-cert-verify,omitempty"`
	Obfs           string       `yaml:"obfs,omitempty"`
	ObfsPassword   string       `yaml:"obfs-password,omitempty"`
	Ports          string       `yaml:"ports,omitempty"`
	VLESS          vlessOptions `yaml:",inline"`
}
type vlessOptions struct {
	UUID              string         `yaml:"uuid,omitempty"`
	Flow              string         `yaml:"flow,omitempty"`
	Network           string         `yaml:"network,omitempty"`
	PacketEncoding    string         `yaml:"packet-encoding,omitempty"`
	TLS               bool           `yaml:"tls,omitempty"`
	ServerName        string         `yaml:"servername,omitempty"`
	ClientFingerprint string         `yaml:"client-fingerprint,omitempty"`
	Reality           realityOptions `yaml:"reality-opts,omitempty"`
}
type realityOptions struct {
	PublicKey string `yaml:"public-key"`
	ShortID   string `yaml:"short-id,omitempty"`
}
type proxyGroup struct {
	Name     string   `yaml:"name"`
	Type     string   `yaml:"type"`
	Proxies  []string `yaml:"proxies"`
	URL      string   `yaml:"url,omitempty"`
	Interval int      `yaml:"interval,omitempty"`
}
type routing struct {
	Proxies []proxyNode  `yaml:"proxies"`
	Groups  []proxyGroup `yaml:"proxy-groups,omitempty"`
	Rules   []string     `yaml:"rules"`
}

type tunSettings struct {
	Enable              bool      `yaml:"enable"`
	Device              string    `yaml:"device"`
	Stack               string    `yaml:"stack"`
	AutoRoute           bool      `yaml:"auto-route"`
	AutoDetectInterface bool      `yaml:"auto-detect-interface"`
	StrictRoute         bool      `yaml:"strict-route"`
	DNSMode             string    `yaml:"dns-mode"`
	DNSHijack           []string  `yaml:"dns-hijack"`
	Inet6Address        *[]string `yaml:"inet6-address,omitempty"`
	MTU                 int       `yaml:"mtu,omitempty"`
}

// Mihomo answers DNS at its TUN adapter without a separate listening socket.
type dnsSettings struct {
	Enable                      bool                `yaml:"enable"`
	IPv6                        bool                `yaml:"ipv6"`
	EnhancedMode                string              `yaml:"enhanced-mode"`
	FakeIPRange                 string              `yaml:"fake-ip-range"`
	FakeIPFilter                []string            `yaml:"fake-ip-filter"`
	NameServer                  []string            `yaml:"nameserver"`
	NameServerPolicy            map[string][]string `yaml:"nameserver-policy"`
	DefaultNameServer           []string            `yaml:"default-nameserver"`
	ProxyServerNameServer       []string            `yaml:"proxy-server-nameserver"`
	ProxyServerNameServerPolicy map[string][]string `yaml:"proxy-server-nameserver-policy"`
}

func buildTUNDNS(cfg *routing, names map[string]bool, serverURL string) *dnsSettings {
	// Mihomo interprets '&' and '=' in a DoH URL fragment even after URL
	// escaping. Only interpolate a locally assigned adapter name.
	const base = "KeyDock-DNS"
	adapter := base
	for n := 1; names[adapter]; n++ {
		adapter = base + "-" + strconv.Itoa(n)
	}
	cfg.Groups = append(cfg.Groups, dnsProxyGroup(adapter, cfg.Proxies))

	// A hostname-based relay must resolve before it can transport DNS.
	// IPv4 literal DoH endpoints also avoid bootstrapping DoH with DHCP DNS.
	bootstrap := []string{"https://223.5.5.5/dns-query", "https://223.6.6.6/dns-query"}
	local := []string{"localhost", "+.localhost", "+.local", "+.lan", "+.internal", "+.home.arpa", "+.in-addr.arpa", "+.ip6.arpa"}
	privatePolicy := strings.Join(local, ",")
	filters := local
	// The exit IPv4 check resolves the enrolled server itself. A synthetic
	// address here would always disagree with the actual exit address.
	if u, err := connect.ServerURL(serverURL); err == nil {
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if validHost(host) && net.ParseIP(host) == nil {
			filters = append(filters, host)
		}
	}
	return &dnsSettings{
		Enable: true, EnhancedMode: "fake-ip", FakeIPRange: "198.18.0.1/16", FakeIPFilter: filters,
		NameServer:        []string{"https://1.1.1.1/dns-query#" + adapter, "https://8.8.8.8/dns-query#" + adapter},
		NameServerPolicy:  map[string][]string{privatePolicy: {"system"}, "geosite:cn": bootstrap},
		DefaultNameServer: bootstrap, ProxyServerNameServer: bootstrap,
		ProxyServerNameServerPolicy: map[string][]string{privatePolicy: {"system"}},
	}
}

func dnsProxyGroup(name string, proxies []proxyNode) proxyGroup {
	group := proxyGroup{Name: name, Type: "select", Proxies: []string{proxies[0].Name}}
	var vless, hysteria2 []string
	for _, node := range proxies {
		switch node.Type {
		case "vless":
			vless = append(vless, node.Name)
		case "hysteria2":
			hysteria2 = append(hysteria2, node.Name)
		}
	}
	if len(vless) > 0 {
		group.Proxies = append(vless, hysteria2...)
		if len(group.Proxies) > 1 {
			group.Type, group.URL, group.Interval = "fallback", proxyHealthURL, proxyHealthInterval
		}
	}
	return group
}

type snifferSettings struct {
	Enable              bool                    `yaml:"enable"`
	ParsePureIP         bool                    `yaml:"parse-pure-ip"`
	OverrideDestination bool                    `yaml:"override-destination"`
	Sniff               map[string]snifferPorts `yaml:"sniff"`
}

type snifferPorts struct {
	Ports []int `yaml:"ports"`
}

func (m *Manager) subscription(ctx context.Context, raw string, tlsConfig *tls.Config) (_ []byte, resultErr error) {
	started := time.Now()
	status := 0
	var cause error
	defer func() {
		if cause == nil {
			cause = resultErr
		}
		m.logHTTPStage("proxy.subscription", time.Since(started), cause, status, http.StatusOK)
	}()
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("订阅地址必须为有效的 HTTPS 地址")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.TLSClientConfig = tlsConfig
	defer tr.CloseIdleConnections()
	c := http.Client{Transport: tr, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, errors.New("订阅地址无效")
	}
	resp, err := c.Do(req)
	if err != nil {
		cause = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接订阅服务，请检查网络后重试")
	}
	defer resp.Body.Close()
	status = resp.StatusCode
	if status != http.StatusOK {
		return nil, errors.New("订阅服务返回 HTTP " + strconv.Itoa(status))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, profileLimit+1))
	if err != nil || len(body) > profileLimit {
		cause = err
		return nil, errors.New("读取代理订阅失败或配置体积过大")
	}
	return body, nil
}

func validLabel(s string) bool {
	return len(s) > 0 && len(s) <= 256 && strings.TrimSpace(s) == s && !strings.Contains(s, ",") && strings.IndexFunc(s, unicode.IsControl) < 0
}
func validHost(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(s, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}
func validNode(n proxyNode) bool {
	if !validLabel(n.Name) || !validHost(n.Server) || n.Port < 1 || n.Port > 65535 {
		return false
	}
	if n.Type == "vless" {
		return validVLESSNode(n)
	}
	if n.Type == "hysteria2" {
		if n.Cipher != "" || n.SkipCertVerify || n.Obfs != "" || n.ObfsPassword != "" || n.Ports != "" ||
			n.Password == "" || len(n.Password) > 1024 ||
			strings.TrimSpace(n.Password) != n.Password || strings.IndexFunc(n.Password, unicode.IsControl) >= 0 ||
			(n.SNI != "" && !validHost(n.SNI)) {
			return false
		}
		if n.Fingerprint == "" {
			return true
		}
		pin, err := hex.DecodeString(strings.ReplaceAll(n.Fingerprint, ":", ""))
		return err == nil && len(pin) == sha256.Size
	}
	if n.Type != "ss" || n.Cipher != "2022-blake3-aes-128-gcm" {
		return false
	}
	keys := strings.Split(n.Password, ":")
	if len(keys) != 2 {
		return false
	}
	for _, key := range keys {
		data, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(data) != 16 {
			return false
		}
	}
	return true
}
func validVLESSNode(n proxyNode) bool {
	v := n.VLESS
	if !v.TLS || n.SkipCertVerify || !validHost(v.ServerName) || net.ParseIP(v.ServerName) != nil ||
		(v.Network != "" && v.Network != "tcp") || (v.Flow != "" && v.Flow != "xtls-rprx-vision") ||
		(v.PacketEncoding != "" && (v.PacketEncoding != "xudp" || !n.UDP)) ||
		n.Cipher != "" || n.Password != "" || n.SNI != "" || n.Fingerprint != "" ||
		n.Obfs != "" || n.ObfsPassword != "" || n.Ports != "" {
		return false
	}
	switch v.ClientFingerprint {
	case "chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq":
	default:
		return false
	}
	if len(v.UUID) != 36 || v.UUID[8] != '-' || v.UUID[13] != '-' || v.UUID[18] != '-' || v.UUID[23] != '-' {
		return false
	}
	uuid, err := hex.DecodeString(strings.ReplaceAll(v.UUID, "-", ""))
	if err != nil || len(uuid) != 16 {
		return false
	}
	publicKey, err := base64.RawURLEncoding.Strict().DecodeString(v.Reality.PublicKey)
	if err != nil || len(publicKey) != 32 || len(v.Reality.PublicKey) != base64.RawURLEncoding.EncodedLen(32) {
		return false
	}
	shortID, err := hex.DecodeString(v.Reality.ShortID)
	return err == nil && len(shortID) <= 8
}

func validRule(rule string, names map[string]bool) bool {
	p := strings.Split(rule, ",")
	for i := range p {
		p[i] = strings.TrimSpace(p[i])
		if !validLabel(p[i]) {
			return false
		}
	}
	if len(p) == 2 {
		return p[0] == "MATCH" && names[p[1]]
	}
	if len(p) < 3 || len(p) > 4 || !names[p[2]] {
		return false
	}
	if len(p) == 4 && (p[3] != "no-resolve" || p[0] != "IP-CIDR" && p[0] != "IP-CIDR6" && p[0] != "GEOIP") {
		return false
	}
	switch p[0] {
	case "DOMAIN", "DOMAIN-SUFFIX":
		return validHost(p[1])
	case "DOMAIN-KEYWORD":
		return !strings.ContainsAny(p[1], "/\\")
	case "IP-CIDR", "IP-CIDR6":
		network, err := netip.ParsePrefix(p[1])
		return err == nil && network.Addr().Is4() == (p[0] == "IP-CIDR")
	case "GEOSITE", "GEOIP":
		for _, r := range p[1] {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return false
			}
		}
		return true
	}
	return false
}
func buildProfile(body []byte, port int) ([]byte, error) {
	return buildModeProfile(body, port, ModeSystem)
}

func buildModeProfile(body []byte, port int, mode Mode) ([]byte, error) {
	return buildRoutingProfile(body, port, false, mode)
}

func buildRouting(body []byte, port int, diagnostic bool) ([]byte, error) {
	return buildRoutingProfile(body, port, diagnostic, ModeSystem)
}

func buildRoutingProfile(body []byte, port int, diagnostic bool, mode Mode) ([]byte, error) {
	return buildRoutingProfileWithTUN(body, port, diagnostic, mode, nil, "")
}

func makeTUNSettings(device string) *tunSettings {
	return &tunSettings{Enable: true, Device: device, Stack: "mips", AutoRoute: true, AutoDetectInterface: true,
		DNSMode: "disabled", DNSHijack: []string{}}
}

func buildRoutingProfileWithTUN(body []byte, port int, diagnostic bool, mode Mode, tun *tunSettings, serverURL string) ([]byte, error) {
	if mode != ModeSystem && mode != ModeLocal && mode != ModeTUN {
		return nil, errors.New("代理模式无效")
	}
	bad := errors.New("订阅不是受支持的 KeyDock 代理分流配置，请重新下载连接包")
	if len(body) > profileLimit || port < 0 || port > 65535 || port == 0 && (mode != ModeTUN || tun == nil) {
		return nil, bad
	}
	var cfg routing
	dec := yaml.NewDecoder(bytes.NewReader(body))
	if dec.Decode(&cfg) != nil || dec.Decode(new(yaml.Node)) != io.EOF || len(cfg.Proxies) == 0 || len(cfg.Proxies) > 128 || len(cfg.Groups) > 128 || len(cfg.Rules) == 0 || len(cfg.Rules) > 8192 {
		return nil, bad
	}
	names := map[string]bool{"DIRECT": true, "REJECT": true}
	for i := range cfg.Proxies {
		node := &cfg.Proxies[i]
		if !validNode(*node) || names[node.Name] {
			return nil, bad
		}
		if node.Type != "vless" {
			node.VLESS = vlessOptions{}
		}
		if node.Type == "ss" {
			node.SNI, node.Fingerprint, node.SkipCertVerify = "", "", false
			node.Obfs, node.ObfsPassword, node.Ports = "", "", ""
		}
		names[node.Name] = true
	}
	for i := range cfg.Groups {
		g := &cfg.Groups[i]
		if !validLabel(g.Name) || names[g.Name] || len(g.Proxies) == 0 {
			return nil, bad
		}
		switch g.Type {
		case "select":
			g.URL = ""
			g.Interval = 0
		case "url-test", "fallback":
			// The s-ui Auto group uses a connectivity test; never contact a URL supplied by the feed.
			g.URL = proxyHealthURL
			g.Interval = proxyHealthInterval
		default:
			return nil, bad
		}
		names[g.Name] = true
	}
	for _, g := range cfg.Groups {
		for _, name := range g.Proxies {
			if !names[name] || name == g.Name {
				return nil, bad
			}
		}
	}
	for _, rule := range cfg.Rules {
		if !validRule(rule, names) {
			return nil, bad
		}
	}
	if diagnostic {
		// Prefer the assigned VLESS REALITY endpoint, then Hysteria2.
		// A fallback could hide a failure on the node being tested.
		node := cfg.Proxies[0]
		for _, candidate := range cfg.Proxies {
			if candidate.Type == "vless" {
				node = candidate
				break
			}
			if candidate.Type == "hysteria2" && node.Type == "ss" {
				node = candidate
			}
		}
		cfg.Proxies = []proxyNode{node}
		cfg.Groups = nil
		cfg.Rules = []string{"MATCH," + node.Name}
	}
	profile := struct {
		Routing       routing          `yaml:",inline"`
		Port          int              `yaml:"mixed-port"`
		Bind          string           `yaml:"bind-address"`
		AllowLAN      bool             `yaml:"allow-lan"`
		Mode          string           `yaml:"mode"`
		Log           string           `yaml:"log-level"`
		GeoAutoUpdate bool             `yaml:"geo-auto-update"`
		IPv6          *bool            `yaml:"ipv6,omitempty"`
		DNS           *dnsSettings     `yaml:"dns,omitempty"`
		TUN           *tunSettings     `yaml:"tun,omitempty"`
		Sniffer       *snifferSettings `yaml:"sniffer,omitempty"`
	}{Routing: cfg, Port: port, Bind: "127.0.0.1", Mode: "rule", Log: "silent"}
	// The macOS system proxy uses the local mixed listener. Mihomo enables
	// IPv6 by default, while the KeyDock relay has an IPv4-only uplink.
	if mode == ModeLocal || mode == ModeTUN {
		profile.IPv6 = new(false)
	}
	if mode == ModeTUN {
		if tun == nil {
			// Windows classifies the core's TUN startup result before discarding its output.
			profile.Log = "info"
			tun = makeTUNSettings(tunDeviceName)
			// Apply the same MTU as Clash Verge Rev instead of Mihomo's 9000-byte default.
			tun.MTU = windowsTUNMTU
			// The SS relay needs IPv4 destinations. Reject IPv6 on Windows while
			// TUN is active so clients can fall back without bypassing the tunnel.
			tun.StrictRoute = true
			// Windows prefers the metric-zero TUN resolver. Native mode also
			// lets NRPT send scoped queries to a VPN's designated DNS server.
			tun.DNSMode = "native"
		}
		profile.TUN = tun
		if tun.DNSMode == "native" {
			profile.DNS = buildTUNDNS(&profile.Routing, names, serverURL)
		}
		// Use HTTP Host or TLS/QUIC SNI for domain rules without replacing the
		// resolver's destination IP, which still drives the IP rules and dial.
		profile.Sniffer = &snifferSettings{
			Enable: true, ParsePureIP: true, OverrideDestination: false,
			Sniff: map[string]snifferPorts{"HTTP": {Ports: []int{80}}, "TLS": {Ports: []int{443, 8443}}, "QUIC": {Ports: []int{443, 8443}}},
		}
	}
	return yaml.Marshal(profile)
}
