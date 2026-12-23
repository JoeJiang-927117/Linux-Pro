package bridge

import (
	"os"
	"path/filepath"
)

// Task is a snapshot for a Dock, not a process list. First launches and
// installers can be active before there is an approved menu entry.
type Task struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	DesktopID string `json:"desktopId,omitempty"`
	Icon      string `json:"icon"`
	State     string `json:"state"`
	Action    string `json:"action,omitempty"`
	CanStop   bool   `json:"canStop"`
}

func (m Manager) Tasks() ([]Task, error) {
	tasks := []Task{}
	dirs, err := os.ReadDir(filepath.Join(m.Base, "apps"))
	if os.IsNotExist(err) {
		return tasks, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		id := d.Name()
		if !d.IsDir() || !appID.MatchString(id) {
			continue
		}
		a, err := m.load(id)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		t := Task{ID: id, Name: a.Name, Icon: fallbackIcon, State: "unknown"}
		if a.ID != "" {
			if info, err := os.Lstat(filepath.Join(m.menuDir(), menuID(id))); err == nil && info.Mode().IsRegular() {
				t.DesktopID = menuID(id)
			}
			t.Icon = m.appIcon(a)
		}
		before, readErr := readOwner(m.dir(id))
		s, err := m.Status(id)
		after, lastErr := readOwner(m.dir(id))
		if err == nil && readErr == nil && lastErr == nil && before == after {
			t.State = s.State
			if s.State == "busy" {
				t.Action = before.Activity.Action
				t.CanStop = before.Stoppable && before.Runtime == m.Runtime
				if before.Activity.Name != "" {
					t.Name = before.Activity.Name
				}
			}
		}
		if a.ID == "" && (t.State != "busy" || t.Name == "") {
			continue
		}
		tasks = append(tasks, t)
	}
	return tasks, nil
}
