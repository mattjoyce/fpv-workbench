package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/mattjoyce/fpv-workbench/internal/serve"
)

func serveConfig(t *testing.T, listen string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFixture(t, path, fmt.Sprintf("data_root: %s\nanam_url: http://127.0.0.1:1\ncache_dir: %s\nlisten_address: %s\n", dir, t.TempDir(), listen))
	return path
}

func TestServeExitsThreeWithoutATailnetAddress(t *testing.T) {
	t.Parallel()
	// The machine has only a private LAN address and loopback, never a tailnet one.
	none := func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.0.2.1")}, nil
	}
	err := serveWith(context.Background(), []string{"--config", serveConfig(t, "tailnet:8810")}, io.Discard, serve.Options{Addresses: none})
	if err == nil {
		t.Fatal("serve started without a tailnet address")
	}
	if code := exitCode(err); code != 3 {
		t.Fatalf("serve exited %d, want 3: %v", code, err)
	}
}

func TestServeCancelledContextExitsZero(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := serveWith(ctx, []string{"--config", serveConfig(t, "127.0.0.1:8810")}, io.Discard, serve.Options{})
	if code := exitCode(err); err != nil || code != 0 {
		t.Fatalf("cancelled serve exited %d: %v", code, err)
	}
}

func TestServeExitsThreeWhenItCannotListen(t *testing.T) {
	t.Parallel()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback unavailable: %v", err)
	}
	defer func() { _ = taken.Close() }()
	err = serveWith(context.Background(), []string{"--config", serveConfig(t, taken.Addr().String())}, io.Discard, serve.Options{})
	if err == nil {
		t.Fatal("serve listened on a taken address")
	}
	if code := exitCode(err); code != 3 {
		t.Fatalf("serve exited %d, want 3: %v", code, err)
	}
}
