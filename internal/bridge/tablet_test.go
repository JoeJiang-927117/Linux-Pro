package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTabletDisplaySwitch(t *testing.T) {
	m, path := harness(t)
	t.Setenv("DISPLAY", ":99")
	m.Runtime.Display = "x11"
	data := example(0x8664)
	put16(data, 156, 2)
	writeFile(t, path, data, 0600)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	m.Runtime.Display = "none"
	if m.Run(a.ID) == nil {
		t.Fatal("ran graphical app without display")
	}
	m.Runtime.Display = "wayland"
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-1")
	writeFile(t, m.Runtime.Wine, []byte(`#!/bin/sh
set -eu
if test "$1" = reg.exe; then
  test "$7" = wayland,x11
  echo configured >> "$TRACE"
  touch "$WINEPREFIX/user.reg"
  exit "${REG_EXIT:-0}"
fi
test -f "$WINEPREFIX/user.reg"
echo run >> "$TRACE"
`), 0700)
	t.Setenv("REG_EXIT", "1")
	if m.Run(a.ID) == nil {
		t.Fatal("ran after failed configuration")
	}
	t.Setenv("REG_EXIT", "0")
	for i := 0; i < 2; i++ {
		if err := m.Run(a.ID); err != nil {
			t.Fatal(err)
		}
	}
	log, err := os.ReadFile(os.Getenv("TRACE"))
	if err != nil || !strings.HasSuffix(string(log), "configured\nconfigured\nrun\nrun\n") {
		t.Fatal("incorrect setup/retry count", string(log), err)
	}
	for _, key := range []string{"Wine", "Server", "Host", "FEX32", "FEX64"} {
		other := m
		switch key {
		case "Wine":
			other.Runtime.Wine += "-other"
		case "Server":
			other.Runtime.Server += "-other"
		case "Host":
			other.Runtime.Host = "arm64"
		case "FEX32":
			other.Runtime.FEX32 = "other"
		case "FEX64":
			other.Runtime.FEX64 = "other"
		}
		if other.Run(a.ID) == nil {
			t.Fatal("runtime pin bypassed", key)
		}
		if _, err := other.Open(path, false, testUI{}); err == nil {
			t.Fatal("double click bypassed runtime pin", key)
		}
	}
}

