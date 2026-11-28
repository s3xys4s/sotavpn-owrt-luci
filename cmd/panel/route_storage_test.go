package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRouteStorageMigrationAndColdBoot(t *testing.T) {
	seed := presetSeeds[servicePresets[0].URL]
	custom := sourceList{URL: "https://rules.example/cidr", Text: "198.51.100.9"}
	uploaded := storedRuleFile{Name: russianName, Text: "my.example"}
	// This is also the in-memory representation of a version 2 snapshot.
	doc := routeDocument{DefaultsInstalled: true, Manual: "manual.example", Lists: []sourceList{seed, custom},
		Exceptions: storedExceptions{Files: []storedRuleFile{uploaded, russianFile},
			Lists: []sourceList{{URL: custom.URL, Text: "direct.example"}}}}
	durable, cache := splitRouteStorage(doc)
	raw, err := json.Marshal(durable)
	if err != nil || bytes.Contains(raw, []byte("198.51.100.9")) || bytes.Contains(raw, []byte("direct.example")) || len(raw) > 1024 {
		t.Fatalf("unexpected durable document (%d bytes): %v", len(raw), err)
	}
	path := filepath.Join(t.TempDir(), "route-cache")
	if err := cache.write(path); err != nil {
		t.Fatal(err)
	}
	for _, cold := range []bool{false, true} {
		if cold {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		var loaded routeDocument
		if err := json.Unmarshal(raw, &loaded); err != nil {
			t.Fatal(err)
		}
		cache, err := readRouteCache(path)
		if err != nil {
			t.Fatal(err)
		}
		loaded.restoreRouteCache(cache)
		want := doc
		if cold {
			want.Lists = []sourceList{seed, {URL: custom.URL, pending: true}}
			want.Exceptions.Lists = []sourceList{{URL: custom.URL, pending: true}}
		}
		if !reflect.DeepEqual(want, loaded) {
			t.Fatalf("wrong restored lists, cold boot = %t", cold)
		}
	}
}

func TestRouteCacheRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache")
	doc := func(body string) routeDocument {
		return routeDocument{Lists: []sourceList{{URL: "https://test.example", Text: body}}}
	}
	old, next := doc("old.example"), doc("new.example")
	calls := 0
	err := applyRouteCache(path, old, next, func() error {
		cache, err := readRouteCache(path)
		if err != nil {
			t.Fatal(err)
		}
		calls++
		got := cache.Lists["https://test.example"]
		if calls == 1 && got == "new.example" {
			return errors.New("policy reload failed")
		}
		if calls != 2 || got != "old.example" {
			t.Fatalf("apply %d saw %q", calls, got)
		}
		return nil
	})
	if err == nil || calls != 2 {
		t.Fatal("failed to restore last working rules")
	}
}

func TestColdBootRetriesOnlyMissingAndAcceptsEmptySource(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	rows := []sourceList{presetSeeds[servicePresets[0].URL], {URL: server.URL, pending: true}}
	rows, failures := refreshSources(context.Background(), server.Client(), rows, true)
	if len(failures) != 1 || !rows[1].pending {
		t.Fatal("offline source lost its pending state")
	}
	rows, failures = refreshSources(context.Background(), server.Client(), rows, true)
	if len(failures) != 0 || rows[1].pending || rows[1].Text != "" || requests != 2 {
		t.Fatal("failed to load a valid empty list")
	}
	doc, cache := splitRouteStorage(routeDocument{Lists: rows})
	doc.restoreRouteCache(cache)
	if !reflect.DeepEqual(rows, doc.Lists) {
		t.Fatal("empty cached list became pending")
	}
}
