package proxy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// s-ui's actual group layout is Proxy -> [Auto, device] and Auto -> [device].
// All credentials in this fixture are synthetic, with a documentation-only IP.
const fixture = `proxies:
  - name: test-node
    type: ss
    server: 192.0.2.1
    port: 24443
    cipher: 2022-blake3-aes-128-gcm
    password: "AAAAAAAAAAAAAAAAAAAAAA==:AQEBAQEBAQEBAQEBAQEBAQ=="
    udp: true
proxy-groups:
  - {name: Proxy, type: select, proxies: [Auto, test-node]}
  - {name: Auto, type: url-test, proxies: [test-node], url: "https://untrusted.invalid", interval: 1}
rules:
  - DOMAIN,blocked.example,REJECT
  - IP-CIDR,10.0.0.0/8,DIRECT,no-resolve
  - IP-CIDR6,fc00::/7,DIRECT,no-resolve
  - GEOSITE,cn,DIRECT
  - GEOIP,CN,DIRECT
  - MATCH,Proxy
`

func TestProfilePreservesSplitAndStripsRuntimeSettings(t *testing.T) {
	source := fixture + `external-controller: 0.0.0.0:9999
listeners: [{type: mixed, port: 8888}]
tun: {enable: true}
script: {code: example}
allow-lan: true
geox-url: {geoip: "https://untrusted.invalid/"}
`
	raw, err := buildProfile([]byte(source), 23456)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["mode"] != "rule" || cfg["allow-lan"] != false || cfg["bind-address"] != "127.0.0.1" || cfg["mixed-port"] != 23456 {
		t.Fatal("incorrect listener or mode")
	}
	for _, key := range []string{"external-controller", "tun", "listeners", "script", "geox-url"} {
		if _, found := cfg[key]; found {
			t.Fatal(key)
		}
	}
	if bytes.Contains(raw, []byte("untrusted.invalid")) {
		t.Fatal("unexpected network target")
	}
	var before, after routing
	yaml.Unmarshal([]byte(fixture), &before)
	yaml.Unmarshal(raw, &after)
	if strings.Join(after.Rules, "\n") != strings.Join(before.Rules, "\n") || after.Proxies[0] != before.Proxies[0] || !strings.Contains(string(raw), "Auto") {
		t.Fatal("rules, groups or credentials changed")
	}
}
func TestRejectsInvalidFeedWithoutLeakingContents(t *testing.T) {
	for _, bad := range []string{
		strings.ReplaceAll(fixture, "MATCH,Proxy", "MATCH,unavailable"),
		strings.ReplaceAll(fixture, "GEOSITE,cn,DIRECT", "RULE-SET,external,DIRECT"),
		strings.ReplaceAll(fixture, "AAAAAAAAAAAAAAAAAAAAAA==", "bad-private-key"),
		fixture + "---\nrules: []\n",
		strings.ReplaceAll(fixture, "type: ss", "type: vmess"),
		"proxies: [",
	} {
		_, err := buildProfile([]byte(bad), 11111)
		if err == nil || strings.Contains(err.Error(), "private-key") {
			t.Fatal("invalid subscription was accepted or logged")
		}
	}
}

const hysteria2FixtureNode = `  - name: hy2-node
    type: hysteria2
    server: 192.0.2.1
    port: 24444
    password: test-hysteria2-credential
    sni: keydock-hy2.test
    fingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    skip-cert-verify: false
    dialer-proxy: untrusted.invalid
`

const vlessFixtureUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"
const vlessFixturePublicKey = "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA"
const vlessFixtureNode = `  - name: reality-node
    type: vless
    server: 192.0.2.1
    port: 24446
    uuid: ` + vlessFixtureUUID + `
    flow: xtls-rprx-vision
    tls: true
    servername: www.example.com
    client-fingerprint: chrome
    reality-opts:
      public-key: ` + vlessFixturePublicKey + `
      short-id: "0123456789abcdef"
    udp: true
    packet-encoding: xudp
`

const vlessFixture = "proxies:\n" + vlessFixtureNode + "rules: [\"MATCH,reality-node\"]\n"
const vlessMixedFixture = "proxies:\n" + hysteria2FixtureNode + vlessFixtureNode + `proxy-groups:
  - {name: Proxy, type: select, proxies: [Auto, hy2-node, reality-node]}
  - {name: Auto, type: url-test, proxies: [hy2-node, reality-node], url: "https://untrusted.invalid"}
rules: ["MATCH,Proxy"]
`

