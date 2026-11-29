package provider

import (
	"context"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"
)

type GatewayPing struct {
	MS     int64  `json:"ms"`
	Method string `json:"method"`
}

func (p *GatewayPing) FasterThan(other *GatewayPing) bool {
	return p != nil && (other == nil || p.MS < other.MS || p.MS == other.MS && p.Method == "icmp" && other.Method != "icmp")
}

var pingTime = regexp.MustCompile(`\btime[=<]([0-9]+(?:\.[0-9]+)?)\s*ms\b`)

func MeasureGateway(ctx context.Context, addr netip.Addr) *GatewayPing {
	pingCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	cmd := exec.CommandContext(pingCtx, "ping", "-n", "-c", "1", "-W", "1", addr.String())
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	output, err := cmd.Output()
	cancel()
	if err == nil {
		if match := pingTime.FindSubmatch(output); match != nil {
			if ms, err := strconv.ParseFloat(string(match[1]), 64); err == nil {
				return &GatewayPing{MS: max(1, int64(ms+0.5)), Method: "icmp"}
			}
		}
	}
	start := time.Now()
	dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), "443"))
	if err != nil {
		return nil
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	conn.Close()
	return &GatewayPing{MS: max(1, elapsed.Milliseconds()), Method: "tcp"}
}

// Prioritize one address per visible option before probing additional gateways
// in a region. A provider address shared by several options is probed once.
func GatewayTargets(servers []Location) ([]netip.Addr, map[netip.Addr]bool) {
	var targets []netip.Addr
	seen := make(map[netip.Addr]bool)
	add := func(addr netip.Addr) {
		if !seen[addr] && len(targets) < 512 {
			seen[addr] = true
			targets = append(targets, addr)
		}
	}
	for _, s := range servers {
		if len(s.Gateways) > 0 {
			add(s.Gateways[0])
		}
	}
	for _, s := range servers {
		for _, addr := range s.Gateways {
			add(addr)
		}
	}
	return targets, seen
}

func ProbeTargets(ctx context.Context, targets []netip.Addr, visit func(netip.Addr)) {
	jobs := make(chan netip.Addr)
	var wg sync.WaitGroup
	for range min(8, len(targets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range jobs {
				visit(addr)
			}
		}()
	}
send:
	for _, addr := range targets {
		select {
		case jobs <- addr:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
}
