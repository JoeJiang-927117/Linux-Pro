package bridge

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Wine may link its Desktop to the user's Linux desktop on first startup.
// Give installers real, prefix-local shell folders instead. This is in addition
// to disabling winemenubuilder, which exports Linux launchers from .lnk files.
func privateDesktops(prefix string) error {
	u, err := user.Current()
	if err != nil || !filepath.IsLocal(u.Username) || u.Username == "." || strings.ContainsAny(u.Username, `/\`) {
		return errors.New("无法确定 Wine 用户目录")
	}
	if err := realDir(prefix); err != nil {
		return err
	}
	for _, name := range []string{u.Username, "Public"} {
		dir := prefix
		for _, part := range []string{"drive_c", "users", name} {
			dir = filepath.Join(dir, part)
			if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
				return err
			}
			if err := realDir(dir); err != nil {
				return err
			}
		}
		desktop := filepath.Join(dir, "Desktop")
		info, err := os.Lstat(desktop)
		switch {
		case os.IsNotExist(err):
			if err := os.Mkdir(desktop, 0700); err != nil {
				return err
			}
		case err != nil:
			return err
		case info.IsDir():
			continue
		case info.Mode()&os.ModeSymlink != 0:
			// Preserve an existing mapping under a hidden name, without
			// following it or touching any files on the host desktop.
			backup, err := os.MkdirTemp(dir, ".felix-previous-desktop-")
			if err != nil {
				return err
			}
			if err := unix.Renameat2(unix.AT_FDCWD, backup, unix.AT_FDCWD, desktop, unix.RENAME_EXCHANGE); err != nil {
				os.Remove(backup)
				return err
			}
		default:
			return errors.New("Wine 的 Desktop 路径已被文件占用")
		}
	}
	return nil
}
