package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopLifecycle(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, false, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	menu := filepath.Join(m.menuDir(), menuID(a.ID))
	if err := m.SyncMenu(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(menu); !os.IsNotExist(err) {
		t.Fatal("menu not opted in")
	}
	if err := m.Desktop(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(menu)
	if err != nil || !bytes.Contains(b, []byte("Exec=felix-bridge launch "+a.ID+"\n")) || bytes.Contains(b, []byte(path)) {
		t.Fatal(string(b), err)
	}
	if tool, err := exec.LookPath("desktop-file-validate"); err == nil {
		files, _ := filepath.Glob(filepath.Join(m.menuDir(), "*.desktop"))
		if out, err := exec.Command(tool, files...).CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	newPath := writeFile(t, filepath.Join(t.TempDir(), `100% %f (新) \示例.exe`), example(0x8664), 0600)
	a, err = m.Relink(a.ID, newPath, testUI{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SyncMenu(a.ID); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(menu)
	if err != nil || !bytes.Contains(b, []byte(`Name=100% %f (新) \\示例 (Windows)`)) {
		t.Fatal(string(b), err)
	}
	p, err := m.PreviewRemoval(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := m.Uninstall(a.ID, p.Confirmation)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Desktop(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(menu); !os.IsNotExist(err) {
		t.Fatal("stale item", err)
	}
	if err = m.Restore(archived.RestoreKey); err != nil {
		t.Fatal(err)
	}
	if err = m.SyncMenu(a.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(menu)
	if err != nil || !bytes.Equal(b, restored) {
		t.Fatal("not restored", err)
	}
	custom := append(b, []byte("# user adjustments\n")...)
	writeFile(t, menu, custom, 0600)
	if m.SyncMenu(a.ID) == nil {
		t.Fatal("silently rewrote custom item")
	}
	if got, _ := os.ReadFile(menu); !bytes.Equal(got, custom) {
		t.Fatal("edited custom desktop entry")
	}
	if _, err := menuEntry(App{ID: a.ID, Name: "a\nExec=other.exe"}, fallbackIcon); err == nil {
		t.Fatal("unsafe name")
	}
}

func TestPrivateDesktops(t *testing.T) {
	prefix := t.TempDir()
	host := t.TempDir()
	old := writeFile(t, filepath.Join(host, "note"), []byte("keep"), 0600)
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(prefix, "drive_c", "users", u.Username)
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	desktop := filepath.Join(profile, "Desktop")
	if err := os.Symlink(host, desktop); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := privateDesktops(prefix); err != nil {
			t.Fatal(err)
		}
		if err := realDir(desktop); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(desktop, "installer.lnk"), nil, 0600)
	}
	links, _ := filepath.Glob(filepath.Join(profile, ".felix-previous-desktop-*"))
	if len(links) != 1 {
		t.Fatal("lost previous link")
	}
	if dest, err := os.Readlink(links[0]); err != nil || dest != host {
		t.Fatal(dest, err)
	}
	if b, err := os.ReadFile(old); err != nil || string(b) != "keep" {
		t.Fatal("changed host file")
	}
	if files, err := os.ReadDir(host); err != nil || len(files) != 1 {
		t.Fatal("unexpected host shortcut")
	}
	unsafe := t.TempDir()
	if err := os.Symlink(host, filepath.Join(unsafe, "drive_c")); err != nil {
		t.Fatal(err)
	}
	if privateDesktops(unsafe) == nil {
		t.Fatal("followed an external parent")
	}
}

func TestTasksDuringInstallation(t *testing.T) {
	m, path := harness(t)
	a, err := m.Open(path, true, testUI{onChoose: func(drive string) (string, error) {
		tasks, err := m.Tasks()
		if err != nil || len(tasks) != 1 {
			t.Fatal(tasks, err)
		}
		p := tasks[0]
		if p.DesktopID != "" || p.State != "busy" || p.Action != "installing" || p.Name != filepath.Base(path) || !p.CanStop {
			t.Fatal(p)
		}
		reject := errors.New("cancel")
		_, err = m.ConfirmStop(p.ID, func(name string) error {
			if name != p.Name {
				t.Fatal(name)
			}
			if _, err := gate(m.dir(p.ID)); !errors.Is(err, errBusy) {
				t.Fatal("stop did not guard confirmation", err)
			}
			return reject
		})
		if !errors.Is(err, reject) {
			t.Fatal("ignored cancellation", err)
		}
		return writeFile(t, filepath.Join(drive, "installed.exe"), example(0x8664), 0600), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := m.Tasks()
	if err != nil || len(tasks) != 1 || tasks[0].ID != a.ID || tasks[0].State != "idle" || tasks[0].CanStop {
		t.Fatal(tasks, err)
	}
	data, _ := json.Marshal(tasks)
	if bytes.Contains(data, []byte(path)) || bytes.Contains(data, []byte(m.Runtime.Wine)) {
		t.Fatal("leaked launch paths")
	}
	if err := save(m.dir(a.ID), "session.json", sessionOwner{PID: 1, Start: 1}); err != nil {
		t.Fatal(err)
	}
	tasks, err = m.Tasks()
	if err != nil || tasks[0].State != "unknown" || tasks[0].CanStop {
		t.Fatal("unverified owner", tasks, err)
	}
}

func TestIconResourceNoOverlay(t *testing.T) {
	// Every pixel, including the bottom left corner, must match the original.
	icon := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for i := range icon.Pix {
		icon.Pix[i] = byte(i % 251)
	}
	for i := 3; i < len(icon.Pix); i += 4 {
		icon.Pix[i] = 255
	}
	var data bytes.Buffer
	if err := png.Encode(&data, icon); err != nil {
		t.Fatal(err)
	}
	// Minimal resource tree for one RT_GROUP_ICON referencing one RT_ICON.
	tree := make([]byte, 224+data.Len())
	put16(tree, 14, 2)
	put32(tree, 16, 14)
	put32(tree, 20, directoryBit|32)
	put32(tree, 24, 3)
	put32(tree, 28, directoryBit|80)
	for _, off := range []int{32, 80} {
		put16(tree, off+14, 1)
		put32(tree, off+16, 1)
		put32(tree, off+20, directoryBit|uint32(off+24))
		put16(tree, off+38, 1)
		put32(tree, off+40, 1033)
		put32(tree, off+44, uint32(128+(off-32)/3))
	}
	put32(tree, 128, 4096+160)
	put32(tree, 132, 20)
	put32(tree, 144, 4096+224)
	put32(tree, 148, uint32(data.Len()))
	put16(tree, 162, 1)
	put16(tree, 164, 1)
	tree[166], tree[167] = 32, 32
	put16(tree, 178, 1)
	copy(tree[224:], data.Bytes())
	r := peResources{0, 4096, int64(len(tree))}
	got, err := png.Decode(bytes.NewReader(r.icon(bytes.NewReader(tree))))
	if err != nil {
		t.Fatal(err)
	}
	for x := 0; x < 32; x++ {
		for y := 0; y < 32; y++ {
			if color.NRGBAModel.Convert(got.At(x, y)) != icon.NRGBAAt(x, y) {
				t.Fatal("added an overlay", x, y)
			}
		}
	}
	for _, off := range []int{20, 28, 52, 76, 144, 148} {
		bad := bytes.Clone(tree)
		put32(bad, off, 0xffffffff)
		if r.icon(bytes.NewReader(bad)) != nil {
			t.Fatal("accepted malformed resource", off)
		}
	}
}

func TestIndexedIconAndMask(t *testing.T) {
	for _, bits := range []uint16{1, 4, 8, 24, 32} {
		palette := 0
		if bits <= 8 {
			palette = 8
		}
		stride := (2*int(bits) + 31) / 32 * 4
		b := make([]byte, 40+palette+2*stride+8)
		put32(b, 0, 40)
		put32(b, 4, 2)
		put32(b, 8, 4)
		put16(b, 12, 1)
		put16(b, 14, bits)
		if palette > 0 {
			put32(b, 32, 2)
			b[46] = 255
			b[48] = 1 << (8 - bits)
		} else {
			b[42] = 255
		}
		b[len(b)-4] = 0x80
		img := decodeIcon(b, 2)
		if img == nil {
			t.Fatal(bits)
		}
		if c := color.NRGBAModel.Convert(img.At(0, 1)).(color.NRGBA); c.R != 255 || c.A != 255 {
			t.Fatal(bits, c)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Fatal("mask ignored", bits)
		}
		if decodeIcon(b[:len(b)-1], 2) != nil {
			t.Fatal("truncated mask", bits)
		}
	}
}

func TestDesktopDoesNotFollowSymlinks(t *testing.T) {
	m, _ := harness(t)
	if err := m.Desktop(); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("f", 32)
	if err := os.MkdirAll(m.dir(id), 0700); err != nil {
		t.Fatal(err)
	}
	target := writeFile(t, filepath.Join(t.TempDir(), "file"), []byte("untouched"), 0600)
	if err := os.Symlink(target, filepath.Join(m.menuDir(), menuID(id))); err != nil {
		t.Fatal(err)
	}
	if m.SyncMenu(id) == nil {
		t.Fatal("accepted desktop link")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "untouched" {
		t.Fatal(err)
	}
}

func TestDesktopCheckARM64(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	for _, name := range []string{"zenity", "felix-bridge"} {
		writeFile(t, filepath.Join(root, name), nil, 0700)
	}
	m := Manager{Base: filepath.Join(root, "store"), Runtime: Runtime{Host: "arm64", Display: "wayland", Wine: "/bin/wine", Server: "/bin/wineserver"}}
	r := m.CheckDesktop()
	if len(r.Missing) != 2 || r.Missing[0] != mod32 || r.Missing[1] != mod64 || r.Handler || r.Manager {
		t.Fatal(r)
	}
	m.Runtime.FEX32 = mod32
	m.Runtime.FEX64 = mod64
	if err := m.Desktop(); err != nil {
		t.Fatal(err)
	}
	r = m.CheckDesktop()
	if len(r.Missing) != 0 || !r.Handler || !r.Manager || r.XdgMime {
		t.Fatal(r)
	}
}
