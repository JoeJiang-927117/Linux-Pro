package network

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var errFetch = errors.New("DownloadFailed")

func httpsURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.User != nil || u.Fragment != "" ||
		!validHost(u.Hostname()) || (u.Port() != "" && u.Port() != "443") {
		return nil, errors.New("InvalidURL")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !public(ip) {
		return nil, errors.New("InvalidURL")
	}
	return u, nil
}

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && ip.As16()[0]>>5 != 1 {
		return false
	} // routable IPv6 2000::/3
	for _, prefix := range specialNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolve once and dial the checked address directly. TLS still verifies the
// original hostname. Ignore environment proxies and refuse all redirects.
func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errFetch
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, errFetch
	}
	for _, ip := range ips {
		if !public(ip) {
			return nil, errFetch
		}
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	for _, ip := range ips {
		c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
	}
	return nil, errFetch
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func download(raw string) ([]byte, error) {
	if _, err := httpsURL(raw); err != nil {
		return nil, err
	}
	return fetch(raw, &http.Transport{DialContext: dialPublic, DisableKeepAlives: true})
}

func fetch(raw string, transport http.RoundTripper) ([]byte, error) {
	client := http.Client{Timeout: 12 * time.Second, CheckRedirect: noRedirect, Transport: transport}
	req, err := http.NewRequest("GET", raw, nil)
	if err != nil {
		return nil, errFetch
	}
	req.Header.Set("User-Agent", "FelixNetwork/1 Mihomo")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errFetch
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "html") {
		return nil, errFetch
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, errFetch
	}
	if len(data) > maxBytes {
		return nil, errLimit
	}
	return data, nil
}
