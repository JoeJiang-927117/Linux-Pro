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
	for _, args := range [][]string{{"doctor"}, {"apps"}} {
		if _, err := run(args); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"open", "file.exe", "extra.exe"}, {"test", "one.exe", "two.exe"}, {"verify-7z", "7z.exe"}, {"inspect", "unknown.exe"}} {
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
	if err := desktop(); err != nil {
		t.Fatal(err)
	}
	if err := desktop(); err != nil {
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
	if desktop() == nil {
		t.Fatal("overwrote custom entry")
	}
	if _, err := os.Stat(filepath.Join(dir, "applications", "mimeapps.list")); !os.IsNotExist(err) {
		t.Fatal("changed MIME associations")
	}
}
