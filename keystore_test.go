package mech

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// useTempStore points the keystore at a throwaway dir for the duration of the
// test. Package var, not env: no cross-test race.
func useTempStore(t *testing.T) string {
	t.Helper()
	old := localAppDataOverride
	localAppDataOverride = t.TempDir()
	t.Cleanup(func() { localAppDataOverride = old })
	return localAppDataOverride
}

// readBlob returns the raw on-disk bytes, failing the test if unreadable.
func readBlob(t *testing.T) []byte {
	t.Helper()
	path, ok := storePath()
	if !ok {
		t.Fatal("storePath reports no usable store")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading store: %v", err)
	}
	return b
}

// TestRoundTripEncrypted checks a throwaway key survives a save/load cycle and
// that it is NOT readable on disk. The plaintext-leak check is the whole
// point of the module — everything else is plumbing.
func TestRoundTripEncrypted(t *testing.T) {
	useTempStore(t)

	const secret = "sk-test-0123456789-DO-NOT-LEAK"
	if err := SaveKey(OpenRouter, secret); err != nil {
		t.Fatalf("SaveKey: %v", err)
	}

	if got := LoadKeys()[OpenRouter]; got != secret {
		t.Errorf("LoadKeys[OpenRouter] = %q, want %q", got, secret)
	}

	blob := readBlob(t)
	if bytes.Contains(blob, []byte(secret)) {
		t.Error("key present in plaintext in the on-disk blob")
	}
	if bytes.Contains(blob, []byte("openrouter")) {
		t.Error("provider id present in plaintext in the on-disk blob")
	}
}

// TestSiblingsNotClobbered is the bug a naive per-key store has: saving
// provider A must not drop provider B.
func TestSiblingsNotClobbered(t *testing.T) {
	useTempStore(t)

	if err := SaveKey(OpenAI, "sk-openai"); err != nil {
		t.Fatalf("SaveKey(OpenAI): %v", err)
	}
	if err := SaveKey(Anthropic, "sk-anthropic"); err != nil {
		t.Fatalf("SaveKey(Anthropic): %v", err)
	}

	keys := LoadKeys()
	if keys[OpenAI] != "sk-openai" {
		t.Errorf("keys[OpenAI] = %q, want %q", keys[OpenAI], "sk-openai")
	}
	if keys[Anthropic] != "sk-anthropic" {
		t.Errorf("keys[Anthropic] = %q, want %q", keys[Anthropic], "sk-anthropic")
	}

	// ForgetKey removes one entry and leaves the sibling alone.
	if err := ForgetKey(OpenAI); err != nil {
		t.Fatalf("ForgetKey(OpenAI): %v", err)
	}
	keys = LoadKeys()
	if _, ok := keys[OpenAI]; ok {
		t.Error("keys[OpenAI] still present after ForgetKey")
	}
	if keys[Anthropic] != "sk-anthropic" {
		t.Errorf("ForgetKey(OpenAI) clobbered Anthropic: got %q", keys[Anthropic])
	}
}

// TestCorruptYieldsEmptyMap pins the startup-safety rule: an undecryptable
// store degrades to "no keys", never an error and never a panic.
func TestCorruptYieldsEmptyMap(t *testing.T) {
	useTempStore(t)

	path, ok := storePath()
	if !ok {
		t.Fatal("storePath reports no usable store")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Not a DPAPI blob at all.
	if err := os.WriteFile(path, []byte("definitely not a DPAPI blob"), 0o600); err != nil {
		t.Fatalf("seeding corrupt store: %v", err)
	}

	if keys := LoadKeys(); len(keys) != 0 {
		t.Errorf("LoadKeys on corrupt store = %v, want empty", keys)
	}
	if raw := LoadRaw(); raw == nil {
		t.Error("LoadRaw returned nil, want an empty map")
	} else if len(raw) != 0 {
		t.Errorf("LoadRaw on corrupt store = %v, want empty", raw)
	}

	// A zero-byte file is the other cheap way to end up with garbage.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("truncating store: %v", err)
	}
	if keys := LoadKeys(); len(keys) != 0 {
		t.Errorf("LoadKeys on empty store = %v, want empty", keys)
	}

	// Missing file: same story.
	if err := os.Remove(path); err != nil {
		t.Fatalf("removing store: %v", err)
	}
	if keys := LoadKeys(); len(keys) != 0 {
		t.Errorf("LoadKeys with no store = %v, want empty", keys)
	}
}
