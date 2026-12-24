package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

type Runtime struct {
	Host    string `json:"host"`
	Wine    string `json:"wine"`
	Server  string `json:"wineserver"`
	FEX32   string `json:"fex32,omitempty"`
	FEX64   string `json:"fex64,omitempty"`
	Display string `json:"display"`
}

const (
	mod32 = "libwow64fex.dll"
	mod64 = "libarm64ecfex.dll"
)

func tool(key, name string) string {
	path := os.Getenv(key)
	if path == "" {
		path = name
	}
	p, err := exec.LookPath(path)
	if err != nil || !filepath.IsAbs(p) {
		return ""
	}
	return p
}

func module(name string) string {
	for _, dir := range []string{os.Getenv("FELIX_FEX_DIR"), "/usr/lib/aarch64-linux-gnu/wine/aarch64-windows", "/usr/lib/wine/aarch64-windows", "/usr/local/lib/wine/aarch64-windows"} {
		p := filepath.Join(dir, name)
		if !filepath.IsAbs(dir) {
			continue
		}
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return p
		}
	}
	return ""
}

// Detect only locates candidates. It never invokes Wine, including --version.
func Detect() Runtime {
	r := Runtime{Host: runtime.GOARCH, Wine: tool("FELIX_WINE", "wine"), Server: tool("FELIX_WINESERVER", "wineserver"), Display: "none"}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		r.Display = "wayland"
	} else if os.Getenv("DISPLAY") != "" {
		r.Display = "x11"
	}
	if r.Host == "arm64" {
		r.FEX32 = module(mod32)
		r.FEX64 = module(mod64)
	}
	return r
}

// Display sessions can change between logins. Keep the host, Wine pair
// and FEX paths pinned, and check GUI availability in the current session.
func (r Runtime) sameInstallation(other Runtime) bool {
	r.Display = other.Display
	return r == other
}

func (r Runtime) Check(img Image) error {
	if os.Geteuid() == 0 {
		return errors.New("请用普通桌面用户启动 Windows 程序")
	}
	if r.Wine == "" || r.Server == "" {
		return errors.New("缺少 Wine 或匹配的 wineserver")
	}
	if img.Subsystem == "gui" && r.Display == "none" {
		return errors.New("没有可用的图形会话")
	}
	switch r.Host {
	case "arm64":
		if img.Machine != "arm64" && (r.FEX32 == "" || r.FEX64 == "") {
			return errors.New("请核对 Hangover 的 libwow64fex.dll 和 libarm64ecfex.dll")
		}
	case "amd64":
		if img.Machine == "arm64" {
			return errors.New("x64 测试宿主不能启动 ARM64 程序")
		}
	default:
		return errors.New("不支持的宿主架构")
	}
	return nil
}

func (r Runtime) command(prefix, dir, bin string, args ...string) *exec.Cmd {
	return r.commandContext(context.Background(), prefix, dir, bin, args...)
}

func (r Runtime) commandContext(ctx context.Context, prefix, dir, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	// A launcher must never inherit a different application's prefix.
	cmd.Env = append(cmd.Environ(), "WINEPREFIX="+prefix, "WINEDLLOVERRIDES=winemenubuilder.exe=")
	if r.Host == "arm64" {
		cmd.Env = append(cmd.Env, "HODLL="+mod32, "HODLL64="+mod64)
	}
	return cmd
}

func (r Runtime) wait(prefix string) error {
	if err := r.command(prefix, prefix, r.Server, "-w").Run(); err != nil {
		return errors.New("无法确认前缀中的 Wine 任务已结束")
	}
	return nil
}

