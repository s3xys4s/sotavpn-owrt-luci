package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestLiveServerSwitch(t *testing.T) {
	for _, scenario := range []string{"success", "unavailable", "tls-failure", "invalid-profile"} {
		t.Run(scenario, func(t *testing.T) {
			var requests atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				switch r.URL.Path {
				case "/connection/list":
					if scenario == "unavailable" {
						http.Error(w, "offline", 503)
						return
					}
					fmt.Fprint(w, `[{"id":1,"name":"First"},{"id":2,"name":"Second"}]`)
				case "/connection/connect":
					if scenario == "invalid-profile" && r.URL.Query().Get("gate_id") == "2" {
						fmt.Fprint(w, `{}`)
						return
					}
					fmt.Fprint(w, `{"outbounds":[{"tag":"proxy","type":"vless"}]}`)
				case "/connection/disconnect":
					fmt.Fprint(w, `{}`)
				default:
					http.NotFound(w, r)
				}
			})
			var provider *httptest.Server
			if scenario == "tls-failure" {
				// The fixture certificate is untrusted, so the handshake fails before HTTP.
				provider = httptest.NewTLSServer(handler)
			} else {
				provider = httptest.NewServer(handler)
			}
			defer provider.Close()
			dir := t.TempDir()
			a := app{file: filepath.Join(dir, "settings"), socket: filepath.Join(dir, "core"), origin: provider.URL}
			server, err := net.Listen("unix", a.socket)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			var stops, state atomic.Int32
			state.Store(2)
			go func() {
				for {
					c, err := server.Accept()
					if err != nil {
						return
					}
					var q struct{ Op string }
					if json.NewDecoder(c).Decode(&q) == nil {
						switch q.Op {
						case "connect":
							state.Store(2)
						case "disconnect":
							stops.Add(1)
							state.Store(0)
						}
						json.NewEncoder(c).Encode(map[string]any{"result": map[string]any{"core_state": state.Load()}})
					}
					c.Close()
				}
			}()
			oldID, newID := int64(1), int64(2)
			if err := a.save(settings{Device: "fixture", Key: "test", Selected: &oldID, Protocol: "auto", ProviderSession: true}); err != nil {
				t.Fatal(err)
			}
			q := rpcRequest{Method: "tunnel.restart"}
			q.Params.ID, q.Params.Protocol = &newID, "auto"
			_, err = a.call(context.Background(), q)
			wantID, wantStops := oldID, int32(1)
			if scenario == "success" {
				wantID = newID
			}
			if scenario == "unavailable" || scenario == "tls-failure" {
				wantStops = 0
			}
			if scenario == "tls-failure" && requests.Load() != 0 {
				t.Fatal("provider received a request after TLS verification failed")
			}
			if (err == nil) != (scenario == "success") || a.cfg.Selected == nil || *a.cfg.Selected != wantID || state.Load() != 2 || stops.Load() != wantStops || !a.cfg.ProviderSession {
				t.Fatalf("switch failed: err=%v cfg=%v state=%d stops=%d", err, a.cfg.Selected, state.Load(), stops.Load())
			}
		})
	}
}
