package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	for _, args := range [][]string{{"doctor"}, {"doctor", "--desktop"}, {"tasks"}, {"apps"}} {
		if _, err := run(args); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"open", "file.exe", "extra.exe"}, {"test", "one.exe", "two.exe"}, {"test-tablet", "probe.exe"}, {"test-tablet", "--trusted", "probe.exe", "--unknown"}, {"verify-7z", "7z.exe"}, {"inspect", "unknown.exe"}} {
		if _, err := run(args); err == nil {
			t.Fatal("accepted", args)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("unexpected side effect", files, err)
	}
}

func TestDesktopPerUser(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	if _, err := run([]string{"desktop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := run([]string{"desktop"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "applications", "org.felixbridge.Windows.desktop")
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "Exec=felix-bridge open %f\n") {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("custom"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := run([]string{"desktop"}); err == nil {
		t.Fatal("overwrote custom entry")
	}
	if _, err := os.Stat(filepath.Join(dir, "applications", "mimeapps.list")); !os.IsNotExist(err) {
		t.Fatal("changed MIME associations")
	}
}

func TestDefaultIsExplicit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("PATH", dir)
	trace := filepath.Join(dir, "calls")
	t.Setenv("TRACE", trace)
	for _, name := range []string{"felix-bridge", "zenity", "xdg-mime"} {
		script := `#!/bin/sh
echo "$@" >> "$TRACE"
if test "$1" = query; then echo "org.felixbridge.Windows.desktop"; fi
`
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run([]string{"desktop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := run([]string{"doctor", "--desktop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(trace); !os.IsNotExist(err) {
		t.Fatal("ran a handler during registration")
	}
	if _, err := run([]string{"desktop", "--default"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(trace)
	if err != nil || string(b) != "default org.felixbridge.Windows.desktop application/vnd.microsoft.portable-executable\nquery default application/vnd.microsoft.portable-executable\n" {
		t.Fatal(string(b), err)
	}
}
