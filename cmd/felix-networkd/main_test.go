package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JoeJiang-927117/Linux-Pro/internal/network"
	"github.com/godbus/dbus/v5"
)

func TestDesktopBus(t *testing.T) {
	// Never register the production service name on an existing desktop bus.
	if os.Getenv("FELIX_TEST_BUS") != "1" {
		t.Skip("use make test for an isolated D-Bus session")
	}
	server, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	other, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	c, err := network.NewMihomo("")
	if err != nil {
		t.Fatal(err)
	}
	m, err := network.NewManager(filepath.Join(t.TempDir(), "state"), c)
	if err != nil {
		t.Fatal(err)
	}
	name := client.Names()[0]
	if err := export(server, &api{m, func(s dbus.Sender) bool { return string(s) == name }}); err != nil {
		t.Fatal(err)
	}
	obj := client.Object(busName, path)
	var out string
	if err := obj.Call("org.freedesktop.DBus.Introspectable.Introspect", 0).Store(&out); err != nil || !strings.Contains(out, "PreviewLocal") {
		t.Fatal(err, out)
	}
	if err := obj.Call(busName+".Status", 0).Store(&out); err != nil || !strings.Contains(out, "unconfigured") {
		t.Fatal(err, out)
	}
	data := []byte("proxies: [{name: test, type: trojan, server: edge.example, port: 443, password: verysecret}]")
	if err := obj.Call(busName+".PreviewLocal", 0, data).Store(&out); err != nil || !strings.Contains(out, "test") || strings.Contains(out, "verysecret") {
		t.Fatal(err, out)
	}
	if err := obj.Call(busName+".Disconnect", 0).Err; err != nil {
		t.Fatal(err)
	}
	for method, args := range map[string][]any{"Status": {}, "PreviewLocal": {data}, "PreviewURL": {"no"}, "Apply": {"token"}, "Connect": {"a", "tun"}, "Disconnect": {}, "Refresh": {}} {
		err := other.Object(busName, path).Call(busName+"."+method, 0, args...).Err
		if e, ok := err.(dbus.Error); !ok || e.Name != busName+".Error.AccessDenied" {
			t.Fatalf("%s: %v", method, err)
		}
	}
}
