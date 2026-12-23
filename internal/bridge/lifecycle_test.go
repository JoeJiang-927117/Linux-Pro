package bridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallArchiveAndRestore(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	other := writeFile(t, filepath.Join(t.TempDir(), "other.exe"), example(0x8664), 0600)
	b, err := m.Open(other, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	doc := writeFile(t, filepath.Join(t.TempDir(), "notes"), []byte("personal"), 0600)
	link := filepath.Join(m.dir(a.ID), "prefix", "documents")
	if err := os.Symlink(doc, link); err != nil {
		t.Fatal(err)
	}
	p, err := m.PreviewRemoval(a.ID)
	if err != nil || p.Confirmation == "" {
		t.Fatal(err)
	}
	if _, err := m.Uninstall(a.ID, "wrong"); err == nil {
		t.Fatal("unconfirmed uninstall")
	}
	err = m.Runtime.session(m.dir(a.ID), func(string) error {
		if _, err := m.Uninstall(a.ID, p.Confirmation); !errors.Is(err, errBusy) {
			t.Fatal("busy application removed", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err = m.PreviewRemoval(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := m.Uninstall(a.ID, p.Confirmation)
	if err != nil {
		t.Fatal(err)
	}
	apps, err := m.Apps()
	if err != nil || len(apps) != 1 || apps[0] != b {
		t.Fatal(apps, err)
	}
	if _, err := Inspect(path); err != nil {
		t.Fatal("lost portable executable", err)
	}
	if data, err := os.ReadFile(doc); err != nil || string(data) != "personal" {
		t.Fatal("external document changed")
	}
	if err := m.Run(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore("../" + archive.RestoreKey); err == nil {
		t.Fatal("unsafe restore path")
	}
	if err := m.Restore(archive.RestoreKey); err != nil {
		t.Fatal(err)
	}
	if err := m.Run(a.ID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(link); err != nil || string(data) != "personal" {
		t.Fatal("restored link changed")
	}
}

func TestStaleRemovalAndNoClobber(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.PreviewRemoval(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := writeFile(t, filepath.Join(t.TempDir(), "new.exe"), example(0x14c), 0600)
	if _, err = m.Relink(a.ID, next, testUI{}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Uninstall(a.ID, p.Confirmation); err == nil {
		t.Fatal("accepted stale preview")
	}
	p, err = m.PreviewRemoval(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := m.Uninstall(a.ID, p.Confirmation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Open(path, false, testUI{}); err != nil {
		t.Fatal(err)
	}
	if m.Restore(removed.RestoreKey) == nil {
		t.Fatal("overwrote existing registration")
	}
	if _, err := m.PreviewRemoval("../../"); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestStopOnlyActivePrefix(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	if s, err := m.Stop(a.ID); err != nil || s.State != "idle" {
		t.Fatal(s, err)
	}
	writeFile(t, m.Runtime.Server, []byte(`#!/bin/sh
if test -e "$WINEPREFIX/running"; then exec sleep 8; fi
`), 0700)
	writeFile(t, m.Runtime.Wine, []byte(`#!/bin/sh
set -eu
test "$#" = 2 && test "$1" = 'C:\windows\system32\wineboot.exe' && test "$2" = --end-session || exit 23
echo "$WINEPREFIX" > "$TRACE"
`), 0700)
	err = m.Runtime.session(m.dir(a.ID), func(prefix string) error {
		marker := writeFile(t, filepath.Join(prefix, "running"), nil, 0600)
		defer os.Remove(marker)
		if s, err := m.Stop(a.ID); err != nil || s.State != "waiting" {
			t.Fatal(s, err)
		}
		b, err := os.ReadFile(os.Getenv("TRACE"))
		if err != nil || string(b) != prefix+"\n" {
			t.Fatal("wrong stop target", err)
		}
		if err := save(m.dir(a.ID), "session.json", sessionOwner{PID: 1, Start: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Stop(a.ID); !errors.Is(err, errUnknown) {
			t.Fatal("unknown owner", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReportAttributionAndRedaction(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	dir := m.dir(a.ID)
	if !belongs([]byte("A=B\x00WINEPREFIX="+dir+"/alternate\x00"), dir) || belongs([]byte("WINEPREFIX="+dir+"/prefix-other\x00"), dir) {
		t.Fatal("prefix match")
	}
	file := writeFile(t, filepath.Join(t.TempDir(), "rollup"), []byte("Pss_Dirty: 19 kB\nPss:   123 kB\n"), 0600)
	if p := kib(file, "Pss"); p == nil || *p != 123 || kib(file, "Missing") != nil {
		t.Fatal(p)
	}
	err = m.Runtime.session(dir, func(string) error {
		report, err := m.Report(a.ID)
		if err != nil || report.State != "busy" || report.Processes < 1 {
			t.Fatal(report, err)
		}
		data, _ := json.Marshal(report)
		if strings.Contains(string(data), a.ID) || strings.Contains(string(data), a.Name) || strings.Contains(string(data), "/") {
			t.Fatal("report exposed identifier")
		}
		if err := save(dir, "session.json", sessionOwner{PID: 1, Start: 1}); err != nil {
			t.Fatal(err)
		}
		report, err = m.Report(a.ID)
		if err != nil || report.PSS != nil || report.Complete {
			t.Fatal("unknown reported as zero", report, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