func TestVLESSRealityProfile(t *testing.T) {
	source := strings.Replace(vlessMixedFixture, "      short-id:", "      private-key: untrusted.invalid\n      short-id:", 1)
	source = strings.Replace(source, "    udp: true", "    dialer-proxy: untrusted.invalid\n    udp: true", 1)
	encoded, err := buildModeProfile([]byte(source), 23456, ModeTUN)
	if err != nil {
		t.Fatal(err)
	}
	var cfg routing
	if err := yaml.Unmarshal(encoded, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Proxies) != 2 || cfg.Proxies[0].Type != "hysteria2" || cfg.Proxies[1].Type != "vless" {
		t.Fatal("assigned protocols or subscription order changed")
	}
	node := cfg.Proxies[1]
	want := vlessOptions{
		UUID: vlessFixtureUUID, Flow: "xtls-rprx-vision", PacketEncoding: "xudp", TLS: true,
		ServerName: "www.example.com", ClientFingerprint: "chrome",
		Reality: realityOptions{PublicKey: vlessFixturePublicKey, ShortID: "0123456789abcdef"},
	}
	if node.VLESS != want || !node.UDP || bytes.Contains(encoded, []byte("untrusted.invalid")) {
		t.Fatal("REALITY subscription settings changed or untrusted fields survived")
	}
	if len(cfg.Groups) != 3 || !slices.Equal(cfg.Groups[1].Proxies, []string{"hy2-node", "reality-node"}) ||
		cfg.Groups[2].Type != "fallback" || !slices.Equal(cfg.Groups[2].Proxies, []string{"reality-node", "hy2-node"}) {
		t.Fatal("subscription routing changed or TUN DNS could not fall back between the assigned protocols")
	}
}

func TestVLESSRealityRejectsInvalidSettings(t *testing.T) {
	for _, pair := range [][2]string{
		{"tls: true", "tls: false"},
		{"tls: true", "tls: true\n    skip-cert-verify: true"},
		{"tls: true", "tls: true\n    network: ws"},
		{vlessFixtureUUID, "invalid-uuid"},
		{"flow: xtls-rprx-vision", "flow: xtls-rprx-vision-udp443"},
		{"servername: www.example.com", "servername: https://www.example.com"},
		{"client-fingerprint: chrome", "client-fingerprint: none"},
		{"packet-encoding: xudp", "packet-encoding: packetaddr"},
		{vlessFixturePublicKey, "too-short"},
		{"0123456789abcdef", "0xz"},
		{"0123456789abcdef", "0123456789abcdef00"},
	} {
		source := strings.Replace(vlessFixture, pair[0], pair[1], 1)
		if _, err := buildProfile([]byte(source), 23456); err == nil || strings.Contains(err.Error(), vlessFixtureUUID) {
			t.Fatal("invalid VLESS REALITY settings accepted or leaked")
		}
	}
}

func TestProfilePreservesHysteria2AndMixedRouting(t *testing.T) {
	hysteria2 := "proxies:\n" + hysteria2FixtureNode + "rules: [\"MATCH,hy2-node\"]\n"
	mixed := strings.Replace(fixture, "proxy-groups:\n", hysteria2FixtureNode+"proxy-groups:\n", 1)
	mixed = strings.Replace(mixed, "[Auto, test-node]", "[Auto, test-node, hy2-node]", 1)
	for _, tc := range []struct {
		name   string
		source string
		count  int
	}{
		{name: "Hysteria2", source: hysteria2, count: 1},
		{name: "mixed", source: mixed, count: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := buildProfile([]byte(tc.source), 23456)
			if err != nil {
				t.Fatal(err)
			}
			var result routing
			if err := yaml.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Proxies) != tc.count {
				t.Fatal("incorrect proxy count")
			}
			node := result.Proxies[tc.count-1]
			if node.Type != "hysteria2" || node.SNI != "keydock-hy2.test" ||
				node.Fingerprint != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" ||
				node.Password != "test-hysteria2-credential" || node.SkipCertVerify {
				t.Fatal("Hysteria2 connection or TLS settings changed")
			}
			if tc.count == 2 && (result.Proxies[0].Type != "ss" || len(result.Groups) == 0 ||
				!slices.Contains(result.Groups[0].Proxies, "hy2-node")) {
				t.Fatal("mixed proxy or group was lost")
			}
			if bytes.Contains(raw, []byte("untrusted.invalid")) {
				t.Fatal("untrusted Hysteria2 dialer survived profile filtering")
			}
		})
	}
}

