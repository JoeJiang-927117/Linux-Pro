package bridge

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Result struct {
	Test     string `json:"test"`
	SHA256   string `json:"sha256,omitempty"`
	Expected string `json:"expected,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Passed   bool   `json:"passed"`
	Reason   string `json:"reason,omitempty"`
}

type capture struct {
	buf      bytes.Buffer
	overflow bool
}

func (c *capture) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > 65536 {
		c.overflow = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *capture) matches(marker string) bool {
	if c.overflow {
		return false
	}
	for _, line := range strings.Split(c.buf.String(), "\n") {
		if strings.TrimSuffix(line, "\r") == marker {
			return true
		}
	}
	return false
}

func (m Manager) Probe(path, machine string) Result {
	result := Result{Test: machine, Expected: "FELIX-BRIDGE-" + machine}
	img, err := Inspect(path)
	result.SHA256 = img.SHA256
	if err == nil && (img.Machine != machine || img.Subsystem != "console" || img.Managed) {
		err = errors.New("自检程序必须是指定架构的原生控制台程序")
	}
	if err == nil {
		err = m.Runtime.Check(img)
	}
	if err == nil {
		err = m.Runtime.session(filepath.Join(m.Base, "diagnostics", machine), func(prefix string) error {
			var out capture
			if err := m.Runtime.execute(img, prefix, filepath.Dir(img.Path), &out); err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					code := exit.ExitCode()
					result.ExitCode = &code
				}
				return err
			}
			result.ExitCode = new(int)
			if !out.matches(result.Expected) {
				return errors.New("缺少完整的预期输出行")
			}
			return nil
		})
	}
	if err != nil {
		result.Reason = err.Error()
	} else {
		result.Passed = true
	}
	return result
}

const csvName = "零件 01.csv"
const csvData = "传动轴,45 号钢,12.50\r\n"

func checkArchive(path string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) != 1 || z.File[0].Name != csvName || !z.File[0].Mode().IsRegular() || z.File[0].UncompressedSize64 != uint64(len(csvData)) {
		return errors.New("ZIP 文件数量、名称、类型或大小不符")
	}
	f, err := z.File[0].Open()
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(len(csvData)+1)))
	if err != nil || string(b) != csvData {
		return errors.New("ZIP 独立读取校验失败")
	}
	return nil
}

func (m Manager) Verify7z(path string) error {
	img, err := Inspect(path)
	if err != nil {
		return err
	}
	if img.Machine != "x64" || img.Subsystem != "console" {
		return errors.New("要求 Windows x64 控制台版 7z.exe")
	}
	if err := m.Runtime.Check(img); err != nil {
		return err
	}
	return m.Runtime.session(filepath.Join(m.Base, "diagnostics", "7z"), func(prefix string) error {
		dir, err := os.MkdirTemp("", "Felix 测试 (7z)-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		if err := os.WriteFile(filepath.Join(dir, csvName), []byte(csvData), 0600); err != nil {
			return err
		}
		if err := m.Runtime.execute(img, prefix, dir, nil, "a", "-tzip", "-mcu=on", "sample.zip", csvName); err != nil {
			return fmt.Errorf("压缩: %w", err)
		}
		if err := checkArchive(filepath.Join(dir, "sample.zip")); err != nil {
			return err
		}
		if err := m.Runtime.execute(img, prefix, dir, nil, "x", "sample.zip", "-oout", "-y"); err != nil {
			return fmt.Errorf("解压: %w", err)
		}
		files, err := os.ReadDir(filepath.Join(dir, "out"))
		if err != nil || len(files) != 1 || files[0].Name() != csvName || !files[0].Type().IsRegular() {
			return errors.New("解压文件清单不符")
		}
		data, err := os.ReadFile(filepath.Join(dir, "out", csvName))
		if err != nil || string(data) != csvData {
			return errors.New("解压数据不符")
		}
		return nil
	})
}
