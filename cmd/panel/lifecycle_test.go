package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestReconnectWritesOnlyRuntimeState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connection/disconnect" {
			t.Error("unexpected provider request")
		}
		w.Write([]byte("{}"))
	}))
	defer server.Close()
	a := &app{file: filepath.Join(t.TempDir(), "settings.json"), sessionClosedFile: filepath.Join(t.TempDir(), "closed"), origin: server.URL}
	if err := a.load(); err != nil {
		t.Fatal(err)
	}
	on, id := true, int64(3)
	s := a.cfg
	s.WantTunnel, s.Selected, s.Key, s.ProviderSession = &on, &id, "fixture", true
	if err := a.save(s); err != nil {
		t.Fatal(err)
	}
	// A hard link keeps the original inode alive across atomic replacements.
	witness := a.file + ".original"
	if err := os.Link(a.file, witness); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(witness)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := a.closeProvider(context.Background(), true); err != nil {
			t.Fatal(err)
		}
		warm := &app{file: a.file, sessionClosedFile: a.sessionClosedFile}
		cold := &app{file: a.file, sessionClosedFile: filepath.Join(t.TempDir(), "closed")}
		if warm.load() != nil || warm.cfg.ProviderSession || cold.load() != nil || !cold.cfg.ProviderSession {
			t.Fatal("lost provider recovery state")
		}
		if err := a.save(s); err != nil {
			t.Fatal(err)
		}
	}
	current, err := os.Stat(a.file)
	if err != nil || !os.SameFile(original, current) {
		t.Fatal("reconnection rewrote flash")
	}
	if err := a.setWanted(false); err != nil {
		t.Fatal(err)
	}
	if err := a.closeProvider(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	cold := &app{file: a.file}
	if cold.load() != nil || cold.cfg.ProviderSession || cold.wantsTunnel() || cold.cfg.Key != s.Key {
		t.Fatal("manual Stop did not survive reboot")
	}
}

func TestPersistentTunnelIntent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	a := &app{file: path}
	if err := a.load(); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		if err := a.setWanted(on); err != nil {
			t.Fatal(err)
		}
		fresh := &app{file: path}
		if err := fresh.load(); err != nil {
			t.Fatal(err)
		}
		if fresh.wantsTunnel() != on {
			t.Fatal("lost tunnel intent on restart")
		}
	}
}

func TestDoHEndpoint(t *testing.T) {
	for _, s := range []string{"", "https://dns.google/dns-query", "https://resolver.example:8443/dns-query?profile=family", "https://1.1.1.1/dns-query"} {
		if !validDoH(s) {
			t.Fatalf("valid DoH URL rejected: %q", s)
		}
	}
	for _, s := range []string{"http://dns.google/dns-query", "https://user@host/path", "https://host:/dns-query", "https://host:65536/path", "https://host/path\nserver 192.0.2.1", "https://host", "https://host/path#local", "https://host/'"} {
		if validDoH(s) {
			t.Fatalf("invalid DoH URL accepted: %q", s)
		}
	}
}