func TestDiagnosticPrefersNewAssignedProtocolWithoutFallback(t *testing.T) {
	hysteria2 := "proxies:\n" + hysteria2FixtureNode + "rules: [\"MATCH,DIRECT\"]\n"
	second := strings.Replace(hysteria2FixtureNode, "name: hy2-node", "name: other-hy2", 1)
	mixed := strings.Replace(fixture, "proxy-groups:\n", hysteria2FixtureNode+second+"proxy-groups:\n", 1)
	for _, tc := range []struct {
		name, source, node, kind string
	}{
		{name: "Shadowsocks only", source: fixture, node: "test-node", kind: "ss"},
		{name: "Hysteria2 only", source: hysteria2, node: "hy2-node", kind: "hysteria2"},
		{name: "Shadowsocks listed first", source: mixed, node: "hy2-node", kind: "hysteria2"},
		{name: "VLESS REALITY only", source: vlessFixture, node: "reality-node", kind: "vless"},
		{name: "Hysteria2 listed first", source: vlessMixedFixture, node: "reality-node", kind: "vless"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diagnostic, err := buildRoutingProfile([]byte(tc.source), 23456, true, ModeLocal)
			if err != nil {
				t.Fatal(err)
			}
			var result routing
			if err := yaml.Unmarshal(diagnostic, &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Proxies) != 1 || result.Proxies[0].Name != tc.node || result.Proxies[0].Type != tc.kind ||
				len(result.Groups) != 0 || !slices.Equal(result.Rules, []string{"MATCH," + tc.node}) {
				t.Fatal("diagnostic did not use only the expected assigned node")
			}
		})
	}
}

