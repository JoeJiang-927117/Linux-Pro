package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCopyDoesNotFollowLinks(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	doc := writeFile(t, filepath.Join(src, "file"), []byte("original"), 0600)
	writeFile(t, filepath.Join(src, "wineserver"), []byte("old"), 0600)
	if err := os.Symlink("/", filepath.Join(src, "z:")); err != nil {
		t.Fatal(err)
	}
	if err := copyPrefix(src, dst); err != nil {
		t.Fatal(err)
	}
	if dest, err := os.Readlink(filepath.Join(dst, "z:")); err != nil || dest != "/" {
		t.Fatal(dest, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "wineserver")); !os.IsNotExist(err) {
		t.Fatal("server locator copied")
	}
	writeFile(t, filepath.Join(dst, "file"), []byte("new"), 0600)
	if data, err := os.ReadFile(doc); err != nil || string(data) != "original" {
		t.Fatal("changed original")
	}
}

func TestInvalidDXVKPreservesOriginal(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	dir := m.dir(a.ID)
	windows := filepath.Join(dir, "prefix", "drive_c", "windows")
	if err := os.MkdirAll(windows, 0700); err != nil {
		t.Fatal(err)
	}
	bad := t.TempDir()
	for key := range dxvkFiles {
		target := filepath.Join(bad, key)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, target, []byte("wrong"), 0600)
	}
	if err := m.Trial(a.ID, bad); err == nil {
		t.Fatal("unverified DLL accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "alternate")); !os.IsNotExist(err) {
		t.Fatal("failed trial left alternate")
	}
	if m.SwitchGraphics(a.ID, true) == nil {
		t.Fatal("enabled untested profile")
	}
	if state, err := m.Graphics(a.ID); err != nil || state.Backend != "wine" || state.CanEnable {
		t.Fatal(state, err)
	}
	if err := m.Run(a.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDXVKTrialAndRollback(t *testing.T) {
	source := os.Getenv("FELIX_TEST_DXVK")
	if source == "" {
		t.Skip("set FELIX_TEST_DXVK to the extracted release")
	}
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	dir := m.dir(a.ID)
	live := filepath.Join(dir, "prefix")
	if err := os.MkdirAll(filepath.Join(live, "drive_c", "windows"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXIT_CODE", "1")
	if err := m.Trial(a.ID, source); err == nil {
		t.Fatal("ignored failure")
	}
	if m.SwitchGraphics(a.ID, true) == nil {
		t.Fatal("enabled failed trial")
	}
	t.Setenv("EXIT_CODE", "0")
	if err := m.Trial(a.ID, source); err != nil {
		t.Fatal(err)
	}
	if state, err := m.Graphics(a.ID); err != nil || !state.CanEnable || state.Backend != "wine" {
		t.Fatal(state, err)
	}
	if err := m.SwitchGraphics(a.ID, true); err != nil {
		t.Fatal(err)
	}
	if state, err := m.Graphics(a.ID); err != nil || !state.CanRollback || state.Backend != "dxvk" {
		t.Fatal(state, err)
	}
	if err := m.Run(a.ID); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(live, "drive_c", "windows", "system32", "dxgi.dll"), []byte("bad"), 0600)
	if m.Run(a.ID) == nil {
		t.Fatal("modified DLL accepted")
	}
	if err := m.SwitchGraphics(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Run(a.ID); err != nil {
		t.Fatal(err)
	}
	if m.SwitchGraphics(a.ID, true) == nil {
		t.Fatal("enabled corrupt backup")
	}
}
