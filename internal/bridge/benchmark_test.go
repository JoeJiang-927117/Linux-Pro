package bridge

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// No GUI or Wine in the timed region. Replay measures the launcher, including
// its lock, process creation and file checks, using an inert Wine stub.
func BenchmarkReplay16MiB(b *testing.B) {
	if os.Geteuid() == 0 {
		b.Skip("requires an unprivileged user")
	}
	dir := b.TempDir()
	exe := filepath.Join(dir, "sample.exe")
	data := make([]byte, 16<<20)
	copy(data, example(0x8664))
	if err := os.WriteFile(exe, data, 0600); err != nil {
		b.Fatal(err)
	}
	stub := filepath.Join(dir, "stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		b.Fatal(err)
	}
	m := Manager{Base: dir, Runtime: Runtime{Host: "amd64", Display: "none", Wine: stub, Server: stub}}
	a, err := m.Open(exe, false, testUI{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := m.Run(a.ID); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTasks48Idle(b *testing.B) {
	m := Manager{Base: b.TempDir()}
	for i := 1; i <= 48; i++ {
		id := fmt.Sprintf("%032x", i)
		dir := m.dir(id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "lock"), nil, 0600); err != nil {
			b.Fatal(err)
		}
		if err := save(dir, "app.json", App{ID: id, Name: "程序.exe", Entry: "/test/程序.exe", Machine: "x64", SHA256: fmt.Sprintf("%064x", i)}); err != nil {
			b.Fatal(err)
		}
		if err := save(dir, "session.json", sessionOwner{Finished: 1234}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		tasks, err := m.Tasks()
		if err != nil || len(tasks) != 48 || tasks[0].State != "idle" {
			b.Fatal(err)
		}
	}
}

func BenchmarkDXVKCheck(b *testing.B) {
	source := os.Getenv("FELIX_TEST_DXVK")
	if source == "" {
		b.Skip("requires DXVK release")
	}
	prefix := b.TempDir()
	if err := os.MkdirAll(filepath.Join(prefix, "drive_c", "windows"), 0700); err != nil {
		b.Fatal(err)
	}
	if err := dxvkDLLs(prefix, source); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := dxvkDLLs(prefix, ""); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPrefixMatch(b *testing.B) {
	env := bytes.Repeat([]byte("IGNORED=abcdefghijklmnopqrstuvwxyz\x00"), 128)
	env = append(env, "WINEPREFIX=/apps/test/prefix\x00"...)
	b.ReportAllocs()
	for b.Loop() {
		if !belongs(env, "/apps/test") {
			b.Fatal("missing prefix")
		}
	}
}
