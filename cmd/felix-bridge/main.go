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
	value, err := dispatch(m, args)
	if err == nil {
		var id string
		switch v := value.(type) {
		case bridge.App:
			id = v.ID
		case bridge.Archive:
			id = args[1]
		}
		if len(args) == 2 && args[0] == "restore" {
			id, _, _ = strings.Cut(args[1], "-")
		}
		if id != "" {
			// The application operation has already committed. Preserve its
			// result (especially restoreKey) even if a shortcut was customized.
			if e := m.SyncMenu(id); e != nil {
				fmt.Fprintln(os.Stderr, "菜单未同步，请检查后运行 felix-bridge desktop。", e)
			}
		}
	}
	return value, err
}

func dispatch(m bridge.Manager, args []string) (any, error) {
	if (len(args) == 3 || (len(args) == 4 && args[3] == "--tap")) && args[0] == "test-tablet" && args[1] == "--trusted" {
		r := m.TabletProbe(args[2], len(args) == 4)
		if !r.Passed {
			return r, errors.New("平板窗口测试未通过")
		}
		return r, nil
	}
	switch len(args) {
	case 1:
		switch args[0] {
		case "desktop":
			return nil, m.Desktop()
		case "tasks":
			return m.Tasks()
		case "manage":
			return manage(m)
		case "apps":
			return m.Apps()
		}
	case 2:
		switch args[0] {
		case "doctor":
			if args[1] == "--desktop" {
				return m.CheckDesktop(), nil
			}
		case "open", "install":
			return openApp(m, args[1], args[0] == "install")
		case "desktop":
			if args[1] == "--default" {
				return nil, setDefault(m)
			}
		case "request-stop":
			return requestStop(m, args[1])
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
		case "run", "launch":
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
	return nil, errors.New("用法: felix-bridge doctor [--desktop] | inspect FILE | desktop [--default] | manage | tasks | open FILE | install FILE | apps | run ID | launch ID | request-stop ID | relink ID FILE | status ID | stop ID | report ID | monitor ID COUNT | uninstall ID [--confirm CODE] | restore KEY | graphics ID | graphics ID trial DIR | graphics ID enable | graphics ID rollback | test --trusted X86 X64 | test-tablet --trusted TABLET.EXE [--tap] | verify-7z --trusted 7Z.EXE")
}

func main() {
	args := os.Args[1:]
	value, err := run(args)
	if errors.Is(err, cancel) {
		return
	}
	if value != nil && (err == nil || args[0] == "test" || args[0] == "test-tablet") {
		json.NewEncoder(os.Stdout).Encode(value)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if len(args) > 0 {
			switch args[0] {
			case "open", "install", "relink", "manage", "launch", "request-stop":
				zenity("--error", "--no-markup", "--title=FelixBridge", "--text="+err.Error())
			}
		}
		os.Exit(1)
	}
}
