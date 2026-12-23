package network

import (
	"encoding/json"
	"fmt"
	"maps"
)

const (
	controller = "127.0.0.1:19090"
	mixedPort  = 17890
	tunDevice  = "felix0"
)

// Mihomo accepts JSON as YAML. Only generated names can appear in rules.
// For live use, expose just the selected node to the core.
func config(nodes []node, scope, secret string) []byte {
	proxies := make([]map[string]any, len(nodes))
	for i, n := range nodes {
		p := maps.Clone(n.Options)
		p["name"] = fmt.Sprintf("Felix-%d", i)
		proxies[i] = p
	}
	rules := []string{
		"IP-CIDR,127.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,172.16.0.0/12,DIRECT,no-resolve",
		"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
		"IP-CIDR6,::1/128,DIRECT,no-resolve",
		"IP-CIDR6,fc00::/7,DIRECT,no-resolve",
		"MATCH,Felix-0",
	}
	cfg := map[string]any{
		"mode": "rule", "log-level": "silent", "allow-lan": false,
		"external-controller": controller, "secret": secret,
		"ipv6": true, "profile": map[string]bool{"store-selected": false},
		"proxies": proxies, "rules": rules,
	}
	if scope == "tun" {
		cfg["tun"] = map[string]any{
			"enable": true, "device": tunDevice, "stack": "system", "auto-route": true,
			"auto-detect-interface": true, "dns-hijack": []string{"any:53", "tcp://any:53"},
		}
		cfg["dns"] = map[string]any{
			"enable": true, "ipv6": true, "enhanced-mode": "redir-host",
			"nameserver": []string{"https://1.1.1.1/dns-query"},
		}
	} else {
		cfg["mixed-port"] = mixedPort
		cfg["bind-address"] = "127.0.0.1"
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		panic(err)
	} // constructed entirely from JSON primitives
	return data
}
