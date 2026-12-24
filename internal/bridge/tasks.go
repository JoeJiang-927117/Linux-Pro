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
			// A damaged record must not hide other running applications.
			tasks = append(tasks, Task{ID: id, Name: "登记异常 · " + id[:8], Icon: fallbackIcon, State: "unknown"})
			continue
		}
		t := Task{ID: id, Name: a.Name, Icon: fallbackIcon, State: "unknown"}
		if a.ID != "" {
			if info, err := os.Lstat(filepath.Join(m.menuDir(), menuID(id))); err == nil && info.Mode().IsRegular() {
				t.DesktopID = menuID(id)
			}
			t.Icon = m.appIcon(a)
		}
		s, owner, err := m.sessionSnapshot(id)
		if err == nil {
			t.State = s.State
		}
		if t.State == "busy" {
			if last, err := readOwner(m.dir(id)); err != nil || last != owner {
				t.State = "unknown"
			} else {
				t.Action = owner.Activity.Action
				t.CanStop = owner.Stoppable && owner.Runtime == m.Runtime
				if owner.Activity.Name != "" {
					t.Name = owner.Activity.Name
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
