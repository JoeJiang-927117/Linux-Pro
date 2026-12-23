package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	binary        = "/usr/local/bin/mihomo"
	runtimeConfig = "/run/felix-network/config.yaml"
)

type Mihomo struct {
	probe  string
	scope  string
	secret string
}

func NewMihomo(probe string) (*Mihomo, error) {
	if probe != "" {
		if _, err := httpsURL(probe); err != nil {
			return nil, err
		}
	}
	return &Mihomo{probe: probe}, nil
}

func (c *Mihomo) Check(nodes []node) error {
	if _, err := os.Stat(binary); err != nil {
		return errors.New("CoreMissing")
	}
	return checkConfig(binary, config(nodes, "proxy", randomID()))
}

// Run the parser without access to the live core's work directory. Never
// forward core output: parsing diagnostics can include the original YAML.
func checkConfig(bin string, data []byte) error {
	dir, err := os.MkdirTemp("", "felix-check-")
	if err != nil {
		return errStorage
	}
	defer os.RemoveAll(dir)
	if os.WriteFile(filepath.Join(dir, "config.yaml"), data, 0600) != nil {
		return errStorage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, bin, "-d", dir, "-t").Run() != nil {
		return errors.New("CoreRejected")
	}
	return nil
}

func service(action, scope string) error {
	unit := "felix-network.service"
	if scope == "proxy" {
		unit = "felix-network-proxy.service"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-ask-password", action, unit).Run()
}

func (c *Mihomo) Start(n node, scope string) error {
	if c.probe == "" {
		return errors.New("ProbeNotConfigured")
	}
	if scope == "tun" {
		info, err := os.Stat("/dev/net/tun")
		if err != nil || info.Mode()&os.ModeCharDevice == 0 {
			return errors.New("TunUnavailable")
		}
		if _, err := net.InterfaceByName(tunDevice); err == nil {
			return errors.New("TunInUse")
		}
	}
	c.secret = randomID()
	data := config([]node{n}, scope, c.secret)
	if err := checkConfig(binary, data); err != nil {
		return err
	}
	if err := writeAtomic(runtimeConfig, data, 0640); err != nil {
		return err
	}
	c.scope = scope
	if service("start", scope) != nil {
		return errors.New("StartFailed")
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if c.ready() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("CoreUnavailable")
}

func (c *Mihomo) Stop() error {
	if c.scope == "" {
		return nil
	}
	if service("stop", c.scope) != nil {
		return errCleanup
	}
	if err := os.Remove(runtimeConfig); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errCleanup
	}
	if c.scope == "tun" {
		if _, err := net.InterfaceByName(tunDevice); err == nil {
			return errCleanup
		}
	}
	c.scope, c.secret = "", ""
	return nil
}

// The controller can be listening well before Mihomo creates its inbound
// socket or TUN interface, particularly during ARM64 cold starts.
func (c *Mihomo) ready() bool {
	switch c.scope {
	case "proxy":
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", mixedPort), 300*time.Millisecond)
		if err != nil {
			return false
		}
		conn.Close()
	case "tun":
		iface, err := net.InterfaceByName(tunDevice)
		if err != nil || iface.Flags&net.FlagUp == 0 {
			return false
		}
	default:
		return false
	}
	client := http.Client{Timeout: 600 * time.Millisecond, CheckRedirect: noRedirect,
		Transport: &http.Transport{DisableKeepAlives: true}}
	req, _ := http.NewRequest("GET", "http://"+controller+"/version", nil)
	req.Header.Set("Authorization", "Bearer "+c.secret)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var v struct{ Version string }
	return resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&v) == nil && v.Version != ""
}

func bindTun(_, _ string, conn syscall.RawConn) error {
	var bindErr error
	err := conn.Control(func(fd uintptr) {
		bindErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, tunDevice)
	})
	if err != nil {
		return err
	}
	return bindErr
}

func (c *Mihomo) Verify() error {
	if c.scope == "" || !c.ready() {
		return errors.New("CoreUnavailable")
	}
	t := &http.Transport{DisableKeepAlives: true}
	switch c.scope {
	case "proxy":
		t.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", mixedPort)})
	case "tun":
		// No fallback to a successful direct request over Wi-Fi.
		t.DialContext = (&net.Dialer{Control: bindTun}).DialContext
	default:
		return errors.New("InvalidScope")
	}
	client := http.Client{Transport: t, Timeout: 6 * time.Second, CheckRedirect: noRedirect}
	resp, err := client.Get(c.probe)
	if err != nil {
		return errors.New("ProbeFailed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return errors.New("ProbeFailed")
	}
	return nil
}
