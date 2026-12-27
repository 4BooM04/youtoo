package vpn

import (
	"reflect"
	"testing"
)

func TestParseSlotsValid(t *testing.T) {
	slots, err := ParseSlots("wgclient1:225:225, wgclient2:226:225 , wgclient3:227:225,wgclient4:228:225")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []Slot{
		{Interface: "wgclient1", UID: 225, GID: 225},
		{Interface: "wgclient2", UID: 226, GID: 225},
		{Interface: "wgclient3", UID: 227, GID: 225},
		{Interface: "wgclient4", UID: 228, GID: 225},
	}
	if !reflect.DeepEqual(slots, want) {
		t.Fatalf("got %+v, want %+v", slots, want)
	}
}

func TestParseSlotsErrors(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"wgclient1:225",
		":225:225",
		"wgclient1:abc:225",
		"wgclient1:225:xyz",
		"wgclient1:225:225,wgclient1:226:225",
	}
	for _, tc := range cases {
		if _, err := ParseSlots(tc); err == nil {
			t.Fatalf("expected error for %q, got nil", tc)
		}
	}
}

func TestNewRunnerLegacyFallback(t *testing.T) {
	r := NewRunner(Config{Interface: "wgclient9", UID: 300, GID: 301})
	got := r.Slots()
	want := []Slot{{Interface: "wgclient9", UID: 300, GID: 301}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	rDefault := NewRunner(Config{})
	if len(rDefault.Slots()) != 1 || rDefault.Slots()[0].Interface != "wgclient1" {
		t.Fatalf("unexpected default slots: %+v", rDefault.Slots())
	}
}

func TestParseProbeIP(t *testing.T) {
	if ip := parseProbeIP("  185.10.20.30 \n"); ip != "185.10.20.30" {
		t.Fatalf("expected 185.10.20.30, got %q", ip)
	}
	trace := "fl=123\nh=1.1.1.1\nip=198.51.100.42\nts=123\n"
	if ip := parseProbeIP(trace); ip != "198.51.100.42" {
		t.Fatalf("expected 198.51.100.42, got %q", ip)
	}
	if ip := parseProbeIP("not-an-ip"); ip != "" {
		t.Fatalf("expected empty string, got %q", ip)
	}
}

func TestIsVPNClientInterfaceName(t *testing.T) {
	yes := []string{"wgclient", "wgclient1", "wgclient4", "wgclient12", "ovpnclient", "ovpnclient1"}
	for _, name := range yes {
		if !isVPNClientInterfaceName(name) {
			t.Fatalf("expected %q to match VPN client name", name)
		}
	}
	no := []string{"lo", "br-lan", "eth0", "eth1", "wgserver", "wgserver1", "ovpnserver", "wlan0", "wgclient_bad"}
	for _, name := range no {
		if isVPNClientInterfaceName(name) {
			t.Fatalf("expected %q NOT to match VPN client name", name)
		}
	}
}

func TestParseUCINetworkVPNsAndBuildDiscoveredSlots(t *testing.T) {
	uciOut := `
network.loopback=interface
network.loopback.proto='static'
network.wgclient1=interface
network.wgclient1.proto='wgclient'
network.wgclient1.ip4table='1001'
network.wgclient1.gl_vpn_instance='1'
network.wgclient1.disabled='0'
network.wgclient3=interface
network.wgclient3.proto='wgclient'
network.wgclient3.ip4table='1003'
network.wgclient3.gl_vpn_instance='1'
network.wgclient3.disabled='0'
network.wgclient2=interface
network.wgclient2.proto='wgclient'
network.wgclient2.ip4table='1002'
network.wgclient2.gl_vpn_instance='1'
network.wgclient2.disabled='1'
network.ovpnclient1=interface
network.ovpnclient1.proto='ovpnclient'
network.ovpnclient1.ip4table='1005'
network.ovpnclient1.gl_vpn_instance='1'
network.ovpnclient1.disabled='0'
`
	uciMap := parseUCINetworkVPNs(uciOut)
	active := []discoveredIface{
		{Name: "br-lan", IP: "192.168.8.1"},
		{Name: "wgclient3", IP: "10.14.0.2"},
		{Name: "wgclient2", IP: "10.14.0.2"}, // disabled in UCI -> excluded
		{Name: "ovpnclient1", IP: "10.8.0.6"},
		{Name: "wgclient1", IP: "10.14.0.2"},
		{Name: "wgclient10", IP: "10.14.0.2"}, // up without UCI -> fallback table/dns
	}
	ports := map[string]int{
		"wgclient1":   2153,
		"wgclient3":   2353,
		"ovpnclient1": 2553,
	}
	slots := buildDiscoveredSlots(active, uciMap, func(iface string) int { return ports[iface] }, 225, 225)
	want := []Slot{
		{Interface: "wgclient1", UID: 225, GID: 225, InterfaceIP: "10.14.0.2", Table: 1001, DNSPort: 2153},
		{Interface: "wgclient3", UID: 227, GID: 225, InterfaceIP: "10.14.0.2", Table: 1003, DNSPort: 2353},
		{Interface: "wgclient10", UID: 234, GID: 225, InterfaceIP: "10.14.0.2", Table: 1010, DNSPort: 3053},
		{Interface: "ovpnclient1", UID: 250, GID: 225, InterfaceIP: "10.8.0.6", Table: 1005, DNSPort: 2553},
	}
	if !reflect.DeepEqual(slots, want) {
		t.Fatalf("got %+v\nwant %+v", slots, want)
	}
}

func TestParseDnsmasqPort(t *testing.T) {
	if p := parseDnsmasqPort("no-resolv\nport=2353\n"); p != 2353 {
		t.Fatalf("expected 2353, got %d", p)
	}
	if p := parseDnsmasqPort("no-resolv\n"); p != 0 {
		t.Fatalf("expected 0, got %d", p)
	}
}
