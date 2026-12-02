package main

import (
	"slices"
	"strings"
	"testing"
)

func TestBundledListsUsePlainRules(t *testing.T) {
	if len(servicePresets) != 13 {
		t.Fatal("missing service lists")
	}
	for _, p := range servicePresets {
		seed := presetSeeds[p.URL]
		list, err := parseSourceEntries(seed.Text)
		if err != nil || len(list.domains)+len(list.ips) == 0 {
			t.Fatalf("%s %s: %v", p.Name, p.Kind, err)
		}
		if strings.ContainsAny(seed.Text, ",") || p != telegramPreset && !strings.Contains(p.URL, "format=text") {
			t.Fatal(p.URL)
		}
	}
	list, err := parseEntries(russianRules)
	if err != nil || len(list.ips) != 8580 || !slices.Contains(list.domains, "*.ru") || !slices.Contains(list.domains, "-.yandex-pogoda.static-storage.net") || strings.Contains(russianRules, "+.") {
		t.Fatalf("RU snapshot: %d networks, %v", len(list.ips), err)
	}
}

func TestUpgradeURLPresets(t *testing.T) {
	custom := storedRuleFile{Name: russianName, Text: "custom.example"}
	d := routeDocument{DefaultsInstalled: true, Exceptions: storedExceptions{Files: []storedRuleFile{custom, russianFile}}}
	upgradePresets(&d)
	if len(d.Lists) != 3 || !slices.Contains(d.Lists, presetSeeds[telegramPreset.URL]) || !slices.Equal(d.Exceptions.Files, []storedRuleFile{custom}) || len(d.Exceptions.Lists) != 1 || d.Exceptions.Lists[0].URL != russianPreset.URL {
		t.Fatal("upgrade must preserve edits and convert the exact bundled exception")
	}
	d.Lists = nil
	d.Exceptions.Lists = nil
	upgradePresets(&d)
	if len(d.Lists)+len(d.Exceptions.Lists) != 0 {
		t.Fatal("deleted presets returned after restart")
	}
	deleted := routeDocument{DefaultsInstalled: true}
	upgradePresets(&deleted)
	if len(deleted.Exceptions.Lists) != 0 {
		t.Fatal("upgrade resurrected deleted exception")
	}
	list, err := parseSourceEntries(telegramRules)
	if err != nil || len(list.ips) != 9 || !slices.Contains(list.ips, "149.154.160.0/20") {
		t.Fatal("Telegram dual-stack feed", err)
	}
	if _, err = parseSourceEntries("192.0.2.1\n2001:db8::/129"); err == nil {
		t.Fatal("invalid IPv6 prefix accepted")
	}
}

func TestChatGPTPresetsUpgradeOnce(t *testing.T) {
	const base = "https://iplist.opencck.org/?format=text&data="
	domains := base + "domains&site=chatgpt.com"
	cidrs := base + "cidr4&site=chatgpt.com"
	fresh := routeDocument{}
	upgradePresets(&fresh)
	for _, url := range []string{domains, cidrs} {
		if !slices.Contains(fresh.Lists, presetSeeds[url]) {
			t.Fatalf("missing ChatGPT source %s on fresh install", url)
		}
	}
	parsed, err := parseSourceEntries(presetSeeds[domains].Text)
	if err != nil || !slices.Contains(parsed.domains, "-.chatgpt.com") || !slices.Contains(parsed.domains, "-.auth.openai.com") {
		t.Fatal("missing ChatGPT or login domain in the offline copy", err)
	}
	parsed, err = parseSourceEntries(presetSeeds[cidrs].Text)
	if err != nil || len(parsed.ips) == 0 || len(parsed.domains) != 0 {
		t.Fatal("invalid ChatGPT IPv4 list", err)
	}
	existing := sourceList{URL: domains, Text: "custom.example"}
	d := routeDocument{DefaultsInstalled: true, PresetVersion: 1, Lists: []sourceList{existing}}
	upgradePresets(&d)
	if !slices.Equal(d.Lists, []sourceList{existing, presetSeeds[cidrs]}) || len(d.Exceptions.Lists) != 0 {
		t.Fatal("upgrade must preserve existing URLs and previously deleted presets")
	}
	d.Lists = []sourceList{existing}
	upgradePresets(&d)
	if !slices.Equal(d.Lists, []sourceList{existing}) {
		t.Fatal("deleted ChatGPT source was reinstalled")
	}
}

func TestDomainExceptionTargets(t *testing.T) {
	route := string(domainSetConfig([]string{"*.mixed.example"}, "resolved"))
	excluded := string(domainSetConfig([]string{"-.mixed.example"}, "bypass_resolved"))
	want, bypass := "nftset /*.mixed.example/#4:inet#sota_guard#resolved\n", "nftset /-.mixed.example/#4:inet#sota_guard#bypass_resolved\n"
	if entwareBuild {
		want, bypass = "ipset /*.mixed.example/#4:sota_resolved\n", "ipset /-.mixed.example/#4:sota_bypass_resolved\n"
	}
	if route != want || excluded != bypass {
		t.Fatal(route, excluded)
	}
}

func TestRenamedRussianPreset(t *testing.T) {
	custom := sourceList{URL: "https://example.com/list"}
	for _, tc := range []struct{ before, after []sourceList }{
		{[]sourceList{custom}, []sourceList{custom}},
		{[]sourceList{{URL: previousRussianURL, Text: "saved"}, custom}, []sourceList{{URL: russianPreset.URL, Text: "saved"}, custom}},
		{[]sourceList{{URL: previousRussianURL}, {URL: russianPreset.URL}, custom}, []sourceList{{URL: russianPreset.URL}, custom}},
	} {
		d := routeDocument{PresetVersion: 2, DefaultsInstalled: true, Exceptions: storedExceptions{Lists: tc.before}}
		upgradePresets(&d)
		if !slices.Equal(d.Exceptions.Lists, tc.after) {
			t.Fatal(d.Exceptions.Lists)
		}
	}
}