func TestHysteria2TLSValidation(t *testing.T) {
	base := "proxies:\n" + hysteria2FixtureNode + "rules: [\"MATCH,hy2-node\"]\n"
	for _, pair := range [][2]string{
		{"skip-cert-verify: false", "skip-cert-verify: true"},
		{"skip-cert-verify: false", "skip-cert-verify: false\n    obfs: salamander"},
		{"skip-cert-verify: false", "skip-cert-verify: false\n    obfs-password: test-obfs-secret"},
		{"skip-cert-verify: false", "skip-cert-verify: false\n    ports: 24444,24445"},
		{"sni: keydock-hy2.test", "sni: https://keydock-hy2.test"},
		{"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "1234"},
		{"password: test-hysteria2-credential", "password: \"\""},
		{"password: test-hysteria2-credential", "password: \"\\ninvalid\""},
	} {
		raw := strings.Replace(base, pair[0], pair[1], 1)
		_, err := buildProfile([]byte(raw), 23456)
		if err == nil || strings.Contains(err.Error(), "test-hysteria2-credential") {
			t.Fatal("invalid Hysteria2 settings accepted or leaked")
		}
	}
	noPin := strings.Replace(base, "    fingerprint: \"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\"\n", "", 1)
	if _, err := buildProfile([]byte(noPin), 23456); err != nil {
		t.Fatalf("Hysteria2 using CA verification was rejected: %v", err)
	}
}

func TestMacMixedListenerUsesIPv4(t *testing.T) {
	raw, err := buildModeProfile([]byte(fixture+"ipv6: true\n"), 17890, ModeLocal)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["ipv6"] != false {
		t.Fatal("the macOS mixed listener must explicitly disable core IPv6")
	}
}

func TestTUNProfilePreservesRoutingAndUsesTrustedRuntimeSettings(t *testing.T) {
	source := []byte(fixture + `tun: {enable: false, device: "untrusted-device", strict-route: false, dns-hijack: ["any:53"], mtu: 9000}
dns: {enable: true, nameserver: ["https://untrusted.invalid/dns-query"]}
sniffer: {enable: false, override-destination: true}
ipv6: true
interface-name: untrusted-interface
external-controller: 0.0.0.0:9999
allow-lan: true
`)
	baseline, err := buildModeProfile(source, 23456, ModeSystem)
	if err != nil {
		t.Fatal(err)
	}
	tunnel, err := buildModeProfile(source, 23456, ModeTUN)
	if err != nil {
		t.Fatal(err)
	}
	var system, tun map[string]any
	if err := yaml.Unmarshal(baseline, &system); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(tunnel, &tun); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"interface-name", "external-controller"} {
		if _, found := tun[key]; found {
			t.Fatalf("feed runtime setting %q survived sanitization", key)
		}
	}
	if tun["ipv6"] != false {
		t.Fatal("Windows TUN must explicitly disable IPv6 because Mihomo defaults to enabled")
	}
	wantTUN := map[string]any{
		"enable": true, "device": "KeyDockTun", "stack": "mips", "auto-route": true,
		"auto-detect-interface": true, "strict-route": true, "dns-mode": "native", "dns-hijack": []any{}, "mtu": 1500,
	}
	if !reflect.DeepEqual(tun["tun"], wantTUN) {
		t.Fatalf("unexpected TUN settings: %v", tun["tun"])
	}
	wantSniffer := map[string]any{
		"enable": true, "parse-pure-ip": true, "override-destination": false,
		"sniff": map[string]any{
			"HTTP": map[string]any{"ports": []any{80}},
			"TLS":  map[string]any{"ports": []any{443, 8443}},
			"QUIC": map[string]any{"ports": []any{443, 8443}},
		},
	}
	if !reflect.DeepEqual(tun["sniffer"], wantSniffer) {
		t.Fatalf("unexpected domain sniffing settings: %v", tun["sniffer"])
	}
	if tun["log-level"] != "info" || system["log-level"] != "silent" {
		t.Fatal("only Windows TUN should emit its startup result")
	}
	delete(tun, "log-level")
	delete(system, "log-level")
	delete(tun, "tun")
	delete(tun, "sniffer")
	delete(tun, "ipv6")
	if tun["dns"] == nil || system["dns"] != nil {
		t.Fatal("only TUN should manage Windows DNS")
	}
	delete(tun, "dns")
	groups, ok := tun["proxy-groups"].([]any)
	if !ok || len(groups) == 0 {
		t.Fatal("missing TUN proxy groups")
	}
	// TUN appends one local group for DNS. Every subscription group must survive.
	tun["proxy-groups"] = groups[:len(groups)-1]
	if !reflect.DeepEqual(tun, system) {
		t.Fatal("TUN changed subscription routing or exposed the loopback listener")
	}
	if _, err := buildModeProfile([]byte(fixture), 23456, Mode("other")); err == nil {
		t.Fatal("unknown proxy mode accepted")
	}
}

func TestPriorSettingsOwnership(t *testing.T) {
	j := ownership{Prior: settings{Flags: 9, Server: "example:1234", Bypass: "old"}, Owned: settings{Flags: 3, Server: "127.0.0.1:32768", Bypass: "<local>"}}
	restored, ok := j.restore(j.Owned)
	if !ok || restored != j.Prior {
		t.Fatal("previous settings were lost")
	}
	external := settings{Flags: 3, Server: "example:8080", Bypass: "new"}
	if got, changed := j.restore(external); changed || got != external {
		t.Fatal("replaced someone else's endpoint")
	}
	modified := j.Owned
	modified.Bypass = "corporate"
	modified.Flags = 1
	got, ok := j.restore(modified)
	if !ok || got.Server != j.Prior.Server || got.Bypass != "corporate" || got.Flags != 1 {
		t.Fatal("external overrides were lost")
	}
}
func TestRealCoreAcceptsFilteredKeyDockConfig(t *testing.T) {
	core := os.Getenv("KEYDOCK_PROFILE_CORE")
	if core == "" {
		t.Skip("set KEYDOCK_PROFILE_CORE and KEYDOCK_GEO_DIR for standalone core validation")
	}
	dir := t.TempDir()
	for _, name := range []string{"GeoSite.dat", "geoip.metadb"} {
		data, err := os.ReadFile(filepath.Join(os.Getenv("KEYDOCK_GEO_DIR"), name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, source string
		mode         Mode
	}{
		{name: "system", source: fixture, mode: ModeSystem},
		{name: "tun", source: fixture, mode: ModeTUN},
		{name: "vless-reality", source: vlessFixture, mode: ModeSystem},
		{name: "vless-reality-and-hysteria2-tun", source: vlessMixedFixture, mode: ModeTUN},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := buildModeProfile([]byte(tc.source), 29901, tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(core, "-t", "-d", dir, "-f", "-")
			cmd.Stdin = bytes.NewReader(raw)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("synthetic config rejected: %v %s", err, output)
			}
		})
	}
}

