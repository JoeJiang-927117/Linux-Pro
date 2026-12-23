package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/JoeJiang-927117/Linux-Pro/internal/bridge"
)

// Change only the current user's PE association, and only on explicit request.
func setDefault(m bridge.Manager) error {
	const mime = "application/vnd.microsoft.portable-executable"
	for _, bin := range []string{"xdg-mime", "felix-bridge", "zenity"} {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("请先将 %s 安装到桌面 PATH", bin)
		}
	}
	if err := m.Desktop(); err != nil {
		return err
	}
	if err := exec.Command("xdg-mime", "default", bridge.HandlerID, mime).Run(); err != nil {
		return errors.New("无法设置当前用户的 PE 默认打开方式")
	}
	out, err := exec.Command("xdg-mime", "query", "default", mime).Output()
	if err != nil || strings.TrimSpace(string(out)) != bridge.HandlerID {
		return errors.New("无法确认 PE 关联，请在文件管理器中检查默认打开方式")
	}
	return nil
}

func requestStop(m bridge.Manager, id string) (bridge.Status, error) {
	s, err := m.ConfirmStop(id, func(name string) error {
		_, err := zenity("--question", "--no-markup", "--default-cancel", "--title=FelixBridge",
			"--text=请求退出 "+name+"？\n请先保存工作。同一环境中的其他窗口和托盘任务也会收到退出请求。",
			"--ok-label=请求退出", "--cancel-label=取消")
		return err
	})
	if err == nil && s.Reason == "check-application" {
		_, err = zenity("--info", "--no-markup", "--title=FelixBridge", "--text=应用尚未退出，请检查窗口内的保存提示。")
	}
	return s, err
}

func manage(m bridge.Manager) (any, error) {
	tasks, err := m.Tasks()
	if err != nil {
		return nil, err
	}
	if len(tasks) > 0 {
		args := []string{"--list", "--title=Windows 应用", "--width=550", "--height=420",
			"--column=ID", "--column=应用", "--column=状态", "--column=操作", "--hide-column=1", "--print-column=1",
			"--ok-label=继续", "--cancel-label=关闭", "--extra-button=打开 EXE"}
		for _, t := range tasks {
			state, action := "未核实", "检查状态"
			switch t.State {
			case "idle":
				state, action = "空闲", "启动"
			case "busy":
				state, action = "运行中", "查看提示"
				if t.Action == "installing" {
					state = "安装中"
				}
				if t.Action == "trial" {
					state = "图形试跑中"
				}
				if t.CanStop {
					action = "请求退出"
				}
			}
			// Keep row text separate from Zenity options, even for leading '-'.
			args = append(args, t.ID, "  "+t.Name, state, action)
		}
		id, err := zenity(args...)
		if id != "打开 EXE" {
			if err != nil {
				return nil, err
			}
			for _, t := range tasks {
				if t.ID != id {
					continue
				}
				if t.State == "idle" {
					return nil, m.Run(id)
				}
				if t.CanStop {
					return requestStop(m, id)
				}
				return nil, errors.New("请检查该应用窗口或 Wine 会话，暂时无法从这里操作")
			}
			return nil, cancel
		}
	}
	path, err := zenity("--file-selection", "--title=打开 Windows 应用", "--file-filter=Windows | *.exe *.EXE")
	if err != nil {
		return nil, err
	}
	return openApp(m, path, false)
}

func openApp(m bridge.Manager, path string, install bool) (bridge.App, error) {
	a, err := m.Open(path, install, dialog{})
	if errors.Is(err, chooseInstall) {
		return m.Open(path, true, dialog{})
	}
	return a, err
}
