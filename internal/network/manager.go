package network

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"
)

// The private snapshot is never returned over D-Bus.
type snapshot struct {
	Nodes   []node `json:"nodes"`
	URL     string `json:"url,omitempty"`
	Updated int64  `json:"updated"`
}

func (s snapshot) names() []string {
	out := make([]string, len(s.Nodes))
	for i, n := range s.Nodes {
		out[i] = n.Name
	}
	return out
}

func (s snapshot) find(name string) (node, bool) {
	for _, n := range s.Nodes {
		if n.Name == name {
			return n, true
		}
	}
	return node{}, false
}

type Preview struct {
	Token     string      `json:"token,omitempty"`
	Nodes     []string    `json:"nodes"`
	Skipped   []rejection `json:"skipped"`
	Unchanged bool        `json:"unchanged"`
}

type Status struct {
	State      string   `json:"state"`
	Nodes      []string `json:"nodes"`
	Selected   string   `json:"selected,omitempty"`
	Scope      string   `json:"scope,omitempty"`
	CanRefresh bool     `json:"canRefresh"`
	Updated    int64    `json:"updated,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

type core interface {
	Check([]node) error
	Start(node, string) error
	Verify() error
	Stop() error
}

type candidate struct {
	snapshot
	token   string
	expires time.Time
}

type Manager struct {
	mu              sync.Mutex
	path            string
	core            core
	current         snapshot
	pending         *candidate
	selected, scope string
	cleanup         bool
}

var errStorage = errors.New("StorageFailed")
var errCleanup = errors.New("CleanupRequired")

func NewManager(path string, c core) (*Manager, error) {
	m := &Manager{path: path, core: c}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil || json.Unmarshal(data, &m.current) != nil || len(m.current.Nodes) == 0 {
		return nil, errStorage
	}
	return m, nil
}

func randomID() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".felix-*")
	if err != nil {
		return errStorage
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errStorage
	}
	if os.Rename(f.Name(), path) != nil {
		return errStorage
	}
	return nil
}

func (m *Manager) PreviewLocal(data []byte) (Preview, error) {
	return m.preview(data, "")
}

func (m *Manager) PreviewURL(raw string) (Preview, error) {
	data, err := download(raw)
	if err != nil {
		return Preview{}, err
	}
	return m.preview(data, raw)
}

func (m *Manager) Refresh() (Preview, error) {
	m.mu.Lock()
	raw := m.current.URL
	m.mu.Unlock()
	if raw == "" {
		return Preview{}, errors.New("NoSubscriptionURL")
	}
	return m.PreviewURL(raw)
}

func (m *Manager) preview(data []byte, raw string) (Preview, error) {
	nodes, skipped, err := parse(data)
	if err != nil {
		return Preview{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pending = nil
	s := snapshot{Nodes: nodes, URL: raw}
	p := Preview{Nodes: s.names(), Skipped: skipped}
	if len(nodes) == 0 {
		return p, nil
	}
	p.Unchanged = raw == m.current.URL && reflect.DeepEqual(nodes, m.current.Nodes)
	if !p.Unchanged {
		p.Token = randomID()
		m.pending = &candidate{s, p.Token, time.Now().Add(5 * time.Minute)}
	}
	return p, nil
}

func (m *Manager) Apply(token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.pending
	if c == nil || token != c.token || time.Now().After(c.expires) {
		return errors.New("StalePreview")
	}
	m.pending = nil
	if m.cleanup {
		return errCleanup
	}
	if err := m.core.Check(c.Nodes); err != nil {
		return err
	}
	c.Updated = time.Now().Unix()
	data, err := json.Marshal(c.snapshot)
	if err != nil {
		return errStorage
	}
	commit := func() error {
		if err := writeAtomic(m.path, data, 0600); err != nil {
			return err
		}
		m.current = c.snapshot
		return nil
	}
	if m.selected == "" {
		return commit()
	}
	return m.switchTo(c.snapshot, m.selected, m.scope, commit)
}

func (m *Manager) Connect(name, scope string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if scope != "tun" && scope != "proxy" {
		return errors.New("InvalidScope")
	}
	if m.cleanup {
		return errCleanup
	}
	return m.switchTo(m.current, name, scope, func() error { return nil })
}

// Keep the last working snapshot until both a live probe and the atomic
// storage commit succeed. A failed stop leaves ownership uncertain.
func (m *Manager) switchTo(next snapshot, name, scope string, commit func() error) error {
	n, ok := next.find(name)
	if !ok {
		return errors.New("UnknownNode")
	}
	old, active := m.current.find(m.selected)
	if active {
		if err := m.stop(); err != nil {
			return err
		}
	}
	err := m.core.Start(n, scope)
	if err == nil {
		err = m.core.Verify()
	}
	if err == nil {
		err = commit()
	}
	if err == nil {
		m.selected, m.scope = name, scope
		return nil
	}
	if stopErr := m.stop(); stopErr != nil {
		return stopErr
	}
	if active {
		if m.core.Start(old, m.scope) != nil || m.core.Verify() != nil {
			if stopErr := m.stop(); stopErr != nil {
				return stopErr
			}
			m.selected, m.scope = "", ""
			return errors.New("RollbackFailed")
		}
	}
	return err
}

func (m *Manager) stop() error {
	m.cleanup = m.core.Stop() != nil
	if m.cleanup {
		return errCleanup
	}
	return nil
}

func (m *Manager) Disconnect() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.stop(); err != nil {
		return err
	}
	m.selected, m.scope = "", ""
	return nil
}

// Only probe on demand. A failed probe never promotes a running process to
// a working connection. No background subscription or speed polling.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{State: "disconnected", Nodes: m.current.names(), Selected: m.selected, Scope: m.scope,
		Updated: m.current.Updated, CanRefresh: m.current.URL != ""}
	switch {
	case m.cleanup:
		s.State, s.Reason = "failed", errCleanup.Error()
	case len(s.Nodes) == 0:
		s.State = "unconfigured"
	case m.selected != "":
		if err := m.core.Verify(); err != nil {
			s.State, s.Reason = "limited", err.Error()
		} else {
			s.State = "connected"
		}
	}
	return s
}
