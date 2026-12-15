package serve

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
)

// ErrTailnet means there is no unique tailnet IPv4 address to bind.
var ErrTailnet = errors.New("no unique tailnet IPv4 address")

// listenAddress is pure so address selection can be tested without a tailnet.
func listenAddress(address string, addresses []netip.Addr) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("listen port must be from 1 to 65535")
	}
	if host != "tailnet" {
		return address, nil
	}
	prefix := netip.MustParsePrefix("100.64.0.0/10")
	found := map[netip.Addr]bool{}
	for _, ip := range addresses {
		ip = ip.Unmap()
		if ip.Is4() && prefix.Contains(ip) {
			found[ip] = true
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%w (found %d)", ErrTailnet, len(found))
	}
	for ip := range found {
		return net.JoinHostPort(ip.String(), port), nil
	}
	return "", ErrTailnet
}
func resolveListen(address string, interfaces func() ([]netip.Addr, error)) (string, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	if host != "tailnet" {
		return listenAddress(address, nil)
	}
	if interfaces == nil {
		interfaces = machineAddresses
	}
	ips, err := interfaces()
	if err != nil {
		return "", fmt.Errorf("%w: cannot list interface addresses", ErrTailnet)
	}
	return listenAddress(address, ips)
}
func machineAddresses() ([]netip.Addr, error) {
	all, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	ips := []netip.Addr{}
	for _, a := range all {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			ips = append(ips, p.Addr())
		}
	}
	return ips, nil
}
