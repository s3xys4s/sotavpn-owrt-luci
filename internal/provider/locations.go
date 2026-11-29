package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
)

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

type Location struct {
	Recommended bool         `json:"is_best,omitempty"`
	Gateways    []netip.Addr `json:"-"`
	ID          int64        `json:"id"`
	Name        string       `json:"name"`
	Country     string       `json:"shortname"`
}

func (c Client) Locations(ctx context.Context) ([]Location, error) {
	b, e := c.Request(ctx, "/connection/list")
	if e != nil {
		return nil, e
	}
	var rows []struct {
		Location
		Gateways []struct {
			Address string `json:"address"`
		} `json:"gateways"`
	}
	if json.Unmarshal(b, &rows) != nil || len(rows) == 0 {
		return nil, errors.New("Sota вернула неизвестный формат списка серверов")
	}
	seen := map[int64]bool{}
	list := make([]Location, 0, len(rows))
	for _, row := range rows {
		v := row.Location
		for _, g := range row.Gateways {
			addr, err := netip.ParseAddr(g.Address)
			addr = addr.Unmap()
			if err == nil && addr.Zone() == "" && addr.IsGlobalUnicast() && !addr.IsPrivate() && !carrierNAT.Contains(addr) {
				v.Gateways = append(v.Gateways, addr)
			}
		}
		if v.ID < 0 || v.Name == "" || seen[v.ID] {
			return nil, errors.New("Некорректный список серверов")
		}
		seen[v.ID] = true
		list = append(list, v)
	}
	return list, nil
}
