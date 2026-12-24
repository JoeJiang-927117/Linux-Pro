package bridge

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const graphicsFile = ".felix-dxvk.json"
const dxvkVersion = "2.7.1"

// SHA-256 of the Windows DLLs in the official dxvk-2.7.1.tar.gz release.
var dxvkFiles = map[string]string{
	"x32/d3d10core.dll": "9f305720d5be52a8329cebb34f3c2e26ca3decace0d57b1d618531673d11e9bc",
	"x32/d3d11.dll":     "7406e13d2694244499783d2e9fb1be285b6324890a348137fe5b5042c64b5913",
	"x32/d3d8.dll":      "901d4f234cad5b9c6c9f0323aba123bfa8c096dcf6f7bfbe24d3ec3c3798d348",
	"x32/d3d9.dll":      "00ecd422b3b12e9d3b309785f3f19431405389d80eb4a37018ebc63e2d87d900",
	"x32/dxgi.dll":      "53defc65dd2e53d05924a960c0891e15692ca8780ed0509a1a7efda71f4d631e",
	"x64/d3d10core.dll": "3bf5fec5115649dfb6fed1613a4c3f9487c2f2aaf74c2786d9f9d7d21a2f1482",
	"x64/d3d11.dll":     "523da2cd765dd51d99fe1644b24f9ee7ee6247e4c98953bcc449ce84cd303405",
	"x64/d3d8.dll":      "253dcda5bd9791b36dbdbc99881f518c6b867a78c19448e664782a4fa306c2a5",
	"x64/d3d9.dll":      "2740233a94774fa64a1e07c6eaf94f67027a3c7594ff3b48f7a1c9801777e5a9",
	"x64/dxgi.dll":      "ec02eb37620ff52361cb45376a4611fc4210d96e71d0363f1cc9807f151c01be",
}

type Graphics struct {
	Version     string `json:"version"`
	EntryHash   string `json:"entryHash"`
	TrialPassed bool   `json:"trialExitedSuccessfully"`
}

func profile(prefix string) (*Graphics, error) {
	path := filepath.Join(prefix, graphicsFile)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil, nil
	}
	var g Graphics
	data, err := readRecord(path)
	if err != nil || json.Unmarshal(data, &g) != nil || g.Version != dxvkVersion {
		return nil, errors.New("DXVK 配置无效，请回退")
	}
	return &g, nil
}

// Stream bytes to the digest and, on installation, to a private file in
// the destination directory. Only publish bytes that matched the pinned sum.
func checkedDLL(path, sum, destination string, buf []byte) error {
	in, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("缺少有效的 %s", filepath.Base(path))
	}
	defer in.Close()
	const limit = 32 << 20
	stat, err := in.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > limit {
		return fmt.Errorf("缺少有效的 %s", filepath.Base(path))
	}
	digest := sha256.New()
	var writer io.Writer = digest
	var tmp *os.File
	if destination != "" {
		tmp, err = os.CreateTemp(filepath.Dir(destination), ".dxvk-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		writer = io.MultiWriter(digest, tmp)
	}
	n, err := io.CopyBuffer(writer, io.LimitReader(in, limit+1), buf)
	if tmp != nil {
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return err
	}
	if n != stat.Size() || fmt.Sprintf("%x", digest.Sum(nil)) != sum {
		return fmt.Errorf("%s 与 DXVK %s 校验值不符", filepath.Base(path), dxvkVersion)
	}
	if tmp != nil {
		return os.Rename(tmp.Name(), destination)
	}
	return nil
}

// A nonempty source is only used on a fresh, private prefix copy. The live
// prefix is never patched. Recheck both architectures before every launch.
func dxvkDLLs(prefix, source string) error {
	windows := filepath.Join(prefix, "drive_c", "windows")
	if err := realDir(windows); err != nil {
		return err
	}
	buf := make([]byte, 64<<10)
	for arch, folder := range map[string]string{"x32": "syswow64", "x64": "system32"} {
		dir := filepath.Join(windows, folder)
		if source != "" {
			if err := os.MkdirAll(dir, 0700); err != nil {
				return err
			}
		}
		if err := realDir(dir); err != nil {
			return err
		}
		for name, sum := range dxvkFiles {
			if filepath.Dir(name) != arch {
				continue
			}
			path := filepath.Join(dir, filepath.Base(name))
			dest := ""
			if source != "" {
				dest, path = path, filepath.Join(source, name)
			}
			if err := checkedDLL(path, sum, dest, buf); err != nil {
				return err
			}
		}
	}
	return nil
}

// Preserve dosdevices links as links, including z: -> /. Never traverse them
// or copy Wine's per-prefix server locator into an independent session.
func copyPrefix(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." || rel == "wineserver" {
			return nil
		}
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.Mkdir(out, 0700)
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, out)
		}
		if !d.Type().IsRegular() {
			return errors.New("前缀含有不支持的特殊文件")
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|info.Mode()&0100)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, in)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
}

