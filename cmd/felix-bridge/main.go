package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/JoeJiang-927117/Linux-Pro/internal/bridge"
)

var chooseInstall = errors.New("选择安装")
var cancel = errors.New("已取消")

type dialog struct{ relink bool }

func zenity(args ...string) (string, error) {
	out, err := exec.Command("zenity", args...).Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 1 {
			return strings.TrimSuffix(string(out), "\n"), cancel
		}
		return "", errors.New("无法打开确认窗口，请检查 Zenity 和桌面会话")
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (d dialog) Confirm(img bridge.Image, id string, install bool) error {
	action := "直接运行"
	if d.relink {
		action = "确认新入口"
	} else if install {
		action = "安装新应用"
	}
	text := fmt.Sprintf("%s\n%s\n架构 %s (%d 位) · %s\n独立环境 %s\n\nWine 不提供安全沙箱。请只打开可信来源的程序。", filepath.Base(img.Path), img.Path, img.Machine, img.Bits, img.Subsystem, id)
	if img.Managed {
		text += "\n检测到 .NET 元数据，实际运行架构可能不同。"
	}
	args := []string{"--question", "--no-markup", "--default-cancel", "--title=FelixBridge", "--text=" + text, "--ok-label=" + action, "--cancel-label=取消"}
	if !install && !d.relink {
		args = append(args, "--extra-button=安装新应用")
	}
	reply, err := zenity(args...)
	if !install && !d.relink && reply == "安装新应用" {
		return chooseInstall
	}
	return err
}

func (dialog) ChooseMain(drive string) (string, error) {
	return zenity("--file-selection", "--title=选择已安装应用的主程序", "--filename="+drive+"/", "--file-filter=Windows | *.exe *.EXE")
}

func desktop() error {
	base, err := bridge.Base()
	if err != nil {
		return err
	}
	dir := filepath.Join(filepath.Dir(base), "applications")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	const entry = `[Desktop Entry]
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
	path := filepath.Join(dir, "org.felixbridge.Windows.desktop")
	if b, err := os.ReadFile(path); err == nil && string(b) == entry {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(entry)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func run(args []string) (any, error) {
	if len(args) == 1 && args[0] == "doctor" {
		return bridge.Detect(), nil
	}
	if len(args) == 2 && args[0] == "inspect" {
		return bridge.Inspect(args[1])
	}
	base, err := bridge.Base()
	if err != nil {
		return nil, err
	}
	m := bridge.Manager{Base: base, Runtime: bridge.Detect()}
	switch len(args) {
	case 1:
		switch args[0] {
		case "desktop":
			return nil, desktop()
		case "apps":
			return m.Apps()
		}
	case 2:
		switch args[0] {
		case "open", "install":
			a, err := m.Open(args[1], args[0] == "install", dialog{})
			if errors.Is(err, chooseInstall) {
				return m.Open(args[1], true, dialog{})
			}
			return a, err
		case "graphics":
			return m.Graphics(args[1])
		case "stop":
			return m.Stop(args[1])
		case "report":
			return m.Report(args[1])
		case "uninstall":
			return m.PreviewRemoval(args[1])
		case "restore":
			return nil, m.Restore(args[1])
		case "status":
			return m.Status(args[1])
		case "run":
			return nil, m.Run(args[1])
		}
	case 3:
		switch args[0] {
		case "monitor":
			n, err := strconv.Atoi(args[2])
			if err != nil || n < 1 || n > 3600 {
				return nil, errors.New("采样次数应为 1 到 3600")
			}
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for i := 0; i < n; i++ {
				if i > 0 {
					<-ticker.C
				}
				result, err := m.Report(args[1])
				if err != nil {
					return nil, err
				}
				if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
					return nil, err
				}
			}
			return nil, nil
		case "graphics":
			switch args[2] {
			case "enable":
				return nil, m.SwitchGraphics(args[1], true)
			case "rollback":
				return nil, m.SwitchGraphics(args[1], false)
			}
		}
		if args[0] == "relink" {
			return m.Relink(args[1], args[2], dialog{relink: true})
		}
		if args[0] == "verify-7z" && args[1] == "--trusted" {
			if err := m.Verify7z(args[2]); err != nil {
				return nil, err
			}
			return bridge.Result{Test: "verify-7z", Passed: true}, nil
		}
	case 4:
		if args[0] == "uninstall" && args[2] == "--confirm" {
			return m.Uninstall(args[1], args[3])
		}
		if args[0] == "graphics" && args[2] == "trial" {
			return nil, m.Trial(args[1], args[3])
		}
		if args[0] == "test" && args[1] == "--trusted" {
			results := []bridge.Result{m.Probe(args[2], "x86"), m.Probe(args[3], "x64")}
			if !results[0].Passed || !results[1].Passed {
				return results, errors.New("双架构自检未通过")
			}
			return results, nil
		}
	}
	return nil, errors.New("用法: felix-bridge doctor | inspect FILE | desktop | open FILE | install FILE | apps | run ID | relink ID FILE | status ID | stop ID | report ID | monitor ID COUNT | uninstall ID [--confirm CODE] | restore KEY | graphics ID | graphics ID trial DIR | graphics ID enable | graphics ID rollback | test --trusted X86 X64 | verify-7z --trusted 7Z.EXE")
}

func main() {
	args := os.Args[1:]
	value, err := run(args)
	if errors.Is(err, cancel) {
		return
	}
	if value != nil && (err == nil || args[0] == "test") {
		json.NewEncoder(os.Stdout).Encode(value)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if len(args) > 0 && (args[0] == "open" || args[0] == "install" || args[0] == "relink") {
			zenity("--error", "--no-markup", "--title=FelixBridge", "--text="+err.Error())
		}
		os.Exit(1)
	}
}
