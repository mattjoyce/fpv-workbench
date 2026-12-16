package serve

import (
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestTailnetSelection(t *testing.T) {
	t.Parallel()
	// Addresses are built from the public CGNAT prefix, never machine addresses.
	a := netip.MustParsePrefix("100.64.0.0/10").Addr().Next()
	b := a.Next()
	for _, c := range []struct {
		name, address string
		ips           []netip.Addr
		want          string
		tailnet       bool
	}{
		{"none", "tailnet:8810", nil, "", true},
		{"one", "tailnet:8810", []netip.Addr{a}, net.JoinHostPort(a.String(), "8810"), false},
		{"duplicates", "tailnet:8810", []netip.Addr{a, a}, net.JoinHostPort(a.String(), "8810"), false},
		{"multiple", "tailnet:8810", []netip.Addr{a, b}, "", true},
		{"other interfaces", "tailnet:8810", []netip.Addr{netip.IPv4Unspecified(), netip.IPv6Loopback()}, "", true},
		{"explicit", "localhost:8811", nil, "localhost:8811", false},
	} {
		got, err := listenAddress(c.address, c.ips)
		if got != c.want || errors.Is(err, ErrTailnet) != c.tailnet {
			t.Errorf("%s %s %v", c.name, got, err)
		}
	}
	for _, address := range []string{"tailnet", "tailnet:0", "tailnet:65536", "tailnet:bad"} {
		if _, err := listenAddress(address, nil); err == nil {
			t.Errorf("accepted %s", address)
		}
	}
}

func TestNoTailnetAddressIsErrTailnet(t *testing.T) {
	t.Parallel()
	for name, interfaces := range map[string]func() ([]netip.Addr, error){
		"none":   func() ([]netip.Addr, error) { return nil, nil },
		"failed": func() ([]netip.Addr, error) { return nil, errors.New("invented") },
	} {
		if _, err := resolveListen("tailnet:8810", interfaces); !errors.Is(err, ErrTailnet) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
