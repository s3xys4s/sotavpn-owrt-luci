package main

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
	"unicode"

	"sota-gateway/internal/provider"
)

// Both the catalog command and automatic selection measure the same WAN path.
func serverLatencies(ctx context.Context, rows []provider.Location, probe func(context.Context, netip.Addr) *provider.GatewayPing) map[int64]*provider.GatewayPing {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	targets, _ := provider.GatewayTargets(rows)
	var mu sync.Mutex
	samples := make(map[netip.Addr]*provider.GatewayPing, len(targets))
	provider.ProbeTargets(ctx, targets, func(addr netip.Addr) {
		if result := probe(ctx, addr); result != nil {
			mu.Lock()
			samples[addr] = result
			mu.Unlock()
		}
	})
	results := make(map[int64]*provider.GatewayPing, len(rows))
	for _, row := range rows {
		for _, addr := range row.Gateways {
			if sample := samples[addr]; sample.FasterThan(results[row.ID]) {
				results[row.ID] = sample
			}
		}
	}
	return results
}

// Keep catalog order for ties. A failed probe does not rule out a working tunnel.
func nextServer(rows []provider.Location, rtt map[int64]*provider.GatewayPing, tried map[int64]bool) int64 {
	best, bestRank := -1, 4
	for i, row := range rows {
		if tried[row.ID] {
			continue
		}
		rank := 0
		if !row.Recommended {
			rank++
		}
		sample := rtt[row.ID]
		if sample == nil {
			rank += 2
		}
		if rank < bestRank || (rank == bestRank && sample != nil && sample.MS < rtt[rows[best].ID].MS) {
			best, bestRank = i, rank
		}
	}
	if best == -1 {
		return -1
	}
	return rows[best].ID
}

func automaticServer(ctx context.Context, client provider.Client, tried map[int64]bool) (int64, error) {
	rows, err := client.Locations(ctx)
	if err != nil {
		return -1, err
	}
	rtt := serverLatencies(ctx, rows, provider.MeasureGateway)
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	id := nextServer(rows, rtt, tried)
	if id < 0 {
		clear(tried)
		id = nextServer(rows, rtt, tried)
	}
	return id, nil
}

func printServers(out io.Writer, rows []provider.Location, rtt map[int64]*provider.GatewayPing) error {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, s)
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tCOUNTRY\tNAME\tPING\tRECOMMENDED")
	for _, row := range rows {
		ping, recommended := "-", "-"
		if sample := rtt[row.ID]; sample != nil {
			ping = fmt.Sprintf("%d ms %s", sample.MS, strings.ToUpper(sample.Method))
		}
		if row.Recommended {
			recommended = "yes"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", row.ID, clean(row.Country), clean(row.Name), ping, recommended)
	}
	return w.Flush()
}
