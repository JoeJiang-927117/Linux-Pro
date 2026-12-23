package bridge

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testUI struct {
	cancel   bool
	onChoose func(string) (string, error)
}

func (ui testUI) Confirm(Image, string, bool) error {
	if ui.cancel {
		return errors.New("cancel")
	}
	return nil
}
func (ui testUI) ChooseMain(path string) (string, error) { return ui.onChoose(path) }

func harness(t *testing.T) (Manager, string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("launcher requires an unprivileged user")
	}
	dir := t.TempDir()
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	server := writeFile(t, filepath.Join(dir, "wineserver"), []byte(`#!/bin/sh
test "$1" = -w && test "$#" = 1
`), 0700)
	wine := writeFile(t, filepath.Join(dir, "wine"), []byte(`#!/bin/sh
set -eu
test "$#" = 1
printf "%s\n%s\n%s\n" "$WINEPREFIX" "$PWD" "$1" >> "$TRACE"
printf "%s\r\n" "${MARKER-}"
exit "${EXIT_CODE-0}"
`), 0700)
	path := writeFile(t, filepath.Join(dir, "一个 应用 (1);$HOME.exe"), example(0x14c), 0600)
	return Manager{Base: filepath.Join(dir, "store"), Runtime: Runtime{Wine: wine, Server: server, Host: "amd64", Display: "none"}}, path
}

func TestCancelNoSideEffects(t *testing.T) {
	m, path := harness(t)
	if _, err := m.Open(path, false, testUI{cancel: true}); err == nil {
		t.Fatal("expected cancellation")
	}
	if _, err := m.Apps(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{m.Base, os.Getenv("TRACE")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("created", p)
		}
	}
}

func TestPortableReplay(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(a.ID); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(os.Getenv("TRACE"))
	expected := filepath.Join(m.dir(a.ID), "prefix") + "\n" + filepath.Dir(path) + "\n" + path + "\n"
	if err != nil || string(b) != expected+expected {
		t.Fatalf("unexpected args: %q", b)
	}
	if state, err := m.Status(a.ID); err != nil || state.State != "idle" {
		t.Fatal(state, err)
	}
	writeFile(t, path, example(0x8664), 0600)
	if m.Run(a.ID) == nil {
		t.Fatal("ran changed file")
	}
	if m.Run("../other") == nil {
		t.Fatal("accepted unsafe ID")
	}
}

func TestInstallAndReuse(t *testing.T) {
	m, path := harness(t)
	ui := testUI{onChoose: func(drive string) (string, error) {
		if err := os.MkdirAll(drive, 0700); err != nil {
			t.Fatal(err)
		}
		return writeFile(t, filepath.Join(drive, "主程序.exe"), example(0x8664), 0600), nil
	}}
	a, err := m.Open(path, true, ui)
	if err != nil || !a.Installed || a.Machine != "x64" || a.Entry != "主程序.exe" {
		t.Fatal(a, err)
	}
	if _, err := m.Open(path, true, ui); err == nil {
		t.Fatal("reinstalled without consent")
	}
	if err := m.Run(a.ID); err != nil {
		t.Fatal(err)
	}
	apps, err := m.Apps()
	if err != nil || len(apps) != 1 || apps[0] != a {
		t.Fatal(apps, err)
	}
	trace, _ := os.ReadFile(os.Getenv("TRACE"))
	if strings.Count(string(trace), filepath.Join(m.dir(a.ID), "prefix")+"\n") != 2 {
		t.Fatal("different prefixes")
	}
}

func TestInstalledBoundary(t *testing.T) {
	drive := t.TempDir()
	outside := writeFile(t, filepath.Join(t.TempDir(), "other.exe"), example(0x14c), 0600)
	link := filepath.Join(drive, "link.exe")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	uninstaller := writeFile(t, filepath.Join(drive, "unins000.exe"), example(0x14c), 0600)
	for _, path := range []string{link, outside, uninstaller} {
		if _, _, err := installedEntry(drive, path); err == nil {
			t.Fatal("accepted invalid entry", path)
		}
	}
}

func TestConcurrentSessionAndUnknownOwner(t *testing.T) {
	m, _ := harness(t)
	id := strings.Repeat("a", 32)
	err := m.Runtime.session(m.dir(id), func(prefix string) error {
		if state, err := m.Status(id); err != nil || state.State != "busy" {
			t.Fatal(state, err)
		}
		if m.Runtime.session(m.dir(id), func(string) error { return nil }) == nil {
			t.Fatal("second launch allowed")
		}
		if err := save(m.dir(id), "session.json", sessionOwner{PID: os.Getpid(), Start: 1}); err != nil {
			t.Fatal(err)
		}
		if state, err := m.Status(id); err != nil || state.State != "unknown" {
			t.Fatal(state, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := save(m.dir(id), "session.json", sessionOwner{PID: 1, Start: 1}); err != nil {
		t.Fatal(err)
	}
	if state, err := m.Status(id); err != nil || state.State != "unknown" {
		t.Fatal(state, err)
	}
}

func TestProbeRequiresExitAndWholeLine(t *testing.T) {
	m, path := harness(t)
	for _, tc := range []struct {
		marker, code string
		pass         bool
	}{
		{"FELIX-BRIDGE-x86", "0", true}, {"FELIX-BRIDGE-x86", "1", false},
		{"FELIX-BRIDGE-x86!", "0", false}, {"", "0", false},
	} {
		t.Setenv("MARKER", tc.marker)
		t.Setenv("EXIT_CODE", tc.code)
		r := m.Probe(path, "x86")
		if r.Passed != tc.pass || r.ExitCode == nil {
			t.Fatal(r)
		}
	}
}

func TestCheckZip(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{csvName, csvData, true}, {"wrong.csv", csvData, false}, {csvName, "wrong", false},
	} {
		f, err := os.CreateTemp(t.TempDir(), "*.zip")
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		w, err := z.Create(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(tc.data)); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := checkArchive(f.Name()); (err == nil) != tc.ok {
			t.Fatal(tc, err)
		}
	}
}

func TestRelinkPreservesPrefix(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(t.TempDir(), "移动后.exe")
	if err := os.Rename(path, next); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Relink(a.ID, next, testUI{cancel: true}); err == nil {
		t.Fatal("ignored cancellation")
	}
	if old, err := m.load(a.ID); err != nil || old != a {
		t.Fatal(old, err)
	}
	b, err := m.Relink(a.ID, next, testUI{})
	if err != nil || b.Entry != next || b.ID != a.ID {
		t.Fatal(b, err)
	}
	if err := m.Run(b.ID); err != nil {
		t.Fatal(err)
	}
	trace, _ := os.ReadFile(os.Getenv("TRACE"))
	if strings.Count(string(trace), filepath.Join(m.dir(a.ID), "prefix")+"\n") != 2 {
		t.Fatal("relink changed prefix or executed file")
	}
}

func TestARMTranslationSettings(t *testing.T) {
	r := Runtime{Host: "arm64", Wine: "/test/wine", Server: "/test/wineserver", Display: "wayland"}
	if r.Check(Image{Machine: "x86"}) == nil {
		t.Fatal("accepted missing translation modules")
	}
	t.Setenv("WINEPREFIX", "/wrong")
	env := r.command("/prefix", "/work", r.Wine, "sample.exe").Env
	for _, want := range []string{"WINEPREFIX=/prefix", "HODLL=libwow64fex.dll", "HODLL64=libarm64ecfex.dll"} {
		found := false
		for _, actual := range env {
			if actual == want {
				found = true
			}
		}
		if !found {
			t.Fatal("missing", want)
		}
	}
}
