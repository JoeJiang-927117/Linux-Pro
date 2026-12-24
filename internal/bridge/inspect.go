// Package bridge implements the on-demand FelixBridge Windows launcher.
package bridge

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

type Image struct {
	resources peResources
	inspected os.FileInfo
	Path      string   `json:"path"`
	Machine   string   `json:"machine"`
	Bits      int      `json:"bits"`
	Subsystem string   `json:"subsystem"`
	Imports   []string `json:"imports"`
	Managed   bool     `json:"managed"`
	SHA256    string   `json:"sha256"`
}

var badPE = errors.New("PE 文件头、节区或目录越界或损坏")

// Inspect never loads the program. Avoid allocating buffers based on an
// untrusted section size, directory length or COFF symbol count.
func Inspect(path string) (Image, error) {
	name, err := filepath.Abs(path)
	if err != nil || !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 || !strings.EqualFold(filepath.Ext(name), ".exe") {
		return Image{}, errors.New("请选择单个本地 .exe 文件，路径不能含控制字符")
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<32 {
		return Image{}, errors.New("文件不存在、不是普通文件或超过 4 GiB")
	}
	f, err := os.Open(name)
	if err != nil {
		return Image{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !sameFileVersion(info, opened) {
		return Image{}, errors.New("打开时文件已变化")
	}
	img, err := parsePE(f, info.Size())
	if err != nil {
		return Image{}, err
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, info.Size()); err != nil {
		return Image{}, err
	}
	after, err := f.Stat()
	if err != nil || !sameFileVersion(opened, after) {
		return Image{}, errors.New("检查期间文件已变化")
	}
	img.inspected = after
	img.Path = name
	img.SHA256 = fmt.Sprintf("%x", h.Sum(nil))
	return img, nil
}

// A digest is always computed afresh per invocation. While holding a
// verified Image, reject replacement and in-place edits even if the writer
// preserved mtime. Never use metadata as a persistent approval cache.
func sameFileVersion(a, b os.FileInfo) bool {
	if a == nil || b == nil || !os.SameFile(a, b) || a.Size() != b.Size() || !a.ModTime().Equal(b.ModTime()) {
		return false
	}
	x, ok := a.Sys().(*syscall.Stat_t)
	y, valid := b.Sys().(*syscall.Stat_t)
	return ok && valid && x.Ctim == y.Ctim
}

func (img Image) checkVersion() error {
	info, err := os.Lstat(img.Path)
	if err != nil || !sameFileVersion(img.inspected, info) {
		return errors.New("文件已变化，请重新打开并确认来源")
	}
	return nil
}

type section struct{ rva, size, offset, raw, flags int64 }

func u16(b []byte) int64 { return int64(binary.LittleEndian.Uint16(b)) }
func u32(b []byte) int64 { return int64(binary.LittleEndian.Uint32(b)) }

func parsePE(r io.ReaderAt, length int64) (Image, error) {
	var img Image
	img.Imports = []string{}
	read := func(off int64, buf []byte) bool {
		if off < 0 || off+int64(len(buf)) > length {
			return false
		}
		_, err := r.ReadAt(buf, off)
		return err == nil
	}
	var dos [64]byte
	if !read(0, dos[:]) || string(dos[:2]) != "MZ" {
		return img, errors.New("缺少有效的 DOS/PE 文件头")
	}
	pe := u32(dos[60:])
	var coff [24]byte
	if pe < 64 || !read(pe, coff[:]) || string(coff[:4]) != "PE\x00\x00" {
		return img, badPE
	}
	flags := u16(coff[22:])
	switch {
	case flags&0x2000 != 0:
		return img, errors.New("DLL 不能作为应用启动")
	case flags&0x1000 != 0:
		return img, errors.New("不支持系统程序或驱动")
	case flags&2 == 0:
		return img, errors.New("PE 未标记为可执行映像")
	}
	var magic, dir int64
	switch u16(coff[4:]) {
	case 0x14c:
		img.Machine, img.Bits, magic, dir = "x86", 32, 0x10b, 96
	case 0x8664:
		img.Machine, img.Bits, magic, dir = "x64", 64, 0x20b, 112
	case 0xaa64:
		img.Machine, img.Bits, magic, dir = "arm64", 64, 0x20b, 112
	default:
		return img, errors.New("不支持的 PE 处理器架构")
	}
	n, optSize := u16(coff[6:]), u16(coff[20:])
	if n == 0 || n > 96 || optSize < dir || optSize > dir+16*8 {
		return img, badPE
	}
	opt := make([]byte, optSize)
	if !read(pe+24, opt) || u16(opt) != magic {
		return img, badPE
	}
	switch u16(opt[68:]) {
	case 2:
		img.Subsystem = "gui"
	case 3:
		img.Subsystem = "console"
	default:
		return img, errors.New("仅支持 Windows GUI 和控制台程序，不支持驱动或 EFI")
	}
	count := u32(opt[dir-4:])
	table := pe + 24 + optSize
	headers, total, entry := u32(opt[60:]), u32(opt[56:]), u32(opt[16:])
	if dir+count*8 > optSize || headers < table+n*40 || headers > length || headers >= total {
		return img, badPE
	}
	var sections []section
	for i := int64(0); i < n; i++ {
		var b [40]byte
		if !read(table+i*40, b[:]) {
			return img, badPE
		}
		s := section{u32(b[12:]), max(u32(b[8:]), u32(b[16:])), u32(b[20:]), u32(b[16:]), u32(b[36:])}
		if s.rva < headers || s.rva+s.size > total || (s.raw != 0 && (s.offset < headers || s.offset+s.raw > length)) {
			return img, badPE
		}
		for _, p := range sections {
			if s.rva < p.rva+p.size && p.rva < s.rva+s.size {
				return img, badPE
			}
		}
		sections = append(sections, s)
	}
	// Translate only bytes actually backed by the file. Virtual zero-fill is
	// not an acceptable entry point, import descriptor or DLL name.
	locate := func(addr, size int64, code bool) int64 {
		for _, s := range sections {
			if addr >= s.rva && addr+size <= s.rva+s.raw && (!code || s.flags&0x20000000 != 0) {
				return s.offset + addr - s.rva
			}
		}
		return -1
	}
	if locate(entry, 1, true) < 0 {
		return img, badPE
	}
	for i := int64(0); i < count; i++ {
		d := opt[dir+8*i:]
		addr, size := u32(d), u32(d[4:])
		if addr == 0 && size == 0 {
			continue
		}
		if addr == 0 {
			return img, badPE
		}
		if i == 4 { // Certificate table uses a file offset, not an RVA.
			if addr+size > length {
				return img, badPE
			}
			continue
		}
		if addr+size > total || locate(addr, max(1, size), false) < 0 {
			return img, badPE
		}
		if i == 2 {
			img.resources = peResources{locate(addr, size, false), addr, size}
		}
		if i == 14 {
			img.Managed = true
		}
		if i != 1 {
			continue
		}
		offset := locate(addr, size, false)
		if offset < 0 {
			return img, badPE
		}
		for j := int64(0); ; j += 20 {
			var desc [20]byte
			if j+20 > size || !read(offset+j, desc[:]) {
				return img, badPE
			}
			if desc == [20]byte{} {
				break
			}
			if len(img.Imports) >= 256 {
				return img, errors.New("导入表过大")
			}
			name := u32(desc[12:])
			start := locate(name, 1, false)
			var buf [256]byte
			if start < 0 {
				return img, badPE
			}
			n, _ := r.ReadAt(buf[:], start)
			end := 0
			for end < n && buf[end] >= 32 && buf[end] < 127 {
				end++
			}
			if end == 0 || end == n || buf[end] != 0 || locate(name, int64(end+1), false) < 0 {
				return img, badPE
			}
			img.Imports = append(img.Imports, string(buf[:end]))
		}
	}
	return img, nil
}
