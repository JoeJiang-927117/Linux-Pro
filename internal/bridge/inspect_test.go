package bridge

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func put16(data []byte, offset int, n uint16) { binary.LittleEndian.PutUint16(data[offset:], n) }
func put32(data []byte, offset int, n uint32) { binary.LittleEndian.PutUint32(data[offset:], n) }

// One executable section and one import, enough to inspect but never execute.
func example(machine uint16) []byte {
	data := make([]byte, 1024)
	copy(data, "MZ")
	put32(data, 60, 64)
	copy(data[64:], "PE\x00\x00")
	put16(data, 68, machine)
	put16(data, 70, 1)
	put16(data, 86, 2)
	dir := 112
	put16(data, 88, 0x20b)
	if machine == 0x14c {
		dir = 96
		put16(data, 88, 0x10b)
	}
	put16(data, 84, uint16(dir+128))
	put32(data, 88+16, 4096)
	put32(data, 88+56, 8192)
	put32(data, 88+60, 512)
	put16(data, 88+68, 3)
	put32(data, 88+dir-4, 16)
	put32(data, 88+dir+8, 4128)
	put32(data, 88+dir+12, 40)
	s := 88 + dir + 128
	copy(data[s:], ".text")
	put32(data, s+8, 512)
	put32(data, s+12, 4096)
	put32(data, s+16, 512)
	put32(data, s+20, 512)
	put32(data, s+36, 0x60000020)
	put32(data, 512+32+12, 4200)
	copy(data[512+104:], "KERNEL32.dll\x00")
	return data
}

func writeFile(t *testing.T, path string, data []byte, mode os.FileMode) string {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInspect(t *testing.T) {
	for machine, name := range map[uint16]string{0x14c: "x86", 0x8664: "x64", 0xaa64: "arm64"} {
		path := writeFile(t, filepath.Join(t.TempDir(), "零件 (1).EXE"), example(machine), 0600)
		img, err := Inspect(path)
		if err != nil || img.Machine != name || img.Subsystem != "console" || !reflect.DeepEqual(img.Imports, []string{"KERNEL32.dll"}) || len(img.SHA256) != 64 {
			t.Fatalf("%+v %v", img, err)
		}
	}
}

func TestRejectBrokenOrNonApp(t *testing.T) {
	for name, change := range map[string]func([]byte){
		"document":          func(b []byte) { copy(b, "not an EXE") },
		"huge PE offset":    func(b []byte) { put32(b, 60, 0xffffffff) },
		"unknown CPU":       func(b []byte) { put16(b, 68, 0x1234) },
		"too many sections": func(b []byte) { put16(b, 70, 0xffff) },
		"DLL":               func(b []byte) { put16(b, 86, 0x2002) },
		"system":            func(b []byte) { put16(b, 86, 0x1002) },
		"driver":            func(b []byte) { put16(b, 156, 1) },
		"EFI":               func(b []byte) { put16(b, 156, 10) },
		"bitness":           func(b []byte) { put16(b, 88, 0x10b) },
		"bad entry":         func(b []byte) { put32(b, 104, 8191) },
		"directory overrun": func(b []byte) { put32(b, 196, 0x10000000) },
		"bad import":        func(b []byte) { put32(b, 208, 0xffffffff) },
		"bad name":          func(b []byte) { put32(b, 556, 0xfffffffe) },
		"unterminated":      func(b []byte) { copy(b[616:], bytes.Repeat([]byte{'x'}, 300)) },
	} {
		t.Run(name, func(t *testing.T) {
			b := example(0x8664)
			change(b)
			if _, err := parsePE(bytes.NewReader(b), int64(len(b))); err == nil {
				t.Fatal("accepted malformed PE")
			}
		})
	}
	b := example(0x8664)
	for i := 0; i < len(b); i++ {
		if _, err := parsePE(bytes.NewReader(b[:i]), int64(i)); err == nil {
			t.Fatalf("accepted truncated image: %d", i)
		}
	}
}

func FuzzInspect(f *testing.F) {
	f.Add(example(0x14c))
	f.Add(example(0x8664))
	f.Add([]byte("MZ"))
	f.Fuzz(func(t *testing.T, b []byte) { parsePE(bytes.NewReader(b), int64(len(b))) })
}
