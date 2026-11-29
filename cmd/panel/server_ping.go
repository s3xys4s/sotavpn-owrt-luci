package main

import (
	"context"
	"net/netip"
	"slices"
	"sota-gateway/internal/provider"
	"sync"
	"time"
)

const serverPingTTL = 5 * time.Minute

type gatewayPing = provider.GatewayPing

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

func measureGateway(addr netip.Addr) *gatewayPing {
	return provider.MeasureGateway(context.Background(), addr)
}

func (p *serverPingCache) snapshot(servers []location, probe func(netip.Addr) *gatewayPing) serverPingReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	targets, allowed := provider.GatewayTargets(servers)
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
		for _, addr := range s.Gateways {
			if !allowed[addr] {
				continue
			}
			sample := p.samples[addr]
			if !sample.expires.After(now) {
				pending = true
				continue
			}
			if v := sample.value; v.FasterThan(best) {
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
	provider.ProbeTargets(context.Background(), targets, func(addr netip.Addr) {
		result := probe(addr)
		p.mu.Lock()
		p.samples[addr] = pingSample{value: result, expires: time.Now().Add(serverPingTTL)}
		p.mu.Unlock()
	})
	p.mu.Lock()
	p.running = false
	p.mu.Unlock()
}
