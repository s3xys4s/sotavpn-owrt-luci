package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAPIFailover(t *testing.T) {
	var calls atomic.Int32
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Access-Key") != "fixture" || r.Header.Get("X-HWID") != "device" {
			t.Error("missing subscription headers")
		}
		calls.Add(1)
		w.Write([]byte("[]"))
	}))
	defer good.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer first.Close()
	c := Client{Key: "fixture", HWID: "device"}
	hosts := []string{first.URL, good.URL}
	var last atomic.Uint32
	_, err := c.request(context.Background(), "/connection/list", hosts, &last, transport)
	if err != nil || last.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("list failover: %v %d %d", err, last.Load(), calls.Load())
	}
	_, err = c.request(context.Background(), "/connection/connect?gate_id=7", hosts, &last, transport)
	if err != nil || calls.Load() != 2 {
		t.Fatalf("sticky origin: %v", err)
	}
	last.Store(0)
	for _, path := range []string{"/connection/connect?gate_id=7", "/connection/disconnect"} {
		if _, err := c.request(context.Background(), path, hosts, &last, transport); err == nil || calls.Load() != 2 {
			t.Fatalf("replayed %s", path)
		}
	}
	first.Close()
	_, err = c.request(context.Background(), "/connection/disconnect", hosts, &last, transport)
	if err != nil || calls.Load() != 3 {
		t.Fatalf("failure before the request reached the server: %v", err)
	}
}

func TestAPIRejectionDoesNotTryAnotherHost(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(http.StatusForbidden) }))
	defer s.Close()
	_, err := (Client{Key: "fixture"}).request(context.Background(), "/connection/list", []string{s.URL, s.URL}, new(atomic.Uint32), transport)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("calls=%d error=%v", calls.Load(), err)
	}
}
