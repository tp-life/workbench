package crypto

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateAndEncryptDecrypt(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "master.key")

	c1, err := LoadOrCreate(keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	raw, err := os.ReadFile(keyPath)
	if err != nil || len(raw) != 32 {
		t.Fatalf("expected 32-byte key on disk, got len=%d err=%v", len(raw), err)
	}

	// Reloading same key decrypts ciphertexts created by first instance.
	ct, err := c1.Encrypt("top-secret-payload")
	if err != nil || ct == "" || ct == "top-secret-payload" {
		t.Fatalf("Encrypt failed: ct=%q err=%v", ct, err)
	}
	c2, err := LoadOrCreate(keyPath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	pt, err := c2.Decrypt(ct)
	if err != nil || pt != "top-secret-payload" {
		t.Fatalf("Decrypt = %q err=%v", pt, err)
	}

	// Empty strings pass through untouched.
	if s, err := c1.Encrypt(""); err != nil || s != "" {
		t.Fatalf("empty Encrypt = %q err=%v", s, err)
	}
	if s, err := c1.Decrypt(""); err != nil || s != "" {
		t.Fatalf("empty Decrypt = %q err=%v", s, err)
	}

	// Wrong key fails authentication.
	other, err := FromKey(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(ct); err == nil {
		t.Fatal("expected Decrypt with wrong key to fail")
	}

	// Invalid key length rejected.
	if _, err := FromKey([]byte("short")); err == nil {
		t.Fatal("expected short key error")
	}
}

func TestKeychainMarkerRefusesSilentNewKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, KeychainMarker), []byte("keychain"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadOrCreate(filepath.Join(dir, "master.key"))
	if !errors.Is(err, ErrKeyInKeychain) {
		t.Fatalf("expected ErrKeyInKeychain, got %v", err)
	}
}
