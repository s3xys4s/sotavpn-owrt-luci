package coreupdate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"syscall"
	"time"
)

type clientKey struct{}

func requestClient(ctx context.Context) *http.Client {
	if c, ok := ctx.Value(clientKey{}).(*http.Client); ok {
		return c
	}
	return updateClient
}

// Mark and bind both the HTTPS and DNS sockets. A disappearing TUN must
// fail the update request instead of letting it escape over the default route.
func tunnelClient() *http.Client {
	d := net.Dialer{Timeout: 8 * time.Second, Control: func(_, _ string, raw syscall.RawConn) error {
		var err error
		controlErr := raw.Control(func(fd uintptr) {
			err = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, "sota0")
			if err == nil {
				err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_MARK, 0x534f)
			}
		})
		return errors.Join(controlErr, err)
	}}
	dns := d
	d.Resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dns.DialContext(ctx, network, "1.1.1.1:53")
	}}
	return &http.Client{Transport: &http.Transport{DisableCompression: true, DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) { return d.DialContext(ctx, "tcp4", addr) }}, CheckRedirect: updateClient.CheckRedirect}
}

func ViaWANThenVPN(ctx context.Context, prepare func(context.Context) (Prepared, error)) (Prepared, error) {
	result, wan := prepare(ctx)
	if wan == nil || ctx.Err() != nil {
		return result, wan
	}
	if _, err := net.InterfaceByName("sota0"); err != nil {
		return Prepared{}, fmt.Errorf("WAN: %w. VPN недоступен. Загрузите .deb вручную", wan)
	}
	c := tunnelClient()
	defer c.CloseIdleConnections()
	result, vpn := prepare(context.WithValue(ctx, clientKey{}, c))
	if vpn != nil {
		return Prepared{}, fmt.Errorf("WAN: %v. VPN: %w. Загрузите .deb вручную", wan, vpn)
	}
	result.ViaVPN = true
	return result, nil
}
