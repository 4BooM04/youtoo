package vpn

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type uciVPNInfo struct {
	Proto    string
	Table    int
	Disabled bool
	IsGLVPN  bool
}

// isVPNClientInterfaceName matches GL.iNet / OpenWrt VPN client interface names
// while explicitly excluding server interfaces (wgserver*, ovpnserver*).
func isVPNClientInterfaceName(name string) bool {
	if strings.HasPrefix(name, "wgclient") {
		rest := strings.TrimPrefix(name, "wgclient")
		if rest == "" {
			return true
		}
		_, err := strconv.Atoi(rest)
		return err == nil
	}
	if strings.HasPrefix(name, "ovpnclient") {
		rest := strings.TrimPrefix(name, "ovpnclient")
		if rest == "" {
			return true
		}
		_, err := strconv.Atoi(rest)
		return err == nil
	}
	return false
}

// parseUCINetworkVPNs parses `uci show network` output to extract GL.iNet VPN client metadata.
func parseUCINetworkVPNs(output string) map[string]uciVPNInfo {
	result := make(map[string]uciVPNInfo)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "network.") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := line[:eq]
		val := strings.Trim(line[eq+1:], "'\"")
		parts := strings.Split(key, ".")
		if len(parts) != 3 {
			continue
		}
		sec := parts[1]
		opt := parts[2]
		info := result[sec]
		switch opt {
		case "proto":
			info.Proto = val
		case "ip4table":
			if tbl, err := strconv.Atoi(val); err == nil && tbl > 0 {
				info.Table = tbl
			}
		case "disabled":
			info.Disabled = (val == "1" || strings.EqualFold(val, "true"))
		case "gl_vpn_instance":
			info.IsGLVPN = (val == "1" || strings.EqualFold(val, "true"))
		}
		result[sec] = info
	}

	filtered := make(map[string]uciVPNInfo)
	for name, info := range result {
		if info.IsGLVPN || info.Proto == "wgclient" || info.Proto == "ovpnclient" || isVPNClientInterfaceName(name) {
			filtered[name] = info
		}
	}
	return filtered
}

func parseDnsmasqPort(content string) int {
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "port=") {
			if p, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "port="))); err == nil && p > 0 {
				return p
			}
		}
	}
	return 0
}

func readDnsmasqPort(iface string) int {
	data, err := os.ReadFile(filepath.Join("/var/etc", "dnsmasq.conf."+iface))
	if err != nil {
		return 0
	}
	return parseDnsmasqPort(string(data))
}

func readUCINetworkVPNs(ctx context.Context) map[string]uciVPNInfo {
	uciCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(uciCtx, "uci", "show", "network").Output()
	if err != nil {
		return nil
	}
	return parseUCINetworkVPNs(string(out))
}

func parseTrailingNumber(name, prefix string) (int, bool) {
	if !strings.HasPrefix(name, prefix) {
		return 0, false
	}
	rest := strings.TrimPrefix(name, prefix)
	if rest == "" {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func naturalCompareInterface(a, b string) bool {
	pa, na := splitAlphaNum(a)
	pb, nb := splitAlphaNum(b)
	if pa != pb {
		// Prefer wgclient* before ovpnclient* and others
		if pa == "wgclient" {
			return true
		}
		if pb == "wgclient" {
			return false
		}
		return pa < pb
	}
	if na >= 0 && nb >= 0 && na != nb {
		return na < nb
	}
	return a < b
}

func splitAlphaNum(s string) (string, int) {
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	if i == len(s) {
		return s, -1
	}
	n, err := strconv.Atoi(s[i:])
	if err != nil {
		return s, -1
	}
	return s[:i], n
}

func assignSlotUID(iface string, baseUID uint32, used map[uint32]bool) uint32 {
	if baseUID == 0 {
		baseUID = 225
	}
	if n, ok := parseTrailingNumber(iface, "wgclient"); ok && n >= 1 && n <= 25 {
		cand := baseUID + uint32(n-1)
		if !used[cand] {
			used[cand] = true
			return cand
		}
	}
	for cand := baseUID + 25; cand < baseUID+200; cand++ {
		if !used[cand] {
			used[cand] = true
			return cand
		}
	}
	return baseUID
}

type discoveredIface struct {
	Name string
	IP   string
}

func listActiveIPv4Interfaces() ([]discoveredIface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var active []discoveredIface
	for _, iface := range ifaces {
		if (iface.Flags & net.FlagUp) == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var ipv4 string
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				ipv4 = ipnet.IP.String()
				break
			}
		}
		if ipv4 == "" {
			continue
		}
		active = append(active, discoveredIface{Name: iface.Name, IP: ipv4})
	}
	return active, nil
}

// buildDiscoveredSlots turns active interfaces + optional UCI metadata + DNS port lookup into sorted Slots.
func buildDiscoveredSlots(active []discoveredIface, uciVPNs map[string]uciVPNInfo, dnsPortFn func(string) int, baseUID, gid uint32) []Slot {
	if baseUID == 0 {
		baseUID = 225
	}
	if gid == 0 {
		gid = 225
	}

	var matched []discoveredIface
	for _, iface := range active {
		info, inUCI := uciVPNs[iface.Name]
		if inUCI && info.Disabled {
			continue
		}
		if isVPNClientInterfaceName(iface.Name) || (inUCI && (info.IsGLVPN || info.Proto == "wgclient" || info.Proto == "ovpnclient")) {
			matched = append(matched, iface)
		}
	}

	sort.Slice(matched, func(i, j int) bool {
		return naturalCompareInterface(matched[i].Name, matched[j].Name)
	})

	usedUIDs := make(map[uint32]bool, len(matched))
	slots := make([]Slot, 0, len(matched))
	for _, iface := range matched {
		uid := assignSlotUID(iface.Name, baseUID, usedUIDs)
		tbl := 0
		if info, ok := uciVPNs[iface.Name]; ok && info.Table > 0 {
			tbl = info.Table
		} else if n, ok := parseTrailingNumber(iface.Name, "wgclient"); ok {
			tbl = 1000 + n
		}
		dnsPort := 0
		if dnsPortFn != nil {
			dnsPort = dnsPortFn(iface.Name)
		}
		if dnsPort == 0 {
			if n, ok := parseTrailingNumber(iface.Name, "wgclient"); ok {
				dnsPort = 2053 + n*100
			}
		}
		slots = append(slots, Slot{
			Interface:   iface.Name,
			UID:         uid,
			GID:         gid,
			InterfaceIP: iface.IP,
			Table:       tbl,
			DNSPort:     dnsPort,
		})
	}
	return slots
}

// DiscoverSlots dynamically enumerates all currently UP and enabled VPN client interfaces.
func DiscoverSlots(ctx context.Context, baseUID, gid uint32) ([]Slot, error) {
	active, err := listActiveIPv4Interfaces()
	if err != nil {
		return nil, err
	}
	uciVPNs := readUCINetworkVPNs(ctx)
	return buildDiscoveredSlots(active, uciVPNs, readDnsmasqPort, baseUID, gid), nil
}
