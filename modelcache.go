package mech

// Model catalog cache: the last live-fetched model list per provider, kept
// in models.json beside settings.json. The launch prefetch refreshes it in
// the background, but the picker should open on the real list instantly
// instead of the built-in fallback while that fetch is still in flight —
// so boot hydrates from here first and lets the prefetch overwrite.
//
// It is its own file, not a Settings field: Settings ride along in every
// 250ms snapshot poll, and a full provider catalog in each one would bloat
// exactly the payload the snapshot design works to keep small.

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ModelCache is provider id -> last fetched catalog for that provider.
type ModelCache map[ProviderID][]ModelInfo

// modelCachePath returns the cache file's path, beside settings.json.
func modelCachePath() (string, bool) {
	sp, ok := settingsPath()
	if !ok {
		return "", false
	}
	return filepath.Join(filepath.Dir(sp), "models.json"), true
}

// LoadModelCache returns the saved catalogs. A missing, unreadable or
// corrupt file yields an empty cache: the prefetch will refill it.
func LoadModelCache() ModelCache {
	path, ok := modelCachePath()
	if !ok {
		return nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var c ModelCache
	if err := json.Unmarshal(body, &c); err != nil {
		return nil
	}
	return sanitizeModelCache(c)
}

// SaveModelCache replaces the cache file.
func SaveModelCache(c ModelCache) error {
	path, ok := modelCachePath()
	if !ok {
		return os.ErrNotExist
	}
	body, err := json.MarshalIndent(sanitizeModelCache(c), "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

// maxCachedModels bounds one provider's cached catalog. Real catalogs run
// to a few hundred; the cap only stops a corrupt or hostile file bloating
// startup.
const maxCachedModels = 1000

// sanitizeModelCache drops unknown providers, blank ids and duplicates.
func sanitizeModelCache(c ModelCache) ModelCache {
	if len(c) == 0 {
		return nil
	}
	out := make(ModelCache, len(c))
	for p, infos := range c {
		if _, ok := ParseProvider(string(p)); !ok {
			continue
		}
		seen := make(map[string]bool, len(infos))
		kept := make([]ModelInfo, 0, len(infos))
		for _, m := range infos {
			if m.ID == "" || seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			kept = append(kept, m)
			if len(kept) >= maxCachedModels {
				break
			}
		}
		if len(kept) > 0 {
			out[p] = kept
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