// Serialize changes per prefix. On recovery from a killed launcher, do not
// conclude that an unlocked file means its Wine clients have exited.
func (r Runtime) session(dir string, fn func(prefix string) error) error {
	lock, err := lockSession(dir, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	return r.startLocked(dir, activity{Action: "running"}, fn)
}

func (r Runtime) startLocked(dir string, task activity, fn func(string) error) error {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return err
	}
	prefix := filepath.Join(dir, "prefix")
	required := uint64(128 << 20)
	if _, err := os.Stat(prefix); os.IsNotExist(err) {
		required = 2 << 30
	}
	if fs.Bavail*uint64(fs.Bsize) < required {
		return errors.New("前缀所在磁盘可用空间不足")
	}
	if err := os.MkdirAll(prefix, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(prefix); err != nil || !info.IsDir() {
		return errors.New("无效的 Wine 前缀目录")
	}
	// Bound recovery when an earlier launcher died with Wine still running.
	// The final wait on our own session remains unbounded for unsaved work.
	if err := r.idle(prefix); err != nil {
		return err
	}
	return r.track(dir, prefix, task, fn)
}

func (r Runtime) track(dir, prefix string, task activity, fn func(string) error) error {
	if task.Action != "relinking" {
		if err := privateDesktops(prefix); err != nil {
			return fmt.Errorf("无法隔离 Windows 桌面: %w", err)
		}
	}
	owner := sessionOwner{PID: os.Getpid(), Runtime: r, Activity: task, Stoppable: task.Action != "trial" && task.Action != "relinking"}
	owner.Start, _ = processStart(owner.PID)
	if err := save(dir, "session.json", owner); err != nil {
		return err
	}
	runErr := fn(prefix)
	if err := r.wait(prefix); err != nil {
		return err
	}
	owner.Finished = time.Now().Unix()
	if err := save(dir, "session.json", owner); err != nil {
		return err
	}
	return runErr
}

func (r Runtime) execute(img Image, prefix, dir string, stdout io.Writer, args ...string) error {
	if err := img.checkVersion(); err != nil {
		return err
	}
	if err := r.graphics(prefix); err != nil {
		return err
	}
	cmd := r.command(prefix, dir, r.Wine, append([]string{img.Path}, args...)...)
	g, err := profile(prefix)
	if err != nil {
		return err
	}
	if g != nil {
		if g.EntryHash != img.SHA256 {
			return errors.New("DXVK 试跑入口已改变，请回退")
		}
		if err := dxvkDLLs(prefix, ""); err != nil {
			return err
		}
		cmd.Env = append(cmd.Env, "WINEDLLOVERRIDES=winemenubuilder.exe=;d3d8,d3d9,d3d10core,d3d11,dxgi=n", "DXVK_LOG_LEVEL=none")
	}
	// Preparing Wayland or checking the graphics profile can take time.
	if err := img.checkVersion(); err != nil {
		return err
	}
	cmd.Stdout = stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Wine 运行失败: %w", err)
	}
	return nil
}

func unchanged(img Image) error {
	fresh, err := Inspect(img.Path)
	if err != nil || fresh.SHA256 != img.SHA256 {
		return errors.New("文件已变化，请重新打开并确认来源")
	}
	return nil
}

func (r Runtime) graphics(prefix string) error {
	if r.Display != "wayland" || os.Getenv("DISPLAY") != "" {
		return nil
	}
	// A prefix first opened on X11 (or XWayland) may now be used on a
	// tablet without an X server. Configure each prefix independently.
	const marker = ".felix-wayland-v1"
	if info, err := os.Lstat(filepath.Join(prefix, marker)); err == nil && info.Mode().IsRegular() {
		if reg, err := os.Lstat(filepath.Join(prefix, "user.reg")); err == nil && reg.Mode().IsRegular() {
			return nil
		}
	}
	cmd := r.command(prefix, prefix, r.Wine, "reg.exe", "add", `HKCU\Software\Wine\Drivers`, "/v", "Graphics", "/d", "wayland,x11", "/f")
	if err := cmd.Run(); err != nil {
		return errors.New("配置 Wine Wayland 图形后端失败")
	}
	return save(prefix, marker, true)
}

func dataHome() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errors.New("找不到用户数据目录")
	}
	return filepath.Join(home, ".local", "share"), nil
}

func Base() (string, error) {
	dir, err := dataHome()
	return filepath.Join(dir, "felix-bridge"), err
}
