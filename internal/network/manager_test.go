package network

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `proxies:
  - {name: 成都, type: trojan, server: edge.example, port: 443, password: private-key}
  - {name: 东京, type: socks5, server: other.example, port: 1080}
`

type fakeCore struct {
	active            string
	failing           string
	checkErr, stopErr error
}

func (f *fakeCore) Check([]node) error { return f.checkErr }
func (f *fakeCore) Start(n node, scope string) error {
	f.active = n.Options["server"].(string)
	return nil
}
func (f *fakeCore) Verify() error {
	if f.active == "" || f.failing == f.active || f.failing == "all" {
		return errors.New("ProbeFailed")
	}
	return nil
}
func (f *fakeCore) Stop() error {
	if f.stopErr != nil {
		return f.stopErr
	}
	f.active = ""
	return nil
}

func manager(t *testing.T) (*Manager, *fakeCore) {
	t.Helper()
	f := new(fakeCore)
	m, err := NewManager(filepath.Join(t.TempDir(), "snapshot.json"), f)
	if err != nil {
		t.Fatal(err)
	}
	return m, f
}

func preview(t *testing.T, m *Manager, data string) string {
	t.Helper()
	p, err := m.PreviewLocal([]byte(data))
	if err != nil || p.Token == "" {
		t.Fatalf("preview failed: %+v %v", p, err)
	}
	return p.Token
}

func apply(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.Apply(preview(t, m, sample)); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineSnapshot(t *testing.T) {
	m, f := manager(t)
	if m.Status().State != "unconfigured" {
		t.Fatal(m.Status())
	}
	token := preview(t, m, sample)
	if m.Status().State != "unconfigured" {
		t.Fatal("preview committed early")
	}
	if err := m.Apply(token); err != nil {
		t.Fatal(err)
	}
	if m.Apply(token) == nil {
		t.Fatal("replayed token")
	}
	if stat, err := os.Stat(m.path); err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("unsafe snapshot mode")
	}
	m, err := NewManager(m.path, f)
	if err != nil {
		t.Fatal(err)
	}
	s := m.Status()
	if s.State != "disconnected" || len(s.Nodes) != 2 || s.CanRefresh || f.active != "" {
		t.Fatal(s)
	}
	again, err := m.PreviewLocal([]byte(sample))
	if err != nil || !again.Unchanged || again.Token != "" {
		t.Fatal("duplicate not recognized after restart")
	}
	if _, err := m.Refresh(); err == nil {
		t.Fatal("local file has no URL")
	}
}

func TestOldPreviewAndSecrets(t *testing.T) {
	m, _ := manager(t)
	old := preview(t, m, sample)
	p, err := m.preview([]byte(sample), "https://sub.example/?token=hidden-value")
	if err != nil || m.Apply(old) == nil {
		t.Fatal("old preview still valid")
	}
	if err := m.Apply(p.Token); err != nil {
		t.Fatal(err)
	}
	if !m.Status().CanRefresh {
		t.Fatal("missing refresh flag")
	}
	out, _ := json.Marshal([]any{p, m.Status()})
	for _, secret := range []string{"private-key", "hidden-value", "sub.example", "edge.example"} {
		if bytes.Contains(out, []byte(secret)) {
			t.Fatal("secret in desktop reply")
		}
	}
	token := preview(t, m, sample)
	m.pending.expires = time.Now().Add(-time.Minute)
	if m.Apply(token) == nil {
		t.Fatal("expired preview accepted")
	}
}

func TestRejectedUpdates(t *testing.T) {
	m, f := manager(t)
	apply(t, m)
	before, _ := os.ReadFile(m.path)
	f.checkErr = errors.New("CoreRejected")
	if err := m.Apply(preview(t, m, strings.ReplaceAll(sample, "成都", "new"))); err != f.checkErr {
		t.Fatal(err)
	}
	for _, data := range []string{"proxies: []", "proxies: [{type: unsupported}]", "proxies: ["} {
		p, _ := m.PreviewLocal([]byte(data))
		if p.Token != "" || m.Apply(p.Token) == nil {
			t.Fatal(data)
		}
	}
	after, _ := os.ReadFile(m.path)
	if !bytes.Equal(before, after) {
		t.Fatal("invalid update modified disk")
	}
}

func TestSwitchAndDisconnect(t *testing.T) {
	m, f := manager(t)
	apply(t, m)
	if m.Connect("unknown", "proxy") == nil || m.Connect("成都", "auto") == nil {
		t.Fatal("missing validation")
	}
	if err := m.Connect("成都", "tun"); err != nil {
		t.Fatal(err)
	}
	if s := m.Status(); s.State != "connected" || s.Scope != "tun" {
		t.Fatal(s)
	}
	f.failing = f.active
	if s := m.Status(); s.State != "limited" || s.Reason != "ProbeFailed" {
		t.Fatal(s)
	}
	if err := m.Connect("东京", "proxy"); err != nil {
		t.Fatal(err)
	}
	if s := m.Status(); s.Selected != "东京" || s.Scope != "proxy" {
		t.Fatal(s)
	}
	f.stopErr = errors.New("stop")
	if m.Disconnect() != errCleanup || m.Status().State != "failed" || m.Connect("成都", "tun") != errCleanup {
		t.Fatal("cleanup failure hidden")
	}
	f.stopErr = nil
	if m.Disconnect() != nil || m.Disconnect() != nil || f.active != "" || m.Status().State != "disconnected" {
		t.Fatal("disconnect")
	}
}

func TestFailureAndRollback(t *testing.T) {
	m, f := manager(t)
	apply(t, m)
	f.failing = "all"
	if m.Connect("成都", "tun") == nil || f.active != "" || m.Status().State != "disconnected" {
		t.Fatal("unverified connection")
	}
	f.failing = "bad.example"
	if err := m.Connect("成都", "proxy"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(m.path)
	if err := m.Apply(preview(t, m, strings.ReplaceAll(sample, "edge.example", "bad.example"))); err == nil || err.Error() != "ProbeFailed" {
		t.Fatal(err)
	}
	if f.active != "edge.example" || m.Status().State != "connected" {
		t.Fatal("rollback failed")
	}
	after, _ := os.ReadFile(m.path)
	if !bytes.Equal(before, after) {
		t.Fatal("failed candidate committed")
	}
	f.failing = "all"
	if err := m.Connect("东京", "tun"); err == nil || err.Error() != "RollbackFailed" || f.active != "" {
		t.Fatal(err)
	}
}

func TestCommitFailureRestoresConnection(t *testing.T) {
	m, f := manager(t)
	apply(t, m)
	if err := m.Connect("成都", "proxy"); err != nil {
		t.Fatal(err)
	}
	m.path = filepath.Join(t.TempDir(), "missing", "snapshot.json")
	if err := m.Apply(preview(t, m, strings.ReplaceAll(sample, "edge.example", "new.example"))); err != errStorage {
		t.Fatal(err)
	}
	if f.active != "edge.example" || m.Status().State != "connected" {
		t.Fatal("rollback failed")
	}
}
