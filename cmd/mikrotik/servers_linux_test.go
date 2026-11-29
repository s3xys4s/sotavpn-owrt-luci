package main

import (
	"bytes"
	"context"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"sota-gateway/internal/provider"
)

func TestServerLatencyAndSelection(t *testing.T) {
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	rows := []provider.Location{
		{ID: 0, Name: "Pinned\nname", Gateways: []netip.Addr{a}},
		{ID: 1, Recommended: true, Gateways: []netip.Addr{b}},
		{ID: 2, Recommended: true, Gateways: []netip.Addr{b, a}},
		{ID: 3, Recommended: true},
		{ID: 4},
	}
	var calls atomic.Int32
	latencies := serverLatencies(context.Background(), rows, func(_ context.Context, addr netip.Addr) *provider.GatewayPing {
		calls.Add(1)
		if addr == a {
			return &provider.GatewayPing{MS: 6, Method: "icmp"}
		}
		return &provider.GatewayPing{MS: 40, Method: "tcp"}
	})
	if calls.Load() != 2 || latencies[2].MS != 6 || latencies[3] != nil {
		t.Fatal("shared gateways or fastest measurement", calls.Load(), latencies)
	}
	tried := map[int64]bool{}
	for _, want := range []int64{2, 1, 0, 3, 4, -1} {
		got := nextServer(rows, latencies, tried)
		if got != want {
			t.Fatalf("next candidate got %d, want %d", got, want)
		}
		tried[got] = true
	}
	if got := nextServer(rows, nil, nil); got != 1 {
		t.Fatalf("no responses: got %d", got)
	}
	var out bytes.Buffer
	if err := printServers(&out, rows, latencies); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PING", "RECOMMENDED", "Pinnedname", "6 ms ICMP", "40 ms TCP", "yes"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("catalog missing %q", want)
		}
	}
}