func TestStaleMenuAndReusedPath(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	next := writeFile(t, filepath.Join(t.TempDir(), "new.exe"), example(0x8664), 0600)
	if _, err := m.Relink(a.ID, next, testUI{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(path, false, testUI{}); err == nil {
		t.Fatal("reused path took over original prefix")
	}
	if err := m.Run(a.ID); err != nil {
		t.Fatal(err)
	}
	p, err := m.PreviewRemoval(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := m.Uninstall(a.ID, p.Confirmation)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.registeredSession(a, "running", func(string) error { t.Fatal("stale launch"); return nil }); err == nil {
		t.Fatal("registration re-created")
	}
	if err := m.Restore(archived.RestoreKey); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(m.dir(a.ID), "prefix")
	if err := os.Rename(prefix, prefix+".old"); err != nil {
		t.Fatal(err)
	}
	if err := m.Run(a.ID); err == nil {
		t.Fatal("ran with missing prefix")
	}
	if _, err := os.Stat(prefix); !os.IsNotExist(err) {
		t.Fatal("empty replacement prefix created")
	}
}

func TestChangedAfterInspection(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	// Swap the file during the pre-launch wait, preserving length and mtime.
	// The new file must not reach the launcher.
	t.Setenv("TARGET", path)
	t.Setenv("OTHER", writeFile(t, filepath.Join(filepath.Dir(path), "other.exe"), example(0x8664), 0600))
	writeFile(t, m.Runtime.Server, []byte(`#!/bin/sh
set -eu
if test -f "$OTHER"; then
  touch -r "$TARGET" "$OTHER"
  mv "$OTHER" "$TARGET"
fi
`), 0700)
	if err := m.Run(a.ID); err == nil {
		t.Fatal("replaced entry accepted")
	}
	log, err := os.ReadFile(os.Getenv("TRACE"))
	if err != nil || strings.Count(string(log), path) != 1 {
		t.Fatal("changed file was executed", string(log), err)
	}
	if _, err := m.Open(path, false, testUI{}); err == nil {
		t.Fatal("changed entry silently re-approved")
	}
}

func TestOrphanServerBoundsStartup(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, m.Runtime.Server, []byte("#!/bin/sh\nexec sleep 6\n"), 0700)
	if err := m.Run(a.ID); !errors.Is(err, errBusy) {
		t.Fatal("orphan server should block launch", err)
	}
	log, err := os.ReadFile(os.Getenv("TRACE"))
	if err != nil || strings.Count(string(log), path) != 1 {
		t.Fatal("duplicate task", err)
	}
}

func TestDamagedRecordDoesNotHideTasks(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("0", 32)
	if err := os.MkdirAll(m.dir(id), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(m.dir(id), "app.json"), []byte("{"), 0600)
	tasks, err := m.Tasks()
	if err != nil || len(tasks) != 2 || tasks[0].State != "unknown" || tasks[0].CanStop || tasks[1].ID != a.ID || tasks[1].State != "idle" {
		t.Fatal(tasks, err)
	}
	if m.Desktop() == nil {
		t.Fatal("failed to report broken registration")
	}
	if _, err := os.Stat(filepath.Join(m.menuDir(), menuID(a.ID))); err != nil {
		t.Fatal("healthy entry not synchronized", err)
	}
}

func TestBoundedMetadata(t *testing.T) {
	dir := t.TempDir()
	bad := writeFile(t, filepath.Join(dir, "large.json"), make([]byte, 64<<10+1), 0600)
	if _, err := readRecord(bad); err == nil {
		t.Fatal("excessive metadata size accepted")
	}
	target := writeFile(t, filepath.Join(dir, "file"), []byte("{}"), 0600)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readRecord(link); err == nil {
		t.Fatal("followed a metadata link")
	}
}

func TestTabletProbeMarkers(t *testing.T) {
	m, path := harness(t)
	writeFile(t, path, example(0x8664), 0600)
	writeFile(t, m.Runtime.Wine, []byte(`#!/bin/sh
set -eu
test "$2" = "$MODE"
echo "$MARKER"
`), 0700)
	if r := m.TabletProbe(path, false); r.Passed {
		t.Fatal("no display", r)
	}
	m.Runtime.Display = "x11"
	t.Setenv("MODE", "--paint")
	t.Setenv("MARKER", "FELIX-BRIDGE-TABLET-PAINT")
	if r := m.TabletProbe(path, false); !r.Passed {
		t.Fatal(r)
	}
	t.Setenv("MODE", "--tap")
	if r := m.TabletProbe(path, true); r.Passed {
		t.Fatal("paint counted as input")
	}
	t.Setenv("MARKER", "FELIX-BRIDGE-TABLET-TAP")
	if r := m.TabletProbe(path, true); !r.Passed {
		t.Fatal(r)
	}
	if dirs, err := filepath.Glob(filepath.Join(m.Base, "diagnostics", "*", "prefix")); err != nil || len(dirs) != 1 {
		t.Fatal("expected one shared tablet prefix", dirs, err)
	}
	tasks, err := m.Tasks()
	if err != nil || len(tasks) > 0 {
		t.Fatal("diagnostic registered in Dock", tasks, err)
	}
}

func TestCorruptDLLCannotReplaceExistingFile(t *testing.T) {
	dir := t.TempDir()
	src := writeFile(t, filepath.Join(dir, "test.dll"), []byte("wrong"), 0600)
	target := writeFile(t, filepath.Join(dir, "target.dll"), []byte("original"), 0600)
	if err := checkedDLL(src, strings.Repeat("0", 64), target, make([]byte, 2)); err == nil {
		t.Fatal("invalid DLL accepted")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "original" {
		t.Fatal("changed destination", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatal("temporary copy leaked", files, err)
	}
}
