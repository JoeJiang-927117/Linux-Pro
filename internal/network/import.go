// Package network implements Felix Network's subscription and connection lifecycle.
package network

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const maxBytes = 1 << 20

var (
	errFormat    = errors.New("InvalidSubscription")
	errLimit     = errors.New("ImportLimit")
	errNode      = errors.New("InvalidNode")
	errProtocol  = errors.New("UnsupportedProtocol")
	errOption    = errors.New("UnsupportedOption")
	errDuplicate = errors.New("DuplicateName")
)

type node struct {
	Name    string         `json:"name"`
	Options map[string]any `json:"options"`
}

type rejection struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// Walk the syntax tree before decoding. Aliases, YAML merges, duplicate keys
// and custom tags must not smuggle additional settings into an accepted node.
func checkTree(n *yaml.Node, depth int, budget *int) error {
	*budget--
	if depth > 16 || *budget < 0 {
		return errLimit
	}
	switch n.Kind {
	case yaml.MappingNode:
		seen := make(map[string]bool)
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || seen[k.Value] {
				return errFormat
			}
			seen[k.Value] = true
		}
	case yaml.DocumentNode, yaml.SequenceNode:
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!str", "!!int", "!!float", "!!bool", "!!null", "!!timestamp":
		default:
			return errFormat
		}
	default:
		return errFormat
	}
	for _, c := range n.Content {
		if err := checkTree(c, depth+1, budget); err != nil {
			return err
		}
	}
	return nil
}

func parse(data []byte) ([]node, []rejection, error) {
	if len(data) > maxBytes {
		return nil, nil, errLimit
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if dec.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode ||
		dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, nil, errFormat
	}
	budget := 40000
	if err := checkTree(&doc, 0, &budget); err != nil {
		return nil, nil, err
	}
	fields := doc.Content[0].Content
	var list *yaml.Node
	for i := 0; i < len(fields); i += 2 {
		if fields[i].Value == "proxies" {
			list = fields[i+1]
		}
	}
	if list == nil || list.Kind != yaml.SequenceNode {
		return nil, nil, errFormat
	}
	if len(list.Content) > 512 {
		return nil, nil, errLimit
	}
	nodes := []node{}
	skipped := []rejection{}
	seen := map[string]bool{}
	for i, entry := range list.Content {
		n, err := parseNode(entry)
		if err == nil && seen[n.Name] {
			err = errDuplicate
		}
		if err != nil {
			skipped = append(skipped, rejection{i + 1, err.Error()})
			continue
		}
		seen[n.Name] = true
		nodes = append(nodes, n)
	}
	return nodes, skipped, nil
}

var (
	label = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	uuid  = regexp.MustCompile(`^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$`)
)

func validHost(s string) bool {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Zone() == ""
	}
	if len(s) > 253 {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

func parseNode(entry *yaml.Node) (node, error) {
	if entry.Kind != yaml.MappingNode {
		return node{}, errNode
	}
	f := map[string]string{}
	for i := 0; i < len(entry.Content); i += 2 {
		v := entry.Content[i+1]
		if v.Kind != yaml.ScalarNode || v.Tag == "!!null" || len(v.Value) > 4096 ||
			strings.IndexFunc(v.Value, unicode.IsControl) >= 0 {
			return node{}, errOption
		}
		f[entry.Content[i].Value] = v.Value
	}
	name := strings.TrimSpace(f["name"])
	port, err := strconv.ParseUint(f["port"], 10, 16)
	if name == "" || utf8.RuneCountInString(name) > 100 || !validHost(f["server"]) || err != nil || port == 0 {
		return node{}, errNode
	}
	opts := map[string]any{"type": f["type"], "server": f["server"], "port": float64(port)}
	for _, key := range []string{"name", "type", "server", "port"} {
		delete(f, key)
	}
	// Reject transports we cannot faithfully reconstruct. In particular, never
	// silently remove TLS or turn an unsupported plugin into a plain connection.
	allowed := ""
	switch opts["type"] {
	case "ss":
		allowed = "password cipher udp"
		switch f["cipher"] {
		case "aes-128-gcm", "aes-192-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305":
		default:
			return node{}, errOption
		}
		if f["password"] == "" {
			return node{}, errNode
		}
	case "trojan":
		allowed = "password sni udp network skip-cert-verify"
		if f["password"] == "" {
			return node{}, errNode
		}
	case "socks5", "http":
		allowed = "username password tls sni skip-cert-verify"
		if opts["type"] == "socks5" {
			allowed += " udp"
		}
		if (f["password"] == "") != (f["username"] == "") {
			return node{}, errNode
		}
	case "vless", "vmess":
		allowed = "uuid tls servername udp network skip-cert-verify"
		if !uuid.MatchString(f["uuid"]) || f["tls"] != "true" {
			return node{}, errNode
		}
		if opts["type"] == "vmess" {
			if f["alterId"] != "0" || f["cipher"] != "auto" {
				return node{}, errOption
			}
			delete(f, "alterId")
			delete(f, "cipher")
			opts["alterId"] = float64(0)
			opts["cipher"] = "auto"
		}
	default:
		return node{}, errProtocol
	}
	for k, v := range f {
		if !slices.Contains(strings.Fields(allowed), k) {
			return node{}, errOption
		}
		switch k {
		case "skip-cert-verify":
			if v != "false" {
				return node{}, errOption
			}
		case "udp", "tls":
			if v != "true" && v != "false" {
				return node{}, errOption
			}
			opts[k] = v == "true"
		case "sni", "servername":
			if !validHost(v) {
				return node{}, errNode
			}
			opts[k] = v
		case "network":
			if v != "tcp" {
				return node{}, errOption
			}
		default:
			opts[k] = v
		}
	}
	return node{name, opts}, nil
}
