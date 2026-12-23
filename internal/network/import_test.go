package network

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestImportAllowlist(t *testing.T) {
	data := `external-controller: 0.0.0.0:9999
allow-lan: true
rules: [MATCH,DIRECT]
script: {code: injected}
proxies:
  - {name: good, type: ss, server: edge.example, port: 443, password: demo, cipher: aes-256-gcm}
  - {name: good, type: socks5, server: other.example, port: 1080}
  - {name: bad, type: trojan, server: edge.example, port: 443, password: demo, skip-cert-verify: true}
  - {name: bad, type: socks5, server: invalid, port: 65536}
  - {name: bad, type: other, server: invalid, port: 80}
  - {name: bad, type: http, server: invalid, port: 80, dialer-proxy: DIRECT}
`
	nodes, bad, err := parse([]byte(data))
	if err != nil || len(nodes) != 1 || len(bad) != 5 {
		t.Fatal(err, bad)
	}
	for i, e := range []error{errDuplicate, errOption, errNode, errProtocol, errOption} {
		if bad[i].Index != i+2 || bad[i].Reason != e.Error() {
			t.Fatal(bad)
		}
	}
	out := config(nodes, "tun", "local-secret")
	for _, s := range []string{"0.0.0.0:9999", "injected", "other.example", "dialer-proxy", "mixed-port"} {
		if bytes.Contains(out, []byte(s)) {
			t.Fatal("untrusted option copied", s)
		}
	}
	for _, s := range []string{controller, "local-secret", "MATCH,Felix-0", tunDevice, `"allow-lan":false`} {
		if !bytes.Contains(out, []byte(s)) {
			t.Fatal("missing setting", s)
		}
	}
}

func TestRejectAmbiguousYAML(t *testing.T) {
	for _, s := range []string{"proxies: []\nproxies: []", "proxies: [", "proxies: &x [*x]", "proxies: []\n---\nproxies: []",
		"proxies: " + strings.Repeat("[", 22) + strings.Repeat("]", 22), strings.Repeat("x", maxBytes+1),
		"<html>login</html>", "proxy-providers: {}", "1234"} {
		if _, _, err := parse([]byte(s)); err == nil {
			t.Fatal("ambiguous YAML accepted")
		}
	}
}

func TestSubscriptionAddresses(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.0.4", "192.168.1.1", "169.254.169.254", "100.100.100.200", "0.0.0.0", "::1", "::ffff:127.0.0.1", "fd00::1", "fe80::1", "64:ff9b::7f00:1"} {
		if public(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !public(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	for _, raw := range []string{"http://provider.test", "file:///etc/passwd", "https://user:pass@test.test", "https://test.test:9443", "https://127.0.0.1/key", "https://[::1]/key"} {
		if _, err := download(raw); err == nil || strings.Contains(err.Error(), "/") {
			t.Fatal("accepted URL or leaked request")
		}
	}
}

func TestFetchTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/yaml":
			w.Header().Set("Content-Type", "application/yaml")
			fmt.Fprint(w, sample)
		case "/redirect":
			http.Redirect(w, r, "/yaml", 302)
		case "/login":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, sample)
		case "/oversize":
			fmt.Fprint(w, strings.Repeat("a", maxBytes+1))
		default:
			w.WriteHeader(403)
		}
	}))
	defer server.Close()
	transport := server.Client().Transport
	if data, err := fetch(server.URL+"/yaml", transport); err != nil || string(data) != sample {
		t.Fatal(err)
	}
	for _, path := range []string{"/redirect", "/login", "/oversize", "/denied?secret=hidden"} {
		if _, err := fetch(server.URL+path, transport); err == nil || (err != errLimit && err != errFetch) {
			t.Fatal("unsafe response", err)
		}
	}
}