func prepareDXVK(dir, source string, a App) error {
	tmp, err := os.MkdirTemp(dir, ".prepare-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := copyPrefix(filepath.Join(dir, "prefix"), tmp); err != nil {
		return err
	}
	if err := dxvkDLLs(tmp, source); err != nil {
		return err
	}
	if err := save(tmp, graphicsFile, Graphics{Version: dxvkVersion, EntryHash: a.SHA256}); err != nil {
		return err
	}
	return unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, filepath.Join(dir, "alternate"), unix.RENAME_NOREPLACE)
}

// Trial runs the registered entry on the separate copy. Only an explicit
// second operation can promote it after the user checks the rendered output.
func (m Manager) Trial(id, source string) error {
	if !filepath.IsAbs(source) {
		return errors.New("请指定已解压 DXVK 目录的绝对路径")
	}
	return m.maintenance(id, func(dir string, a App) error {
		if a.Machine != "x64" && a.Machine != "x86" {
			return errors.New("此 DXVK 包只支持 x86 和 x64 应用")
		}
		if g, err := profile(filepath.Join(dir, "prefix")); err != nil || g != nil {
			return errors.New("当前已启用 DXVK 或配置异常")
		}
		alt := filepath.Join(dir, "alternate")
		if _, err := os.Lstat(alt); os.IsNotExist(err) {
			if err := prepareDXVK(dir, source, a); err != nil {
				return err
			}
		}
		g, err := profile(alt)
		if err != nil || g == nil || g.EntryHash != a.SHA256 {
			return errors.New("副本与应用不匹配，已保留原配置")
		}
		img, err := m.appImage(a, alt)
		if err != nil {
			return err
		}
		g.TrialPassed = false
		if err := save(alt, graphicsFile, g); err != nil {
			return err
		}
		err = m.Runtime.track(dir, alt, activity{Action: "trial"}, func(prefix string) error {
			return m.Runtime.execute(img, prefix, filepath.Dir(img.Path), nil)
		})
		if err != nil {
			return err
		}
		g.TrialPassed = true
		return save(alt, graphicsFile, g)
	})
}

func (m Manager) SwitchGraphics(id string, enable bool) error {
	return m.maintenance(id, func(dir string, a App) error {
		live, alt := filepath.Join(dir, "prefix"), filepath.Join(dir, "alternate")
		if err := realDir(alt); err != nil {
			return errors.New("没有可切换的前缀副本")
		}
		_, err := os.Lstat(filepath.Join(live, graphicsFile))
		if (enable && !os.IsNotExist(err)) || (!enable && err != nil) {
			return errors.New("当前图形配置与请求不符")
		}
		g, err := profile(alt)
		if err != nil {
			return err
		}
		if enable {
			if g == nil || !g.TrialPassed || g.EntryHash != a.SHA256 {
				return errors.New("请先完成 DXVK 试跑")
			}
			if err := dxvkDLLs(alt, ""); err != nil {
				return err
			}
		} else if g != nil {
			return errors.New("副本不是原 Wine 前缀")
		}
		if _, err := m.appImage(a, alt); err != nil {
			return err
		}
		return unix.Renameat2(unix.AT_FDCWD, live, unix.AT_FDCWD, alt, unix.RENAME_EXCHANGE)
	})
}

type GraphicsState struct {
	Backend     string `json:"backend"`
	Version     string `json:"version,omitempty"`
	CanEnable   bool   `json:"canEnable"`
	CanRollback bool   `json:"canRollback"`
}

// Report configuration, not whether a GPU or an application is rendering.
func (m Manager) Graphics(id string) (GraphicsState, error) {
	a, err := m.load(id)
	if err != nil {
		return GraphicsState{}, err
	}
	dir := m.dir(id)
	g, err := gate(dir)
	if err != nil {
		return GraphicsState{}, err
	}
	defer g.Close()
	live := filepath.Join(dir, "prefix")
	alt := filepath.Join(dir, "alternate")
	if err := realDir(live); err != nil {
		return GraphicsState{}, err
	}
	active, err := profile(live)
	if err != nil {
		return GraphicsState{}, err
	}
	out := GraphicsState{Backend: "wine"}
	if active != nil {
		out.Backend = "dxvk"
		out.Version = active.Version
	}
	if _, err := os.Lstat(alt); os.IsNotExist(err) {
		return out, nil
	}
	if err := realDir(alt); err != nil {
		return out, err
	}
	backup, err := profile(alt)
	if err != nil {
		return out, err
	}
	out.CanEnable = active == nil && backup != nil && backup.TrialPassed && backup.EntryHash == a.SHA256
	out.CanRollback = active != nil && backup == nil
	return out, nil
}
