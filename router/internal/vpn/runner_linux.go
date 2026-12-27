//go:build linux

package vpn

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func applyCredentials(cmd *exec.Cmd, uid, gid uint32) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	if uid == 0 {
		return nil
	}
	euid := uint32(os.Geteuid())
	if euid == uid {
		return nil
	}
	if euid != 0 {
		return fmt.Errorf("cannot switch to uid %d (current euid=%d): run as root to rotate VPN UIDs", uid, euid)
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{
		Uid: uid,
		Gid: gid,
	}
	return nil
}

// ensureSlotProvisioned dynamically sets up the per-UID runtime directory, routing table
// default src route, ip rule, DNS NAT redirect, and IPv4/IPv6 kill-switch for a discovered VPN slot.
func ensureSlotProvisioned(ctx context.Context, slot Slot) error {
	if os.Geteuid() != 0 || slot.UID == 0 || slot.UID == 224 {
		// Never touch root or uid 224 (transmission).
		return nil
	}
	if strings.ContainsAny(slot.Interface, " \t\n\r/;'\"$`\\") {
		return fmt.Errorf("unsafe interface name %q", slot.Interface)
	}

	slotHome := filepath.Join("/var/run/youtoo", slot.Interface)
	_ = os.MkdirAll(slotHome, 0o750)
	_ = os.Chown(slotHome, int(slot.UID), int(slot.GID))
	_ = os.Chmod(slotHome, 0o750)

	// Keep pref & chain naming compatible with setup-router.sh (uid 225 -> pref 5001, chain youtoo_ks_1).
	offset := int(slot.UID) - 224
	if offset <= 0 {
		offset = int(slot.UID)
	}
	pref := 5000 + offset
	chain := fmt.Sprintf("youtoo_ks_%d", offset)

	script := `set -e
iface="$1"
ip_n="$2"
uid="$3"
tbl="$4"
dnsport="$5"
pref="$6"
chain="$7"

if [ "$tbl" -gt 0 ] 2>/dev/null; then
  if [ -n "$ip_n" ]; then
    ip route replace default dev "$iface" proto static scope global src "$ip_n" table "$tbl" 2>/dev/null || true
  fi
  ip rule del pref "$pref" 2>/dev/null || true
  ip rule add uidrange "${uid}-${uid}" lookup "$tbl" pref "$pref"
fi

if [ "$dnsport" -gt 0 ] 2>/dev/null; then
  iptables -t nat -C OUTPUT -p udp -m owner --uid-owner "$uid" --dport 53 -j REDIRECT --to-ports "$dnsport" 2>/dev/null || \
    iptables -t nat -I OUTPUT 1 -p udp -m owner --uid-owner "$uid" --dport 53 -j REDIRECT --to-ports "$dnsport"
  iptables -t nat -C OUTPUT -p tcp -m owner --uid-owner "$uid" --dport 53 -j REDIRECT --to-ports "$dnsport" 2>/dev/null || \
    iptables -t nat -I OUTPUT 1 -p tcp -m owner --uid-owner "$uid" --dport 53 -j REDIRECT --to-ports "$dnsport"
fi

iptables -N "$chain" 2>/dev/null || true
iptables -F "$chain"
iptables -A "$chain" -p udp --dport 51820 -m mark --mark 0x8000/0xf000 -j ACCEPT
iptables -A "$chain" -o lo -j ACCEPT
iptables -A "$chain" -o br-lan -j ACCEPT
iptables -A "$chain" -o "$iface" -j ACCEPT
iptables -A "$chain" -j DROP
iptables -C OUTPUT -m owner --uid-owner "$uid" -j "$chain" 2>/dev/null || \
  iptables -I OUTPUT 1 -m owner --uid-owner "$uid" -j "$chain"

ip6tables -N "$chain" 2>/dev/null || true
ip6tables -F "$chain"
ip6tables -A "$chain" -o lo -j ACCEPT
ip6tables -A "$chain" -o br-lan -j ACCEPT
ip6tables -A "$chain" -j DROP
ip6tables -C OUTPUT -m owner --uid-owner "$uid" -j "$chain" 2>/dev/null || \
  ip6tables -I OUTPUT 1 -m owner --uid-owner "$uid" -j "$chain"
`
	pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, "sh", "-c", script, "youtoo-vpn-provision",
		slot.Interface,
		slot.InterfaceIP,
		strconv.FormatUint(uint64(slot.UID), 10),
		strconv.Itoa(slot.Table),
		strconv.Itoa(slot.DNSPort),
		strconv.Itoa(pref),
		chain,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("provision %s (uid=%d): %w (%s)", slot.Interface, slot.UID, err, strings.TrimSpace(string(out)))
	}
	return nil
}
