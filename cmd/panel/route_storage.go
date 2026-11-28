package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
)

// The RAM cache is keyed by the durable document's hash. A compiler running
// in a separate process can only pick up downloads for its own configuration.
type routeCache struct {
	Lists      map[string]string `json:"lists,omitempty"`
	Exceptions map[string]string `json:"exceptions,omitempty"`
}

func splitRouteStorage(doc routeDocument) (routeDocument, routeCache) {
	split := func(rows []sourceList) ([]sourceList, map[string]string) {
		refs := slices.Clone(rows)
		cache := make(map[string]string)
		for i, row := range rows {
			refs[i] = sourceList{URL: row.URL}
			seed, builtin := presetSeeds[row.URL]
			if !row.pending && (!builtin || row.Text != seed.Text) {
				cache[row.URL] = row.Text
			}
		}
		return refs, cache
	}
	var cache routeCache
	doc.Lists, cache.Lists = split(doc.Lists)
	doc.Exceptions.Lists, cache.Exceptions = split(doc.Exceptions.Lists)
	doc.Files = slices.Clone(doc.Files)
	doc.Exceptions.Files = slices.Clone(doc.Exceptions.Files)
	for _, files := range [][]storedRuleFile{doc.Files, doc.Exceptions.Files} {
		for i, file := range files {
			if file == russianFile {
				files[i] = storedRuleFile{Name: russianName, Builtin: "sota-ru"}
			}
		}
	}
	return doc, cache
}

func (doc *routeDocument) restoreRouteCache(cache routeCache) {
	restore := func(rows []sourceList, bodies map[string]string) {
		for i, row := range rows {
			if body, ok := bodies[row.URL]; ok {
				rows[i] = sourceList{URL: row.URL, Text: body}
			} else if seed, ok := presetSeeds[row.URL]; ok {
				rows[i] = seed
			} else {
				rows[i] = sourceList{URL: row.URL, pending: true}
			}
		}
	}
	restore(doc.Lists, cache.Lists)
	restore(doc.Exceptions.Lists, cache.Exceptions)
	for _, files := range [][]storedRuleFile{doc.Files, doc.Exceptions.Files} {
		for i, file := range files {
			if file.Builtin == "sota-ru" {
				files[i] = russianFile
			}
		}
	}
}

func cachePath(hash string) string { return routeRuntime + "route-cache." + hash }

func readRouteCache(path string) (routeCache, error) {
	var cache routeCache
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cache, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &cache)
	}
	return cache, err
}

func (cache routeCache) write(path string) error {
	if len(cache.Lists)+len(cache.Exceptions) == 0 {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	data, err := json.Marshal(cache)
	if err != nil {
		return err
	}
	return atomicFile(path, data)
}

// Changing downloaded bodies must never commit UCI, even when applying the
// new policy fails. Keep the previous cache available for rollback.
func applyRouteCache(path string, before, after routeDocument, apply func() error) error {
	_, next := splitRouteStorage(after)
	if err := next.write(path); err != nil {
		return err
	}
	if apply != nil {
		if err := apply(); err != nil {
			_, old := splitRouteStorage(before)
			if restoreErr := old.write(path); restoreErr != nil {
				return fmt.Errorf("Не удалось восстановить кэш списков: %w", restoreErr)
			}
			if restoreErr := apply(); restoreErr != nil {
				return fmt.Errorf("Не удалось восстановить сетевые службы: %w", restoreErr)
			}
			return err
		}
	}
	return nil
}