func TestDiagnosticProfileForcesOnlyDeviceNode(t *testing.T) {
	source := strings.ReplaceAll(fixture, "MATCH,Proxy", "MATCH,DIRECT")
	encoded, err := buildRouting([]byte(source), 12345, true)
	if err != nil {
		t.Fatal(err)
	}
	var cfg routing
	if yaml.Unmarshal(encoded, &cfg) != nil || len(cfg.Proxies) != 1 || len(cfg.Groups) != 0 || len(cfg.Rules) != 1 || cfg.Rules[0] != "MATCH,test-node" {
		t.Fatal("diagnosis can bypass the device node or trigger an unrelated test URL")
	}
	if _, err = buildRouting([]byte(strings.ReplaceAll(source, "DOMAIN,blocked.example,REJECT", "RULE-SET,example,REJECT")), 12345, true); err == nil {
		t.Fatal("invalid subscription accepted as healthy")
	}
}

func TestWindowsTUNDNSUsesOnlyTrustedIPv4Upstreams(t *testing.T) {
	// Labels are valid subscription data but unsafe to embed in a DoH fragment.
	const node = "name&key=value"
	src := strings.ReplaceAll(fixture, "test-node", node)
	src = strings.ReplaceAll(src, "Auto", "KeyDock-DNS")
	src += "dns: {listen: '0.0.0.0:53', ipv6: true, nameserver: ['https://untrusted.invalid/dns-query']}\n"
	raw, err := buildModeProfile([]byte(src), 23456, ModeTUN)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		routing `yaml:",inline"`
		DNS     dnsSettings `yaml:"dns"`
	}
	if err = yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	dns := cfg.DNS
	if !dns.Enable || dns.IPv6 || dns.EnhancedMode != "fake-ip" || dns.FakeIPRange != "198.18.0.1/16" ||
		bytes.Contains(raw, []byte("untrusted.invalid")) || bytes.Contains(raw, []byte("listen:")) {
		t.Fatal("Windows TUN DNS must use the owned IPv4 configuration")
	}
	alias := cfg.Groups[len(cfg.Groups)-1]
	if alias.Name != "KeyDock-DNS-1" || alias.Type != "select" || !reflect.DeepEqual(alias.Proxies, []string{node}) ||
		!reflect.DeepEqual(dns.NameServer, []string{"https://1.1.1.1/dns-query#" + alias.Name, "https://8.8.8.8/dns-query#" + alias.Name}) {
		t.Fatal("public DNS must dial through a validated device without interpreting its label as URL options")
	}
	if len(dns.ProxyServerNameServer) == 0 || !reflect.DeepEqual(dns.ProxyServerNameServer, dns.DefaultNameServer) {
		t.Fatal("relay bootstrap must work before the relay is connected")
	}
}

func TestWindowsTUNDNSReturnsRealIPOnlyForEnrolledServer(t *testing.T) {
	const backend = "keydock.example.com"
	const feed = fixture + "dns: {fake-ip-filter: ['+.example.com']}\n"
	profileFilters := func(serverURL string) []string {
		t.Helper()
		raw, err := buildRoutingProfileWithTUN([]byte(feed), 23456, false, ModeTUN, nil, serverURL)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			DNS dnsSettings `yaml:"dns"`
		}
		if err = yaml.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		return cfg.DNS.FakeIPFilter
	}
	defaults := profileFilters("")
	if slices.Contains(defaults, "+.example.com") || slices.Contains(defaults, backend) {
		t.Fatal("the subscription must not choose DNS exceptions")
	}
	for _, tc := range []struct {
		server string
		want   []string
	}{
		{"https://KeyDock.Example.com.:8443/base", append(slices.Clone(defaults), backend)},
		{"https://192.0.2.11", defaults},
		{"https://[2001:db8::11]", defaults},
		{"https://*.example.com", defaults},
		{"https://user@keydock.example.com", defaults},
	} {
		if got := profileFilters(tc.server); !slices.Equal(got, tc.want) {
			t.Errorf("unexpected DNS exceptions for %q: %v", tc.server, got)
		}
	}
}
