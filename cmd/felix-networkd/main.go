// felix-networkd serves a single authorized desktop owner on the system bus.
package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/user"
	"strconv"

	"github.com/JoeJiang-927117/Linux-Pro/internal/network"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

const (
	busName = "org.felixbridge.Network1"
	path    = dbus.ObjectPath("/org/felixbridge/Network1")
)

type api struct {
	manager   *network.Manager
	authorize func(dbus.Sender) bool
}

func activeOwner(conn *dbus.Conn, owner uint32) func(dbus.Sender) bool {
	return func(sender dbus.Sender) bool {
		var uid uint32
		if conn.BusObject().Call("org.freedesktop.DBus.GetConnectionUnixUser", 0, string(sender)).Store(&uid) != nil || uid != owner {
			return false
		}
		const login = "org.freedesktop.login1"
		var userPath dbus.ObjectPath
		if conn.Object(login, "/org/freedesktop/login1").Call(login+".Manager.GetUser", 0, uid).Store(&userPath) != nil {
			return false
		}
		state, err := conn.Object(login, userPath).GetProperty(login + ".User.State")
		return err == nil && state.Value() == "active"
	}
}

func failure(err error) *dbus.Error {
	if err == nil {
		return nil
	}
	// All manager errors are fixed identifiers, never raw OS or provider errors.
	return dbus.NewError(busName+".Error."+err.Error(), []any{err.Error()})
}

var denied = failure(errors.New("AccessDenied"))

func reply(value any, err error) (string, *dbus.Error) {
	if err != nil {
		return "", failure(err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", failure(errors.New("EncodingFailed"))
	}
	return string(data), nil
}

func (a *api) PreviewLocal(sender dbus.Sender, data []byte) (string, *dbus.Error) {
	if !a.authorize(sender) {
		return "", denied
	}
	return reply(a.manager.PreviewLocal(data))
}
func (a *api) PreviewURL(sender dbus.Sender, raw string) (string, *dbus.Error) {
	if !a.authorize(sender) {
		return "", denied
	}
	return reply(a.manager.PreviewURL(raw))
}
func (a *api) Refresh(sender dbus.Sender) (string, *dbus.Error) {
	if !a.authorize(sender) {
		return "", denied
	}
	return reply(a.manager.Refresh())
}
func (a *api) Apply(sender dbus.Sender, token string) *dbus.Error {
	if !a.authorize(sender) {
		return denied
	}
	return failure(a.manager.Apply(token))
}
func (a *api) Connect(sender dbus.Sender, name, scope string) *dbus.Error {
	if !a.authorize(sender) {
		return denied
	}
	return failure(a.manager.Connect(name, scope))
}
func (a *api) Disconnect(sender dbus.Sender) *dbus.Error {
	if !a.authorize(sender) {
		return denied
	}
	return failure(a.manager.Disconnect())
}
func (a *api) Status(sender dbus.Sender) (string, *dbus.Error) {
	if !a.authorize(sender) {
		return "", denied
	}
	return reply(a.manager.Status(), nil)
}

func export(conn *dbus.Conn, a *api) error {
	if err := conn.Export(a, path, busName); err != nil {
		return err
	}
	info := introspect.NewIntrospectable(&introspect.Node{Name: string(path), Interfaces: []introspect.Interface{
		{Name: busName, Methods: introspect.Methods(a)},
	}})
	if err := conn.Export(info, path, "org.freedesktop.DBus.Introspectable"); err != nil {
		return err
	}
	r, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		return errors.New("cannot own service name")
	}
	return nil
}

func main() {
	owner, err := user.Lookup(os.Getenv("FELIX_OWNER"))
	if err != nil {
		log.Fatal("configure FELIX_OWNER")
	}
	uid, err := strconv.ParseUint(owner.Uid, 10, 32)
	if err != nil || uid == 0 {
		log.Fatal("invalid desktop owner")
	}
	core, err := network.NewMihomo(os.Getenv("FELIX_PROBE_URL"))
	if err != nil {
		log.Fatal("invalid HTTPS probe")
	}
	m, err := network.NewManager("/var/lib/felix-network/snapshot.json", core)
	if err != nil {
		log.Fatal(err)
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		log.Fatal("system bus unavailable")
	}
	defer conn.Close()
	if err := export(conn, &api{m, activeOwner(conn, uint32(uid))}); err != nil {
		log.Fatal(err)
	}
	<-conn.Context().Done()
}
