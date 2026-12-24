package bridge

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

type App struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Installed bool    `json:"installed"`
	Entry     string  `json:"entry"`
	SHA256    string  `json:"sha256"`
	Machine   string  `json:"machine"`
	Runtime   Runtime `json:"runtime"`
}

// The desktop and CLI share the same approval and launch path.
type UI interface {
	Confirm(img Image, id string, installing bool) error
	ChooseMain(drive string) (string, error)
}

type Manager struct {
	Base    string
	Runtime Runtime
}

var appID = regexp.MustCompile("^[a-f0-9]{32}$")

func (m Manager) dir(id string) string { return filepath.Join(m.Base, "apps", id) }

func (m Manager) load(id string) (App, error) {
	var a App
	if !appID.MatchString(id) {
		return a, errors.New("无效应用 ID")
	}
	data, err := readRecord(filepath.Join(m.dir(id), "app.json"))
	if err != nil {
		return a, err
	}
	if json.Unmarshal(data, &a) != nil || a.ID != id || a.Entry == "" || a.SHA256 == "" {
		return App{}, errors.New("应用登记损坏")
	}
	return a, nil
}

// All metadata is written by atomic rename. Refuse special files and
// excessive sizes so one broken application cannot block or exhaust the Dock.
func readRecord(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, errors.New("应用记录大小或类型异常")
	}
	data := make([]byte, info.Size())
	_, err = io.ReadFull(f, data)
	return data, err
}

