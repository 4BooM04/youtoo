package vpn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Slot binds a VPN interface to a dedicated Linux UID/GID pinned via ip rule and firewall.
type Slot struct {
	Interface   string `json:"interface"`
	UID         uint32 `json:"uid"`
	GID         uint32 `json:"gid"`
	InterfaceIP string `json:"-"`
	Table       int    `json:"-"`
	DNSPort     int    `json:"-"`
}

type Config struct {
	Auto      bool
	BaseUID   uint32
	Slots     []Slot
	Interface string
	UID       uint32
	GID       uint32
}

type Status struct {
	Interface   string `json:"interface"`
	Up          bool   `json:"up"`
	InterfaceIP string `json:"interfaceIp,omitempty"`
	ExitIP      string `json:"exitIp,omitempty"`
	Verified    bool   `json:"verified"`
	Error       string `json:"error,omitempty"`
}

type PoolStatus struct {
	Auto          bool     `json:"auto,omitempty"`
	Slots         []Status `json:"slots"`
	VerifiedCount int      `json:"verifiedCount"`
	TotalCount    int      `json:"totalCount"`
	Interface     string   `json:"interface"`
	ExitIP        string   `json:"exitIp,omitempty"`
	Verified      bool     `json:"verified"`
	Error         string   `json:"error,omitempty"`
}

type Runner struct {
	cfg         Config
	mu          sync.RWMutex
	slots       []Slot
	provisioned map[string]string
}

// ParseSlots parses comma-separated "iface:uid:gid" VPN slot specs.
func ParseSlots(spec string) ([]Slot, error) {
	parts := strings.Split(spec, ",")
	slots := make([]Slot, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))

	for _, raw := range parts {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		fields := strings.Split(item, ":")
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid vpn slot %q: expected iface:uid:gid", item)
		}
		iface := strings.TrimSpace(fields[0])
		if iface == "" {
			return nil, fmt.Errorf("invalid vpn slot %q: empty interface", item)
		}
		if _, dup := seen[iface]; dup {
			return nil, fmt.Errorf("duplicate vpn interface %q", iface)
		}
		seen[iface] = struct{}{}

		uid64, err := strconv.ParseUint(strings.TrimSpace(fields[1]), 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid uid in vpn slot %q: %w", item, err)
		}
		gid64, err := strconv.ParseUint(strings.TrimSpace(fields[2]), 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid gid in vpn slot %q: %w", item, err)
		}
		slots = append(slots, Slot{
			Interface: iface,
			UID:       uint32(uid64),
			GID:       uint32(gid64),
		})
	}
	if len(slots) == 0 {
		return nil, errors.New("no VPN slots specified")
	}
	return slots, nil
}

func NewRunner(cfg Config) *Runner {
	if cfg.Auto {
		if cfg.BaseUID == 0 {
			if cfg.UID > 0 {
				cfg.BaseUID = cfg.UID
			} else {
				cfg.BaseUID = 225
			}
		}
		if cfg.GID == 0 {
			cfg.GID = 225
		}
		return &Runner{
			cfg:         cfg,
			provisioned: make(map[string]string),
		}
	}

	slots := make([]Slot, 0, len(cfg.Slots))
	for _, s := range cfg.Slots {
		iface := strings.TrimSpace(s.Interface)
		if iface == "" {
			continue
		}
		slots = append(slots, Slot{
			Interface: iface,
			UID:       s.UID,
			GID:       s.GID,
		})
	}
	if len(slots) == 0 {
		iface := strings.TrimSpace(cfg.Interface)
		if iface == "" {
			iface = "wgclient1"
		}
		slots = []Slot{{
			Interface: iface,
			UID:       cfg.UID,
			GID:       cfg.GID,
		}}
	}
	if cfg.Interface == "" {
		cfg.Interface = slots[0].Interface
		cfg.UID = slots[0].UID
		cfg.GID = slots[0].GID
	}
	return &Runner{
		cfg:         cfg,
		slots:       slots,
		provisioned: make(map[string]string),
	}
}

func (r *Runner) Config() Config {
	return r.cfg
}

func (r *Runner) Auto() bool {
	return r.cfg.Auto
}

func (r *Runner) Slots() []Slot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Slot, len(r.slots))
	copy(out, r.slots)
	return out
}

// RefreshSlots re-discovers active enabled VPN client interfaces when Auto mode is enabled
// and provisions per-UID routing/kill-switch rules on Linux when running as root.
func (r *Runner) RefreshSlots(ctx context.Context) ([]Slot, error) {
	if !r.cfg.Auto {
		return r.Slots(), nil
	}
	discovered, err := DiscoverSlots(ctx, r.cfg.BaseUID, r.cfg.GID)
	if err != nil {
		return r.Slots(), err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range discovered {
		sig := fmt.Sprintf("%s|%d|%d|%d|%d", s.InterfaceIP, s.UID, s.GID, s.Table, s.DNSPort)
		if r.provisioned[s.Interface] != sig {
			if provErr := ensureSlotProvisioned(ctx, s); provErr == nil {
				r.provisioned[s.Interface] = sig
			}
		}
	}
	r.slots = discovered
	out := make([]Slot, len(r.slots))
	copy(out, r.slots)
	return out, nil
}

func withEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}

