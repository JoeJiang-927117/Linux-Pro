package bridge

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A nil total is unknown. Never turn a failed observation into a zero.
type Report struct {
	Time          int64   `json:"unixMs"`
	State         string  `json:"state"`
	Processes     int     `json:"observedProcesses"`
	UnknownOwners int     `json:"unknownOwners"`
	MissingPSS    int     `json:"missingPss"`
	ObservedPSS   *uint64 `json:"observedPssKiB,omitempty"`
	PSS           *uint64 `json:"pssKiB"`
	Available     *uint64 `json:"memAvailableKiB"`
	Complete      bool    `json:"complete"`
}

func kib(path, field string) *uint64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, field+":") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 || f[2] != "kB" {
			return nil
		}
		n, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			return nil
		}
		return &n
	}
	return nil
}

func belongs(env []byte, dir string) bool {
	for _, item := range bytes.Split(env, []byte{0}) {
		value, ok := bytes.CutPrefix(item, []byte("WINEPREFIX="))
		if ok && (string(value) == filepath.Join(dir, "prefix") || string(value) == filepath.Join(dir, "alternate")) {
			return true
		}
	}
	return false
}

// Follow the exact prefix across forks, including a detached wineserver.
// Only inspect this uid. Do not return command lines, paths or environments.
func (m Manager) Report(id string) (Report, error) {
	s, err := m.Status(id)
	if err != nil {
		return Report{}, err
	}
	dir := m.dir(id)
	owner, err := readOwner(dir)
	if err != nil {
		return Report{}, errUnknown
	}
	res := Report{Time: time.Now().UnixMilli(), State: s.State, Complete: s.State != "unknown", Available: kib("/proc/meminfo", "MemAvailable")}
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return Report{}, errUnknown
	}
	var sum uint64
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil {
			continue
		}
		info, err := p.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			res.Complete = false
			res.UnknownOwners++
			continue
		}
		if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			continue
		}
		start, err := processStart(pid)
		if errors.Is(err, errZombie) || os.IsNotExist(err) {
			continue
		}
		if err != nil {
			res.Complete = false
			res.UnknownOwners++
			continue
		}
		base := fmt.Sprintf("/proc/%d", pid)
		if pid != owner.PID || start != owner.Start || s.State != "busy" {
			env, err := os.ReadFile(filepath.Join(base, "environ"))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				res.Complete = false
				res.UnknownOwners++
				continue
			}
			if !belongs(env, dir) {
				continue
			}
		}
		pss := kib(filepath.Join(base, "smaps_rollup"), "Pss")
		again, err := processStart(pid)
		if err != nil || start != again {
			res.Complete = false
			res.UnknownOwners++
			continue
		}
		res.Processes++
		if pss == nil {
			res.MissingPSS++
			res.Complete = false
		} else {
			sum += *pss
		}
	}
	after, err := m.Status(id)
	last, readErr := readOwner(dir)
	if err != nil || readErr != nil || last != owner || after != s || (s.State == "busy" && res.Processes == 0) {
		res.Complete = false
	}
	if res.Processes > res.MissingPSS {
		res.ObservedPSS = &sum
	}
	if res.Complete {
		res.PSS = &sum
	}
	return res, nil
}
