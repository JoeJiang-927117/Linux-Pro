package bridge

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const HandlerID = "org.felixbridge.Windows.desktop"
const handler = `[Desktop Entry]
Type=Application
Name=FelixBridge
Comment=打开 Windows 应用
Exec=felix-bridge open %f
TryExec=felix-bridge
Terminal=false
NoDisplay=true
MimeType=application/x-ms-dos-executable;application/vnd.microsoft.portable-executable;application/x-msdownload;
Actions=Install;

[Desktop Action Install]
Name=安装新应用
Exec=felix-bridge install %f
`

const managerID = "org.felixbridge.Manager.desktop"
const managerEntry = `[Desktop Entry]
Type=Application
Name=Windows Applications
Name[zh_CN]=Windows 应用
Comment=FelixBridge
Icon=application-x-executable
Exec=felix-bridge manage
TryExec=felix-bridge
Terminal=false
Categories=Utility;
`

const fallbackIcon = "application-x-executable"
const menuPrefix = "org.felixbridge.App."

func menuID(id string) string { return menuPrefix + id + ".desktop" }

func (m Manager) menuDir() string { return filepath.Join(filepath.Dir(m.Base), "applications") }

func (m Manager) iconPath(a App) string {
	// Do not interpolate untrusted JSON into paths.
	hash := sha256.Sum256([]byte(a.SHA256))
	return filepath.Join(m.dir(a.ID), fmt.Sprintf("icon-%x.png", hash[:16]))
}

func (m Manager) appIcon(a App) string {
	path := m.iconPath(a)
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		return path
	}
	return fallbackIcon
}

func (m Manager) extractIcon(a App) string {
	if cached := m.appIcon(a); cached != fallbackIcon {
		return cached
	}
	dir := m.dir(a.ID)
	img, err := entryImage(a, filepath.Join(dir, "prefix"))
	if err != nil || img.resources.size == 0 {
		return fallbackIcon
	}
	f, err := os.Open(img.Path)
	if err != nil {
		return fallbackIcon
	}
	defer f.Close()
	data := img.resources.icon(f)
	path := m.iconPath(a)
	if len(data) == 0 || writeDesktopFile(path, data, false) != nil {
		return fallbackIcon
	}
	return path
}

// No file names, localized labels or document arguments enter an Exec line.
// The only variable command argument is a validated 32-digit hex ID.
func desktopText(s string) (string, error) {
	if !utf8.ValidString(s) || strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
	}) >= 0 {
		return "", errors.New("桌面条目包含无效字符")
	}
	return strings.ReplaceAll(s, `\`, `\\`), nil
}

func menuEntry(a App, icon string) ([]byte, error) {
	if !appID.MatchString(a.ID) {
		return nil, errors.New("无效应用 ID")
	}
	name, err := desktopText(strings.TrimSpace(strings.TrimSuffix(a.Name, filepath.Ext(a.Name))))
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = "Windows"
	}
	icon, err = desktopText(icon)
	if err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=%s (Windows)
Icon=%s
Exec=felix-bridge launch %s
TryExec=felix-bridge
Terminal=false
Categories=Utility;
Actions=Stop;

[Desktop Action Stop]
Name=Request exit
Name[zh_CN]=请求退出
Exec=felix-bridge request-stop %s
`, name, icon, a.ID, a.ID)
	return append(menuHeader(a.ID, []byte(body)), body...), nil
}

// Detect user edits before replacing or removing a generated shortcut.
func menuHeader(id string, body []byte) []byte {
	return fmt.Appendf(nil, "# FelixBridge %s %x\n", id, sha256.Sum256(body))
}

func desktopData(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, errors.New("拒绝覆盖非标准桌面条目")
	}
	return os.ReadFile(path)
}

func writeDesktopFile(path string, data []byte, replace bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".felix-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if replace {
		return os.Rename(f.Name(), path)
	}
	return unix.Renameat2(unix.AT_FDCWD, f.Name(), unix.AT_FDCWD, path, unix.RENAME_NOREPLACE)
}

func ensureEntry(path, body string) error {
	old, err := desktopData(path)
	if err != nil {
		return err
	}
	if old != nil {
		if string(old) != body {
			return fmt.Errorf("已保留自定义桌面文件 %s", filepath.Base(path))
		}
		return nil
	}
	return writeDesktopFile(path, []byte(body), false)
}

