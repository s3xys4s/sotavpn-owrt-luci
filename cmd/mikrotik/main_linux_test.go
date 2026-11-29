package main

import "testing"

func TestEnvironment(t *testing.T) {
	for _, k := range []string{"SOTA_ACCESS_KEY", "SOTA_SERVER_ID", "SOTA_PROTOCOL", "SOTA_HWID", "SOTA_MACHINE_ID", "SOTA_PROFILE_JSON"} {
		t.Setenv(k, "")
	}
	if _, err := environment(); err == nil {
		t.Fatal("accepted missing credentials")
	}
	t.Setenv("SOTA_ACCESS_KEY", "fixture")
	t.Setenv("SOTA_MACHINE_ID", "0123456789abcdef0123456789abcdef")
	discovery, err := environment()
	if err != nil || discovery.server != -1 || discovery.client.HWID != "3eb1bd439947eb762998e566ccc2e099c791118b2f40579cc4f7da2b5061b7f9" {
		t.Fatal("invalid discovery mode or derived identity", err)
	}
	t.Setenv("SOTA_HWID", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("SOTA_SERVER_ID", "7")
	c, err := environment()
	if err != nil || c.server != 7 || c.protocol != "auto" || c.client.HWID != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatal("invalid defaults", err)
	}
	for raw, want := range map[string]int64{"auto": autoServer, "0": 0, "": catalogServer} {
		t.Setenv("SOTA_SERVER_ID", raw)
		if cfg, err := environment(); err != nil || cfg.server != want {
			t.Fatalf("server %q: got %d, %v", raw, cfg.server, err)
		}
	}
	for _, invalid := range []string{"-2", "automatic", "9223372036854775808"} {
		t.Setenv("SOTA_SERVER_ID", invalid)
		if _, err := environment(); err == nil {
			t.Fatalf("accepted invalid ID %q", invalid)
		}
	}
	t.Setenv("SOTA_PROFILE_JSON", `{"outbounds":[{"type":"shadowsocks","tag":"proxy","server":"127.0.0.1","server_port":10001,"method":"aes-256-gcm","password":"fixture"}]}`)
	if _, err = environment(); err == nil {
		t.Fatal("allowed two provisioning modes")
	}
	t.Setenv("SOTA_ACCESS_KEY", "")
	c, err = environment()
	if err != nil || len(c.fixture) == 0 {
		t.Fatal("valid fixture rejected", err)
	}
	t.Setenv("SOTA_PROTOCOL", "bogus")
	if _, err = environment(); err == nil {
		t.Fatal("unknown protocol accepted")
	}
}
