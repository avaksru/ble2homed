// Package proxydiscovery finds ESPHome Bluetooth proxies over mDNS
// (_esphomelib._tcp) and keeps an advertisement source for each of them.
package proxydiscovery

import (
	"net"
	"strconv"
	"strings"
)

// Service is the mDNS service type ESPHome devices announce.
const Service = "_esphomelib._tcp"

// Entry is one resolved mDNS service instance, as a Browser returns it.
type Entry struct {
	Name string   // full instance name, "xzg-210f._esphomelib._tcp.local."
	Host string   // target of the SRV record, "XZG-210F.local."
	IPv4 net.IP   // address from the A record
	Port int      // port from the SRV record
	TXT  []string // "key=value" strings of the TXT record
}

// Node is an ESPHome device described by its mDNS announcement.
type Node struct {
	Name         string // mDNS instance name (the ESPHome node name)
	Host         string // host name without the trailing dot
	Addr         string // IPv4 address
	Port         int
	FriendlyName string
	MAC          string // network MAC, lower case hex without separators
	Version      string
	Platform     string
	Board        string
	// Encrypted is set when the device announces api_encryption: its API
	// only accepts Noise-encrypted connections.
	Encrypted bool
}

// Key identifies the node across address changes: its MAC address when it
// announces one, else its name.
func (n Node) Key() string {
	if n.MAC != "" {
		return n.MAC
	}
	return strings.ToLower(n.Name)
}

// ParseEntry turns a resolved entry into a node. It reports false for an
// entry of another service or without a usable address.
func ParseEntry(e Entry) (Node, bool) {
	name, ok := instanceName(e.Name)
	if !ok || name == "" {
		return Node{}, false
	}
	ip := e.IPv4.To4()
	if ip == nil || ip.IsUnspecified() || e.Port < 1 || e.Port > 65535 {
		return Node{}, false
	}
	n := Node{
		Name: name,
		Host: strings.TrimSuffix(e.Host, "."),
		Addr: ip.String(),
		Port: e.Port,
	}
	for _, kv := range e.TXT {
		k, v, _ := strings.Cut(kv, "=")
		switch strings.ToLower(k) {
		case "friendly_name":
			n.FriendlyName = v
		case "mac":
			n.MAC = NormalizeMAC(v)
		case "version":
			n.Version = v
		case "platform":
			n.Platform = v
		case "board":
			n.Board = v
		case "api_encryption":
			n.Encrypted = v != ""
		}
	}
	return n, true
}

// instanceName extracts the instance label from
// "<instance>._esphomelib._tcp.<domain>." and undoes the DNS escaping.
func instanceName(full string) (string, bool) {
	i := strings.Index(strings.ToLower(full), "."+Service+".")
	if i < 0 {
		return "", false
	}
	return unescape(full[:i]), true
}

// unescape undoes the presentation-format escapes of a DNS label:
// "\." or "\ " and "\DDD" (decimal).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		if i+3 < len(s) && isDigits(s[i+1:i+4]) {
			if v, err := strconv.Atoi(s[i+1 : i+4]); err == nil && v < 256 {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i+1])
		i++
	}
	return b.String()
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// NormalizeMAC makes MAC addresses comparable: lower-case hex without
// ':', '-' or '.' separators. Anything else than 12 hex digits gives "".
func NormalizeMAC(s string) string {
	s = strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(s)))
	if len(s) != 12 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return s
}
