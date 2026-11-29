package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocationPingAddresses(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connection/list" {
			t.Errorf("unexpected call %s", r.URL.Path)
		}
		fmt.Fprint(w, `[{"id":1,"name":"Group","gateways":[{"address":"192.0.2.4"},{"address":"::ffff:192.0.2.5"},{"address":"::1"},{"address":"fe80::1"},{"address":"192.168.0.1"},{"address":"100.64.1.2"},{"address":"not an IP"}]},{"id":2,"name":"Legacy"}]`)
	}))
	defer api.Close()
	a := app{origin: api.URL}
	rows, err := a.locations(context.Background(), "fixture")
	if err != nil || len(rows) != 2 {
		t.Fatalf("locations: %v %v", rows, err)
	}
	if got := fmt.Sprint(rows[0].Gateways); got != "[192.0.2.4 192.0.2.5]" || len(rows[1].Gateways) != 0 {
		t.Fatalf("addresses: %s", got)
	}
	b, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(b), "192.0.2") {
		t.Fatal("exposed probe addresses")
	}
}

func TestServerPingResultsAndCache(t *testing.T) {
	a, b, c := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3")
	servers := []location{{ID: 1, Gateways: []netip.Addr{a, b}}, {ID: 2, Gateways: []netip.Addr{b}}, {ID: 3}, {ID: 4, Gateways: []netip.Addr{c}}}
	var cache serverPingCache
	var calls atomic.Int32
	release := make(chan struct{})
	probe := func(ip netip.Addr) *gatewayPing {
		calls.Add(1)
		<-release
		switch ip {
		case a:
			return &gatewayPing{MS: 42, Method: "tcp"}
		case b:
			return &gatewayPing{MS: 20, Method: "icmp"}
		}
		return nil
	}
	first := cache.snapshot(servers, probe)
	if !first.Running || len(first.Servers) != 1 {
		t.Fatalf("initial state %+v", first)
	}
	if v, ok := first.Servers[3]; !ok || v != nil {
		t.Fatal("missing gateway should be unavailable")
	}
	cache.snapshot(servers, probe)
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	done := func() serverPingReport {
		for time.Now().Before(deadline) {
			r := cache.snapshot(servers, probe)
			if !r.Running {
				return r
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("ping batch did not complete")
		return serverPingReport{}
	}
	result := done()
	for _, id := range []int64{1, 2} {
		s := result.Servers[id]
		if s == nil || s.MS != 20 || s.Method != "icmp" {
			t.Fatalf("group %d: %v", id, s)
		}
	}
	if val, ok := result.Servers[4]; !ok || val != nil {
		t.Fatal("timeout was not reported")
	}
	if calls.Load() != 3 {
		t.Fatalf("duplicate probe, calls=%d", calls.Load())
	}
	cache.mu.Lock()
	cache.samples[b] = pingSample{}
	cache.mu.Unlock()
	done()
	if calls.Load() != 4 {
		t.Fatal("expired sample was not refreshed")
	}
}
