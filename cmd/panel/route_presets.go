package main

import (
	"context"
	"embed"
	"fmt"
	"os"
	"slices"
)

//go:embed presets/*.txt
var bundledRules embed.FS

type servicePreset struct {
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	URL          string `json:"url"`
	versionAdded int
}

const currentPresetVersion = 3

var servicePresets, presetSeeds = buildPresetCatalog()

const russianName = "Российские сайты (Sota Connect).txt"

//go:embed presets/sota-ru.txt
var russianRules string

var russianFile = storedRuleFile{Name: russianName, Text: russianRules}

const previousRussianURL = "https://raw.githubusercontent.com/s3xys4s/sotavpn-owrt-luci/master/cmd/panel/presets/sota-ru.txt"

var russianPreset = servicePreset{Name: "Российские сайты", Kind: "mixed", URL: "https://raw.githubusercontent.com/s3xys4s/sotavpn-router/master/cmd/panel/presets/sota-ru.txt"}
var telegramPreset = servicePreset{Name: "Telegram", Kind: "cidr4", URL: "https://core.telegram.org/resources/cidr.txt", versionAdded: 1}

//go:embed presets/telegram.txt
var telegramRules string

func buildPresetCatalog() ([]servicePreset, map[string]sourceList) {
	var catalog []servicePreset
	seeds := make(map[string]sourceList)
	for _, p := range []struct {
		id, name, query string
		versionAdded    int
	}{
		{"youtube", "YouTube", "site=youtube.com", 0},
		{"discord", "Discord", "group=discord", 0},
		{"meta", "Meta", "site=facebook.com&site=messenger.com&site=whatsapp.com", 0},
		{"instagram", "Instagram", "site=instagram.com", 0},
		{"twitter", "Twitter / X", "site=x.com", 0},
		{"chatgpt", "ChatGPT", "site=chatgpt.com", 2},
	} {
		for _, kind := range []string{"domains", "cidr4"} {
			item := servicePreset{Name: p.name, Kind: kind, URL: "https://iplist.opencck.org/?format=text&data=" + kind + "&" + p.query, versionAdded: p.versionAdded}
			data, err := bundledRules.ReadFile("presets/" + p.id + "-" + kind + ".txt")
			if err != nil {
				panic(err)
			}
			seeds[item.URL] = sourceList{URL: item.URL, Text: string(data)}
			catalog = append(catalog, item)
		}
	}
	catalog = append(catalog, telegramPreset)
	seeds[telegramPreset.URL] = sourceList{URL: telegramPreset.URL, Text: telegramRules}
	seeds[russianPreset.URL] = sourceList{URL: russianPreset.URL, Text: russianRules}
	return catalog, seeds
}

type exceptionSettings struct {
	Rules   string          `json:"rules"`
	Sources []string        `json:"sources"`
	Files   []ruleFileInput `json:"files"`
}

type storedExceptions struct {
	Manual string           `json:"manual,omitempty"`
	Lists  []sourceList     `json:"lists,omitempty"`
	Files  []storedRuleFile `json:"files,omitempty"`
}

func (s storedExceptions) public() *exceptionSettings {
	e := &exceptionSettings{Rules: s.Manual}
	for _, src := range s.Lists {
		e.Sources = append(e.Sources, src.URL)
	}
	for _, file := range s.Files {
		e.Files = append(e.Files, file.reference())
	}
	return e
}

func (s storedExceptions) combined() (routeList, error) {
	return (routeDocument{Manual: s.Manual, Lists: s.Lists, Files: s.Files}).combined()
}

func prepareExceptions(ctx context.Context, input *exceptionSettings, old storedExceptions) (storedExceptions, error) {
	if input == nil {
		return old, nil
	}
	if _, err := parseList(input.Rules); err != nil {
		return old, fmt.Errorf("Исключения: %w", err)
	}
	saved := old.Files
	if input.Files != nil {
		saved = append(slices.Clone(old.Files), russianFile)
	}
	files, err := resolveRuleFiles(input.Files, saved)
	if err != nil {
		return old, fmt.Errorf("Исключения: %w", err)
	}
	addresses := input.Sources
	if addresses == nil {
		addresses = old.public().Sources
	}
	lists, err := loadLists(ctx, listClient, addresses, old.Lists)
	if err != nil {
		return old, fmt.Errorf("Исключения: %w", err)
	}
	return storedExceptions{Manual: input.Rules, Lists: lists, Files: files}, nil
}

func installRouteDefaults() error {
	n, err := getNetwork()
	if err != nil || n.document.PresetVersion >= currentPresetVersion && n.ruleFormat == "3" {
		return err
	}
	oldHash := n.storedHash
	upgradePresets(&n.document)
	if err := persistNetwork(&n); err != nil {
		return err
	}
	if oldHash != "" && oldHash != n.storedHash {
		os.Remove(routeListFile + "." + oldHash)
		os.Remove(cachePath(oldHash))
	}
	return nil
}

func upgradePresets(doc *routeDocument) {
	if doc.PresetVersion >= currentPresetVersion {
		return
	}
	add := func(rows *[]sourceList, p servicePreset) {
		if !slices.ContainsFunc(*rows, func(row sourceList) bool { return row.URL == p.URL }) {
			*rows = append(*rows, presetSeeds[p.URL])
		}
	}
	for _, preset := range servicePresets {
		if !doc.DefaultsInstalled || preset.versionAdded > doc.PresetVersion {
			add(&doc.Lists, preset)
		}
	}
	rows := doc.Exceptions.Lists
	if slices.ContainsFunc(rows, func(row sourceList) bool { return row.URL == russianPreset.URL }) {
		doc.Exceptions.Lists = slices.DeleteFunc(rows, func(row sourceList) bool { return row.URL == previousRussianURL })
	} else {
		for i := range rows {
			if rows[i].URL == previousRussianURL {
				rows[i].URL = russianPreset.URL
			}
		}
	}
	if !doc.DefaultsInstalled {
		add(&doc.Exceptions.Lists, russianPreset)
	}
	if doc.PresetVersion < 1 && slices.Contains(doc.Exceptions.Files, russianFile) {
		doc.Exceptions.Files = slices.DeleteFunc(doc.Exceptions.Files, func(f storedRuleFile) bool { return f == russianFile })
		add(&doc.Exceptions.Lists, russianPreset)
	}
	doc.DefaultsInstalled = true
	doc.PresetVersion = currentPresetVersion
}
