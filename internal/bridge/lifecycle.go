package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"golang.org/x/sys/unix"
)

var errBusy = errors.New("应用仍在运行或等待用户操作")
var errUnknown = errors.New("不能确认该前缀已空闲，请检查 Wine 会话")

func realDir(path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return errors.New("目录不存在或包含符号链接")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return errors.New("不是有效的目录")
	}
	return nil
}

func exclusive(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errBusy
		}
		return nil, err
	}
	return f, nil
}

// This gate lives outside the directory that can be moved on uninstall.
// Starting a session takes it only until the long-lived prefix lock is held.
// A stop request holds the gate so it cannot race into the next session.
func gate(dir string) (*os.File, error) {
	parent := filepath.Dir(dir)
	if err := realDir(parent); err != nil {
		return nil, err
	}
	return exclusive(filepath.Join(parent, "."+filepath.Base(dir)+".gate"))
}

func lockSession(dir string, create bool) (*os.File, error) {
	if create {
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return nil, err
		}
	}
	g, err := gate(dir)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	if create {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	if err = realDir(dir); err != nil {
		return nil, err
	}
	return exclusive(filepath.Join(dir, "lock"))
}

func (r Runtime) idle(prefix string) error {
	if err := realDir(prefix); err != nil {
		return err
	}
	if r.Server == "" || os.Geteuid() == 0 {
		return errUnknown
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.commandContext(ctx, prefix, prefix, r.Server, "-w").Run(); err != nil {
		if ctx.Err() != nil {
			return errBusy
		}
		return errUnknown
	}
	return nil
}

// Only a verified active launcher may receive a graceful end-session request.
// Never signal a process by PID/name or use wineboot's force or kill options.
func (m Manager) Stop(id string) (Status, error) {
	return m.stop(id, nil)
}

// The gate keeps a confirmation for this session from reaching a later launch.
func (m Manager) ConfirmStop(id string, confirm func(string) error) (Status, error) {
	return m.stop(id, confirm)
}

func (m Manager) stop(id string, confirm func(string) error) (Status, error) {
	unknown := Status{State: "unknown"}
	if !appID.MatchString(id) {
		return unknown, errors.New("无效应用 ID")
	}
	dir := m.dir(id)
	g, err := gate(dir)
	if err != nil {
		return unknown, err
	}
	defer g.Close()
	if err := realDir(dir); err != nil {
		return unknown, err
	}
	s, err := m.Status(id)
	if err != nil || s.State == "idle" {
		return s, err
	}
	if s.State != "busy" || os.Geteuid() == 0 {
		return unknown, errUnknown
	}
	owner, err := readOwner(dir)
	if err != nil || !owner.Stoppable || owner.Runtime != m.Runtime || m.Runtime.Wine == "" {
		return unknown, errUnknown
	}
	prefix := filepath.Join(dir, "prefix")
	if err := realDir(prefix); err != nil {
		return unknown, err
	}
	if confirm != nil {
		name := owner.Activity.Name
		if name == "" {
			a, err := m.load(id)
			if err != nil {
				return unknown, err
			}
			name = a.Name
		}
		if err := confirm(name); err != nil {
			return s, err
		}
	}
	// Do not bootstrap an idle server just to ask it to exit.
	if err := m.Runtime.idle(prefix); !errors.Is(err, errBusy) {
		if err != nil {
			return unknown, err
		}
		return m.Status(id)
	}
	current, err := m.Status(id)
	if err != nil || current.State == "idle" {
		return current, err
	}
	if current.State != "busy" {
		return unknown, errUnknown
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := m.Runtime.commandContext(ctx, prefix, prefix, m.Runtime.Wine, `C:\windows\system32\wineboot.exe`, "--end-session")
	err = cmd.Run()
	current, statusErr := m.Status(id)
	if statusErr != nil || current.State == "idle" {
		return current, statusErr
	}
	if current.State != "busy" {
		return unknown, errUnknown
	}
	if err != nil {
		var exit *exec.ExitError
		if ctx.Err() == nil && !errors.As(err, &exit) {
			return current, errors.New("无法发出退出请求")
		}
		return Status{State: "waiting", Reason: "check-application"}, nil
	}
	return Status{State: "waiting"}, nil
}

type Removal struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Installed         bool   `json:"installed"`
	IncludesAlternate bool   `json:"includesAlternate"`
	Action            string `json:"action"`
	Confirmation      string `json:"confirmation"`
}

func (m Manager) PreviewRemoval(id string) (Removal, error) {
	a, err := m.load(id)
	if err != nil {
		return Removal{}, err
	}
	dir := m.dir(id)
	if err := realDir(dir); err != nil {
		return Removal{}, err
	}
	_, err = os.Lstat(filepath.Join(dir, "alternate"))
	if err != nil && !os.IsNotExist(err) {
		return Removal{}, err
	}
	alt := err == nil
	data, _ := json.Marshal(a)
	owner, err := readOwner(dir)
	if err != nil {
		return Removal{}, errUnknown
	}
	key := sha256.Sum256(append(data, fmt.Sprintf(":%t:%d:%d", alt, owner.PID, owner.Start)...))
	return Removal{ID: id, Name: a.Name, Installed: a.Installed, IncludesAlternate: alt, Action: "archive-app-and-prefixes", Confirmation: fmt.Sprintf("%x", key)}, nil
}

func (m Manager) maintenance(id string, fn func(dir string, a App) error) error {
	if !appID.MatchString(id) {
		return errors.New("无效应用 ID")
	}
	dir := m.dir(id)
	g, err := gate(dir)
	if err != nil {
		return err
	}
	defer g.Close()
	if err := realDir(dir); err != nil {
		return err
	}
	lock, err := exclusive(filepath.Join(dir, "lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	a, err := m.load(id)
	if err != nil {
		return err
	}
	if a.Runtime.Server != m.Runtime.Server || a.Runtime.Wine != m.Runtime.Wine {
		return errors.New("请恢复登记时的 Wine 环境")
	}
	if err := m.Runtime.idle(filepath.Join(dir, "prefix")); err != nil {
		return err
	}
	alt := filepath.Join(dir, "alternate")
	if _, err := os.Lstat(alt); !os.IsNotExist(err) {
		if err := m.Runtime.idle(alt); err != nil {
			return err
		}
	}
	return fn(dir, a)
}

type Archive struct {
	RestoreKey string `json:"restoreKey"`
}

func (m Manager) Uninstall(id, confirmation string) (Archive, error) {
	var result Archive
	err := m.maintenance(id, func(dir string, a App) error {
		preview, err := m.PreviewRemoval(id)
		if err != nil {
			return err
		}
		if confirmation != preview.Confirmation {
			return errors.New("确认码无效或应用已变化，请重新预览")
		}
		removed := filepath.Join(m.Base, "removed")
		if err := os.MkdirAll(removed, 0700); err != nil {
			return err
		}
		if err := realDir(removed); err != nil {
			return err
		}
		key := fmt.Sprintf("%s-%d", id, time.Now().UnixNano())
		if err := unix.Renameat2(unix.AT_FDCWD, dir, unix.AT_FDCWD, filepath.Join(removed, key), unix.RENAME_NOREPLACE); err != nil {
			return err
		}
		result.RestoreKey = key
		return nil
	})
	return result, err
}

var archiveKey = regexp.MustCompile("^[a-f0-9]{32}-[0-9]{1,20}$")

func (m Manager) Restore(key string) error {
	if !archiveKey.MatchString(key) {
		return errors.New("无效恢复标识")
	}
	src := filepath.Join(m.Base, "removed", key)
	if err := realDir(src); err != nil {
		return err
	}
	dir := m.dir(key[:32])
	g, err := gate(dir)
	if err != nil {
		return err
	}
	defer g.Close()
	return unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dir, unix.RENAME_NOREPLACE)
}