func save(dir, name string, a any) error {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".app-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func (m Manager) Apps() ([]App, error) {
	result := []App{}
	dirs, err := os.ReadDir(filepath.Join(m.Base, "apps"))
	if os.IsNotExist(err) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range dirs {
		if !entry.IsDir() || !appID.MatchString(entry.Name()) {
			continue
		}
		a, err := m.load(entry.Name())
		if os.IsNotExist(err) {
			continue
		} // incomplete install
		if err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, nil
}

func installedEntry(drive, path string) (Image, string, error) {
	root, err := filepath.EvalSymlinks(drive)
	if err != nil || root != drive {
		return Image{}, "", errors.New("无效前缀或 C 盘为符号链接")
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Image{}, "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(rel) {
		return Image{}, "", errors.New("主程序必须位于该应用的虚拟 C 盘内")
	}
	base := strings.ToLower(filepath.Base(rel))
	if strings.HasPrefix(base, "unins") || base == "setup.exe" || strings.HasPrefix(base, "unwise") {
		return Image{}, "", errors.New("不能将安装或卸载程序登记为主入口")
	}
	for _, part := range strings.Split(strings.ToLower(rel), "/") {
		if part == "temp" || part == "tmp" || part == "windows" {
			return Image{}, "", errors.New("请选择应用目录内的主程序")
		}
	}
	img, err := Inspect(target)
	return img, rel, err
}

func (m Manager) Open(path string, install bool, ui UI) (App, error) {
	img, err := Inspect(path)
	if err != nil {
		return App{}, err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%t:%s", install, img.Path)))
	id := fmt.Sprintf("%x", sum[:16])
	dir := m.dir(id)
	if err := ui.Confirm(img, id, install); err != nil {
		return App{}, err
	}
	if err := m.Runtime.Check(img); err != nil {
		return App{}, err
	}
	if err := unchanged(img); err != nil {
		return App{}, err
	}
	var a App
	action := "opening"
	if install {
		action = "installing"
	}
	lock, err := lockSession(dir, true)
	if err != nil {
		return App{}, err
	}
	defer lock.Close()
	current, err := m.load(id)
	if err == nil {
		// The original path may be reused after relinking. A new file at
		// that path must not take over the approved registration and prefix.
		if install {
			return App{}, errors.New("该安装器已有登记，请从应用列表启动")
		}
		if current.Installed || current.Entry != img.Path || current.SHA256 != img.SHA256 {
			return App{}, errors.New("原入口已移动或更新，请先通过 relink 核验新文件")
		}
		if !current.Runtime.sameInstallation(m.Runtime) {
			return App{}, errors.New("运行环境与登记时不同，请检查 Wine 和 FEX")
		}
		if err := realDir(filepath.Join(dir, "prefix")); err != nil {
			return App{}, errors.New("原应用环境不可用，请先恢复前缀")
		}
	} else if !os.IsNotExist(err) {
		return App{}, err
	}
	err = m.Runtime.startLocked(dir, activity{Action: action, Name: filepath.Base(img.Path)}, func(prefix string) error {
		if err := m.Runtime.execute(img, prefix, filepath.Dir(img.Path), nil); err != nil {
			return err
		}
		entry := img.Path
		if install {
			if err := m.Runtime.wait(prefix); err != nil {
				return err
			}
			drive := filepath.Join(prefix, "drive_c")
			chosen, err := ui.ChooseMain(drive)
			if err != nil {
				return err
			}
			img, entry, err = installedEntry(drive, chosen)
			if err != nil {
				return err
			}
			if err := m.Runtime.Check(img); err != nil {
				return err
			}
		}
		a = App{ID: id, Name: filepath.Base(entry), Installed: install, Entry: entry, SHA256: img.SHA256, Machine: img.Machine, Runtime: m.Runtime}
		return save(dir, "app.json", a)
	})
	return a, err
}

// Never recreate an archived application or a missing prefix on a stale
// menu click. Recheck the registration under lock before modifying anything.
func (m Manager) registeredSession(a App, action string, fn func(string) error) error {
	dir := m.dir(a.ID)
	lock, err := lockSession(dir, false)
	if err != nil {
		return err
	}
	defer lock.Close()
	if current, err := m.load(a.ID); err != nil || current != a {
		return errors.New("应用登记已变化，请刷新")
	}
	if err := realDir(filepath.Join(dir, "prefix")); err != nil {
		return errors.New("原应用环境不可用，请先恢复前缀")
	}
	return m.Runtime.startLocked(dir, activity{Action: action}, fn)
}

func (m Manager) Run(id string) error {
	a, err := m.load(id)
	if err != nil {
		return err
	}
	img, err := m.appImage(a, filepath.Join(m.dir(id), "prefix"))
	if err != nil {
		return err
	}
	return m.registeredSession(a, "running", func(prefix string) error {
		return m.Runtime.execute(img, prefix, filepath.Dir(img.Path), nil)
	})
}

func (m Manager) appImage(a App, prefix string) (Image, error) {
	if !a.Runtime.sameInstallation(m.Runtime) {
		return Image{}, errors.New("运行环境与登记时不同，请检查 Wine 和 FEX")
	}
	img, err := entryImage(a, prefix)
	if err != nil {
		return img, err
	}
	return img, m.Runtime.Check(img)
}

// Also used when synchronizing icons, without requiring Wine or a display.
func entryImage(a App, prefix string) (Image, error) {
	var img Image
	var err error
	if a.Installed {
		drive := filepath.Join(prefix, "drive_c")
		if !filepath.IsLocal(a.Entry) {
			return img, errors.New("无效的主程序路径")
		}
		img, _, err = installedEntry(drive, filepath.Join(drive, a.Entry))
	} else {
		img, err = Inspect(a.Entry)
	}
	if err != nil {
		return img, err
	}
	if img.SHA256 != a.SHA256 {
		return img, errors.New("已登记程序发生变化，启动已取消，请重新核验")
	}
	return img, nil
}

// Relink preserves the application ID and prefix when an executable moves.
// An installed app must stay in its own drive, even after symlink resolution.
func (m Manager) Relink(id, path string, ui UI) (App, error) {
	a, err := m.load(id)
	if err != nil {
		return App{}, err
	}
	if !a.Runtime.sameInstallation(m.Runtime) {
		return App{}, errors.New("运行环境已变更，不能通过重新定位切换运行时")
	}
	var img Image
	var entry string
	if a.Installed {
		img, entry, err = installedEntry(filepath.Join(m.dir(id), "prefix", "drive_c"), path)
	} else {
		img, err = Inspect(path)
		entry = img.Path
	}
	if err != nil {
		return App{}, err
	}
	if err := ui.Confirm(img, id, false); err != nil {
		return App{}, err
	}
	if err := m.Runtime.Check(img); err != nil {
		return App{}, err
	}
	err = m.registeredSession(a, "relinking", func(prefix string) error {
		if err := unchanged(img); err != nil {
			return err
		}
		g, err := profile(prefix)
		if err != nil {
			return err
		}
		if g != nil && g.EntryHash != img.SHA256 {
			return errors.New("请先回退到 Wine 原前缀，再更换主程序")
		}
		a.Entry, a.Name, a.Machine, a.SHA256 = entry, filepath.Base(entry), img.Machine, img.SHA256
		return save(m.dir(id), "app.json", a)
	})
	return a, err
}
