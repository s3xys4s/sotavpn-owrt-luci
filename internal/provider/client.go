// Package provider implements the Sota subscription API used by both controllers.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sota-gateway/internal/profile"
	"strconv"
	"time"
)

const Origin = "https://meowcon.net/api/v1/public"

var transport = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

type Client struct{ Origin, Key, HWID string }

func (c Client) Request(ctx context.Context, path string) (json.RawMessage, error) {
	if c.Key == "" {
		return nil, errors.New("Введите ключ подписки Sota")
	}
	q, e := http.NewRequestWithContext(ctx, http.MethodGet, c.Origin+path, nil)
	if e != nil {
		return nil, errors.New("Ошибка запроса")
	}
	q.Header.Set("X-Access-Key", c.Key)
	q.Header.Set("X-HWID", c.HWID)
	q.Header.Set("Accept", "application/json")
	q.Header.Set("User-Agent", "Sota-Gateway-Lab/1.0 (Linux arm64)")
	r, e := transport.Do(q)
	if e != nil {
		return nil, errors.New("API Sota недоступен по HTTPS")
	}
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