// SyncMenu is opt-in. Normal CLI use before 'desktop' creates no shortcuts.
func (m Manager) SyncMenu(id string) error {
	if !appID.MatchString(id) {
		return errors.New("无效应用 ID")
	}
	marker, err := desktopData(filepath.Join(m.menuDir(), HandlerID))
	if err != nil || string(marker) != handler {
		return err
	}
	dir := m.dir(id)
	g, err := gate(dir)
	if err != nil {
		return err
	}
	defer g.Close()
	path := filepath.Join(m.menuDir(), menuID(id))
	old, err := desktopData(path)
	if err != nil {
		return err
	}
	if old != nil {
		_, body, ok := bytes.Cut(old, []byte("\n"))
		if !ok || !bytes.HasPrefix(old, menuHeader(id, body)) {
			return fmt.Errorf("已保留自定义快捷方式 %s", menuID(id))
		}
	}
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		if old == nil {
			return nil
		}
		return os.Remove(path)
	}
	if err := realDir(dir); err != nil {
		return err
	}
	a, err := m.load(id)
	if os.IsNotExist(err) && old == nil {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := menuEntry(a, m.extractIcon(a))
	if err != nil || bytes.Equal(data, old) {
		return err
	}
	return writeDesktopFile(path, data, old != nil)
}

// DesktopCheck is static. A located module or display variable is not
// evidence that Wine, FEX, or the compositor actually loaded it.
type DesktopCheck struct {
	Runtime        Runtime  `json:"runtime"`
	Missing        []string `json:"missing"`
	Handler        bool     `json:"handlerRegistered"`
	Manager        bool     `json:"managerRegistered"`
	XdgMime        bool     `json:"xdgMime"`
	UpdateDatabase bool     `json:"updateDesktopDatabase"`
}

func (m Manager) CheckDesktop() DesktopCheck {
	found := func(name string) bool {
		path, err := exec.LookPath(name)
		return err == nil && filepath.IsAbs(path)
	}
	matches := func(id, want string) bool {
		content, err := desktopData(filepath.Join(m.menuDir(), id))
		return err == nil && string(content) == want
	}
	r := m.Runtime
	out := DesktopCheck{Runtime: r, Missing: []string{}, Handler: matches(HandlerID, handler), Manager: matches(managerID, managerEntry),
		XdgMime: found("xdg-mime"), UpdateDatabase: found("update-desktop-database")}
	require := func(ok bool, name string) {
		if !ok {
			out.Missing = append(out.Missing, name)
		}
	}
	require(found("felix-bridge"), "felix-bridge")
	require(found("zenity"), "zenity")
	require(r.Display != "none", "WAYLAND_DISPLAY/DISPLAY")
	require(r.Wine != "", "wine")
	require(r.Server != "", "wineserver")
	if r.Host == "arm64" {
		require(r.FEX32 != "", mod32)
		require(r.FEX64 != "", mod64)
	}
	return out
}

func (m Manager) Desktop() error {
	dir := m.menuDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := ensureEntry(filepath.Join(dir, HandlerID), handler); err != nil {
		return err
	}
	if err := ensureEntry(filepath.Join(dir, managerID), managerEntry); err != nil {
		return err
	}
	if tool, err := exec.LookPath("update-desktop-database"); err == nil {
		if err := exec.Command(tool, dir).Run(); err != nil {
			return errors.New("刷新桌面 MIME 缓存失败")
		}
	}
	// Reconcile previous registrations and interrupted uninstalls.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, d := range entries {
		id := strings.TrimSuffix(strings.TrimPrefix(d.Name(), menuPrefix), ".desktop")
		if appID.MatchString(id) && d.Name() == menuID(id) {
			ids[id] = true
		}
	}
	// Sync independently so one damaged registration cannot prevent all
	// other launchers from being refreshed.
	dirs, err := os.ReadDir(filepath.Join(m.Base, "apps"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range dirs {
		if entry.IsDir() && appID.MatchString(entry.Name()) {
			ids[entry.Name()] = true
		}
	}
	var failures []error
	for id := range ids {
		if err := m.SyncMenu(id); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
