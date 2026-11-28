// Package provider implements the Sota subscription API used by both controllers.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"sota-gateway/internal/profile"
	"strconv"
	"sync/atomic"
	"time"
)

const Origin = "https://lteswag.com/api/v1/public"

var origins = []string{Origin, "https://ltemeow.com/api/v1/public", "https://5gpurr.com/api/v1/public", "https://wifikitten.com/api/v1/public"}
var preferred atomic.Uint32
var transport = &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

type Client struct{ Origin, Key, HWID string }

func (c Client) Request(ctx context.Context, path string) (json.RawMessage, error) {
	if c.Key == "" {
		return nil, errors.New("Введите ключ подписки Sota")
	}
	if c.Origin != Origin {
		return c.request(ctx, path, []string{c.Origin}, new(atomic.Uint32), transport)
	}
	return c.request(ctx, path, origins, &preferred, transport)
}

func (c Client) request(ctx context.Context, path string, hosts []string, last *atomic.Uint32, httpClient *http.Client) (json.RawMessage, error) {
	first := int(last.Load()) % len(hosts)
	readOnly := path == "/connection/list" || path == "/subscription/profile"
	for i := range hosts {
		idx := (first + i) % len(hosts)
		var connected atomic.Bool
		trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
		q, e := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, hosts[idx]+path, nil)
		if e != nil {
			return nil, errors.New("Ошибка запроса")
		}
		q.Header.Set("X-Access-Key", c.Key)
		q.Header.Set("X-HWID", c.HWID)
		q.Header.Set("Accept", "application/json")
		q.Header.Set("User-Agent", "Sota-Gateway-Lab/1.0 (Linux arm64)")
		r, e := httpClient.Do(q)
		if e != nil {
			// A connect or disconnect can take effect even when its reply is lost.
			if ctx.Err() != nil || !readOnly && connected.Load() {
				break
			}
			continue
		}
		body, err := decodeResponse(r)
		if err == nil {
			last.Store(uint32(idx))
		}
		return body, err
	}
	return nil, errors.New("API Sota недоступен по HTTPS")
}

func decodeResponse(r *http.Response) (json.RawMessage, error) {
	defer r.Body.Close()
	b, e := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if e != nil || len(b) > 1<<20 {
		return nil, errors.New("Некорректный ответ API Sota")
	}
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		return nil, fmt.Errorf("Sota отклонила запрос (HTTP %d)", r.StatusCode)
	}
	var wrapper struct {
		Code     int             `json:"code"`
		Response json.RawMessage `json:"response"`
	}
	if json.Unmarshal(b, &wrapper) == nil && len(wrapper.Response) > 0 {
		if wrapper.Code >= 400 {
			return nil, fmt.Errorf("Ошибка API Sota (%d)", wrapper.Code)
		}
		b = wrapper.Response
	}
	return b, nil
}
func TunnelProfile(b json.RawMessage, mode string) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if json.Unmarshal(b, &object) == nil && object["configuration"] != nil {
		b = object["configuration"]
	}
	var asString string
	if json.Unmarshal(b, &asString) == nil {
		b = []byte(asString)
	}
	var p struct {
		Outbounds []json.RawMessage `json:"outbounds"`
	}
	if json.Unmarshal(b, &p) != nil {
		return nil, errors.New("Не удалось прочитать профиль Sota")
	}
	return profile.Full(p.Outbounds, mode)
}

func (c Client) Connect(ctx context.Context, id int64, mode string) (json.RawMessage, error) {
	b, err := c.Request(ctx, "/connection/connect?gate_id="+strconv.FormatInt(id, 10))
	if err != nil {
		return nil, err
	}
	return TunnelProfile(b, mode)
}
func (c Client) Disconnect(ctx context.Context) error {
	_, err := c.Request(ctx, "/connection/disconnect")
	return err
}
