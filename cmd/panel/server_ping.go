package main

import (
	"context"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"
)

const serverPingTTL = 5 * time.Minute
const maxPingTargets = 512

type gatewayPing struct {
	MS     int64  `json:"ms"`
	Method string `json:"method"`
}

type pingSample struct {
	value   *gatewayPing
	expires time.Time
}

type serverPingCache struct {
	mu      sync.Mutex
	samples map[netip.Addr]pingSample
	running bool
}

type serverPingReport struct {
	Running bool `json:"running"`
	// A missing ID is still pending. A null value means no gateway replied.
	Servers map[int64]*gatewayPing `json:"servers"`
}

var pingTime = regexp.MustCompile(`\btime[=<]([0-9]+(?:\.[0-9]+)?)\s*ms\b`)

func measureGateway(addr netip.Addr) *gatewayPing {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	cmd := exec.CommandContext(ctx, "ping", "-n", "-c", "1", "-W", "1", addr.String())
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	output, err := cmd.Output()
	cancel()
	if err == nil {
		if match := pingTime.FindSubmatch(output); match != nil {
			if ms, err := strconv.ParseFloat(string(match[1]), 64); err == nil {
				return &gatewayPing{MS: max(1, int64(ms+0.5)), Method: "icmp"}
			}
		}
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(addr.String(), "443"), 1500*time.Millisecond)
	if err != nil {
		return nil
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	conn.Close()
	return &gatewayPing{MS: max(1, elapsed.Milliseconds()), Method: "tcp"}
}

// Prioritize one address per visible option before probing additional gateways
// in a region. A provider address shared by several options is probed once.
func gatewayTargets(servers []location) ([]netip.Addr, map[netip.Addr]bool) {
	var targets []netip.Addr
	seen := make(map[netip.Addr]bool)
	add := func(addr netip.Addr) {
		if !seen[addr] && len(targets) < maxPingTargets {
			seen[addr] = true
			targets = append(targets, addr)
		}
	}
	for _, s := range servers {
		if len(s.gateways) > 0 {
			add(s.gateways[0])
		}
	}
	for _, s := range servers {
		for _, addr := range s.gateways {
			add(addr)
		}
	}
	return targets, seen
}

func (p *serverPingCache) snapshot(servers []location, probe func(netip.Addr) *gatewayPing) serverPingReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	targets, allowed := gatewayTargets(servers)
	if p.samples == nil {
		p.samples = make(map[netip.Addr]pingSample)
	}
	for addr := range p.samples {
		if !allowed[addr] {
			delete(p.samples, addr)
		}
	}
	if !p.running {
		due := slices.DeleteFunc(targets, func(addr netip.Addr) bool { return p.samples[addr].expires.After(now) })
		if len(due) > 0 {
			p.running = true
			go p.measure(due, probe)
		}
	}
	report := serverPingReport{Running: p.running, Servers: make(map[int64]*gatewayPing, len(servers))}
	for _, s := range servers {
		var best *gatewayPing
		pending := false
		for _, addr := range s.gateways {
			if !allowed[addr] {
				continue
			}
			sample := p.samples[addr]
			if !sample.expires.After(now) {
				pending = true
				continue
			}
			if v := sample.value; v != nil && (best == nil || v.MS < best.MS || v.MS == best.MS && v.Method == "icmp") {
				best = v
			}
		}
		if best != nil || !pending {
			report.Servers[s.ID] = best
		}
	}
	return report
}

func (p *serverPingCache) measure(targets []netip.Addr, probe func(netip.Addr) *gatewayPing) {
	jobs := make(chan netip.Addr)
	var wg sync.WaitGroup
	for range min(8, len(targets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range jobs {
				result := probe(addr)
				p.mu.Lock()
				p.samples[addr] = pingSample{value: result, expires: time.Now().Add(serverPingTTL)}
				p.mu.Unlock()
			}
		}()
	}
	for _, addr := range targets {
		jobs <- addr
	}
	close(jobs)
	wg.Wait()
	p.mu.Lock()
	p.running = false
	p.mu.Unlock()
}
