package network

import (
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise real Mihomo on loopback only. The upstream CONNECT server maps the
// test name to a local TLS origin. No public proxy or real account is involved.
func TestMihomo(t *testing.T) {
	bin := os.Getenv("MIHOMO_BIN")
	if bin == "" {
		t.Skip("set MIHOMO_BIN to an absolute executable path")
	}
	var status atomic.Int32
	status.Store(204)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/probe" {
			t.Errorf("unexpected request: %v", r.URL)
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer origin.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "test.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", ca)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "example.com:443" {
			t.Errorf("unexpected CONNECT %s %s", r.Method, r.Host)
			w.WriteHeader(403)
			return
		}
		remote, err := net.Dial("tcp", origin.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		defer remote.Close()
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		requests.Add(1)
		io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go io.Copy(remote, client)
		io.Copy(client, remote)
	}))
	defer upstream.Close()

	data := fmt.Sprintf("proxies: [{name: local, type: http, server: 127.0.0.1, port: %d}]", upstream.Listener.Addr().(*net.TCPAddr).Port)
	nodes, _, err := parse([]byte(data))
	if err != nil || len(nodes) != 1 {
		t.Fatal(err)
	}
	extra, skipped, err := parse([]byte(`proxies:
  - {name: ss, type: ss, server: edge.example, port: 443, password: test, cipher: aes-256-gcm}
  - {name: trojan, type: trojan, server: edge.example, port: 443, password: test}
  - {name: socks, type: socks5, server: edge.example, port: 1080}
  - {name: vless, type: vless, server: edge.example, port: 443, uuid: 00000000-0000-4000-8000-000000000001, tls: true}
  - {name: vmess, type: vmess, server: edge.example, port: 443, uuid: 00000000-0000-4000-8000-000000000002, tls: true, alterId: 0, cipher: auto}
`))
	if err != nil || len(extra) != 5 {
		t.Fatalf("protocol support: %v %v", err, skipped)
	}
	c := &Mihomo{probe: "https://example.com/probe", scope: "proxy", secret: randomID()}
	for _, scope := range []string{"proxy", "tun"} {
		if err := checkConfig(bin, config(append(nodes, extra...), scope, c.secret)); err != nil {
			t.Fatalf("%s: %v", scope, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), config(nodes, "proxy", c.secret), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-d", dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	for i := 0; i < 60 && !c.ready(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if !c.ready() {
		t.Fatal("controller unavailable")
	}
	wrong := *c
	wrong.secret = "wrong"
	if wrong.ready() {
		t.Fatal("controller accepted wrong secret")
	}
	if err := c.Verify(); err != nil {
		t.Fatalf("positive probe: %v, upstream requests=%d", err, requests.Load())
	}
	status.Store(200)
	if err := c.Verify(); err == nil || err.Error() != "ProbeFailed" {
		t.Fatalf("wrong status accepted: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("expected two proxied requests, got %d", requests.Load())
	}
	t.Log("Mihomo verified both configs, rejected wrong secret and forwarded both HTTPS probes to the test node")
}

func TestMissingProbe(t *testing.T) {
	c, err := NewMihomo("")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Start(node{}, "proxy"); err == nil || !strings.Contains(err.Error(), "ProbeNotConfigured") {
		t.Fatal(err)
	}
}
