package mech

// Key persistence.
//
// One opaque blob at %LOCALAPPDATA%\mech\keys.dat whose plaintext is JSON
// {"<provider>":"<key>"}. Sealing is Windows DPAPI in user scope, so the blob
// is readable only by the Windows account that wrote it. protect/unprotect
// live in the build-tagged files so this file stays platform-independent.
//
// LoadKeys and LoadRaw never fail loudly: a missing, corrupt, or
// undecryptable store yields an empty map, because a broken keystore must not
// stop the app from starting.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// localAppDataOverride redirects storePath in tests. Empty in production.
// Tests set this instead of mutating the process environment, which would
// race across parallel tests.
var localAppDataOverride string

// storePath returns the key file's path and whether a store is usable.
func storePath() (string, bool) {
	base := localAppDataOverride
	if base == "" {
		v := os.Getenv("LOCALAPPDATA")
		if v == "" {
			return "", false
		}
		base = v
	}
	return filepath.Join(base, "mech", "keys.dat"), true
}

// SaveKey stores key for preset, leaving every other provider's key intact.
func SaveKey(preset ProviderID, key string) error {
	keys := LoadRaw()
	keys[string(preset)] = key
	return writeKeys(keys)
}

// ForgetKey removes preset's key. An absent key is not an error.
func ForgetKey(preset ProviderID) error {
	keys := LoadRaw()
	delete(keys, string(preset))
	return writeKeys(keys)
}

// LoadKeys returns every stored key by provider. Never nil.
func LoadKeys() map[ProviderID]string {
	raw := LoadRaw()
	out := make(map[ProviderID]string, len(raw))
	for k, v := range raw {
		out[ProviderID(k)] = v
	}
	return out
}

// LoadRaw returns the store keyed by raw provider string. Never nil.
func LoadRaw() map[string]string {
	empty := map[string]string{}

	path, ok := storePath()
	if !ok {
		return empty
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	plain, err := unprotect(blob)
	if err != nil {
		return empty
	}

	var keys map[string]string
	if err := json.Unmarshal(plain, &keys); err != nil || keys == nil {
		return empty
	}
	return keys
}

// writeKeys seals the whole map and replaces the store atomically enough for
// a single-blob design: one WriteFile, 0600, parent dirs created on demand.
func writeKeys(keys map[string]string) error {
	path, ok := storePath()
	if !ok {
		return errors.New("keystore: %LOCALAPPDATA% is not set")
	}
	plain, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	sealed, err := protect(plain)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, sealed, 0o600)
}
