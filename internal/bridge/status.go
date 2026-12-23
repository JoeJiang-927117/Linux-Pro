package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type activity struct {
	Action string `json:"action,omitempty"`
	Name   string `json:"name,omitempty"`
}

type sessionOwner struct {
	Activity  activity `json:"activity,omitempty"`
	Runtime   Runtime  `json:"runtime"`
	Stoppable bool     `json:"stoppable"`
	PID       int      `json:"launcherPid"`
	Start     uint64   `json:"startTicks"`
	Finished  int64    `json:"finished,omitempty"`
}

type Status struct {
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	LastWait int64  `json:"lastWait,omitempty"`
}

var errZombie = errors.New("进程已结束")

func processStart(pid int) (uint64, error) {
	// Always name the thread-group leader. Under qemu-user, opening the
	// current process's /proc/<pid>/stat may return the calling thread's
	// start time instead, which changes as a goroutine moves between threads.
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/stat", pid, pid))
	if err != nil {
		return 0, err
	}
	// comm may itself contain spaces or ')'. Field 22 is starttime.
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return 0, errors.New("无法核对进程")
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) > 0 && fields[0] == "Z" {
		return 0, errZombie
	}
	if len(fields) < 20 {
		return 0, errors.New("无法核对进程")
	}
	return strconv.ParseUint(fields[19], 10, 64)
}

func readOwner(dir string) (sessionOwner, error) {
	var owner sessionOwner
	data, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		return owner, err
	}
	err = json.Unmarshal(data, &owner)
	return owner, err
}

// Status reports the launcher's session, never a zero-process or PSS claim.
// A crashed launcher can leave a live wineserver and an unlocked lock file.
func (m Manager) Status(id string) (Status, error) {
	unknown := Status{State: "unknown"}
	if !appID.MatchString(id) {
		return unknown, errors.New("无效应用 ID")
	}
	dir := m.dir(id)
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return unknown, err
	}
	defer lock.Close()
	lockErr := unix.Flock(int(lock.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	owner, err := readOwner(dir)
	if err != nil {
		return unknown, nil
	}
	if lockErr == nil && owner.Finished > 0 {
		return Status{State: "idle", LastWait: owner.Finished}, nil
	}
	if errors.Is(lockErr, unix.EWOULDBLOCK) && owner.Finished == 0 && owner.Start != 0 {
		start, err := processStart(owner.PID)
		if err == nil && start == owner.Start {
			return Status{State: "busy"}, nil
		}
	}
	return unknown, nil
}