// CommandFor builds an exec.Cmd configured to run under the given VPN slot's UID/GID.
func (r *Runner) CommandFor(ctx context.Context, slot Slot, name string, args ...string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if err := applyCredentials(cmd, slot.UID, slot.GID); err != nil {
		return nil, err
	}
	slotHome := filepath.Join("/var/run/youtoo", slot.Interface)
	if info, err := os.Stat(slotHome); err == nil && info.IsDir() {
		cmd.Env = withEnv(os.Environ(), "HOME", slotHome)
	}
	return cmd, nil
}

// Command builds an exec.Cmd configured to run under the primary VPN slot's UID/GID.
func (r *Runner) Command(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	slots := r.Slots()
	if len(slots) == 0 {
		return nil, errors.New("no VPN slots available")
	}
	return r.CommandFor(ctx, slots[0], name, args...)
}

// CheckSlot verifies the given VPN interface is UP and probes its external exit IP using the slot's UID.
func (r *Runner) CheckSlot(ctx context.Context, slot Slot) Status {
	st := Status{Interface: slot.Interface}

	iface, err := net.InterfaceByName(slot.Interface)
	if err != nil {
		st.Error = "interface not found: " + err.Error()
		return st
	}
	st.Up = (iface.Flags & net.FlagUp) != 0

	if addrs, err := iface.Addrs(); err == nil {
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				st.InterfaceIP = ipnet.IP.String()
				break
			}
		}
	}

	if !st.Up {
		st.Error = "VPN interface is down"
		return st
	}

	probeCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()

	endpoints := []string{
		"https://api.ipify.org",
		"https://ifconfig.me/ip",
		"https://1.1.1.1/cdn-cgi/trace",
	}
	var lastErr string
	for _, ep := range endpoints {
		cmd, err := r.CommandFor(probeCtx, slot, "curl", "-4", "-fsS", "--max-time", "5", ep)
		if err != nil {
			st.Error = err.Error()
			return st
		}
		var out, stderr bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &stderr
		if err := cmd.Run(); err == nil {
			ip := parseProbeIP(out.String())
			if ip != "" && net.ParseIP(ip) != nil {
				st.ExitIP = ip
				st.Verified = true
				return st
			}
		} else {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			lastErr = msg
		}
	}

	if lastErr != "" {
		st.Error = fmt.Sprintf("could not verify exit IP on %s: %s", slot.Interface, lastErr)
	} else {
		st.Error = fmt.Sprintf("could not verify VPN exit IP (check kill-switch or %s connectivity)", slot.Interface)
	}
	return st
}

// CheckAll verifies every configured (or dynamically discovered) VPN slot concurrently while preserving slot order.
func (r *Runner) CheckAll(ctx context.Context) PoolStatus {
	slots, discoverErr := r.RefreshSlots(ctx)
	if len(slots) == 0 {
		msg := "no enabled VPN client interfaces found"
		if discoverErr != nil {
			msg = fmt.Sprintf("VPN discovery failed: %v", discoverErr)
		}
		return PoolStatus{
			Auto:     r.cfg.Auto,
			Slots:    []Status{},
			Verified: false,
			Error:    msg,
		}
	}

	statuses := make([]Status, len(slots))
	var wg sync.WaitGroup
	for i, slot := range slots {
		wg.Add(1)
		go func(idx int, s Slot) {
			defer wg.Done()
			statuses[idx] = r.CheckSlot(ctx, s)
		}(i, slot)
	}
	wg.Wait()

	var verifiedIfaces []string
	var firstIP string
	var errs []string
	for _, st := range statuses {
		if st.Verified {
			verifiedIfaces = append(verifiedIfaces, st.Interface)
			if firstIP == "" {
				firstIP = st.ExitIP
			}
		} else if st.Error != "" {
			errs = append(errs, fmt.Sprintf("%s: %s", st.Interface, st.Error))
		}
	}

	pool := PoolStatus{
		Auto:          r.cfg.Auto,
		Slots:         statuses,
		VerifiedCount: len(verifiedIfaces),
		TotalCount:    len(statuses),
		ExitIP:        firstIP,
		Verified:      len(verifiedIfaces) > 0,
	}
	if len(verifiedIfaces) > 0 {
		pool.Interface = strings.Join(verifiedIfaces, ",")
	} else if len(statuses) > 0 {
		pool.Interface = statuses[0].Interface
		if len(errs) > 0 {
			pool.Error = strings.Join(errs, "; ")
		} else {
			pool.Error = "no verified VPN slots"
		}
	}
	return pool
}

// CheckStatus verifies the primary VPN interface and exit IP.
func (r *Runner) CheckStatus(ctx context.Context) Status {
	slots, _ := r.RefreshSlots(ctx)
	if len(slots) == 0 {
		return Status{Error: "no enabled VPN client interfaces found"}
	}
	return r.CheckSlot(ctx, slots[0])
}

func parseProbeIP(body string) string {
	trimmed := strings.TrimSpace(body)
	if net.ParseIP(trimmed) != nil {
		return trimmed
	}
	for _, line := range strings.Split(trimmed, "\n") {
		if strings.HasPrefix(line, "ip=") {
			return strings.TrimSpace(strings.TrimPrefix(line, "ip="))
		}
	}
	return ""
}
