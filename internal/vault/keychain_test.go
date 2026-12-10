package vault_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

type memKeychain struct {
	data map[string]string
	fail bool
}

func (m *memKeychain) Get(service, account string) (string, error) {
	if m.fail {
		return "", vault.ErrKeychainUnavailable
	}
	v, ok := m.data[service+"|"+account]
	if !ok {
		return "", vault.ErrKeychainUnavailable
	}
	return v, nil
}

func (m *memKeychain) Set(service, account, value string) error {
	if m.fail {
		return vault.ErrKeychainUnavailable
	}
	if m.data == nil {
		m.data = make(map[string]string)
	}
	m.data[service+"|"+account] = value
	return nil
}

func TestFileSecretStoreKeychainStorageAndFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()

	// 1. When OS Keychain succeeds, master key is stored in Keychain and NOT written to disk.
	home1, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hub1, err := home1.OpenHub("kc-hub", false)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() {
		if cErr := hub1.Close(); cErr != nil {
			t.Errorf("close hub1: %v", cErr)
		}
	}()

	kc := &memKeychain{}
	store1, err := vault.OpenFileSecretStoreWithKeychain(hub1, kc)
	if err != nil {
		t.Fatalf("OpenFileSecretStoreWithKeychain: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(hub1.BasePath, "vault", "master.key")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no on-disk master.key when keychain succeeded, got statErr=%v", statErr)
	}
	if err := store1.PutSecret(ctx, scope, "personal", "API_KEY", "test", []byte("top-secret-42")); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}

	// Reopen with same keychain and decrypt.
	store1b, err := vault.OpenFileSecretStoreWithKeychain(hub1, kc)
	if err != nil {
		t.Fatalf("reopen with keychain: %v", err)
	}
	plain, err := store1b.ResolveSecret(ctx, scope, "personal", "API_KEY")
	if err != nil || string(plain) != "top-secret-42" {
		t.Fatalf("ResolveSecret after keychain reopen: got %q err=%v", string(plain), err)
	}

	// 2. When OS Keychain is unavailable (headless/CI), fall back cleanly to 0600 file.
	home2, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome 2: %v", err)
	}
	hub2, err := home2.OpenHub("file-hub", false)
	if err != nil {
		t.Fatalf("OpenHub 2: %v", err)
	}
	defer func() {
		if cErr := hub2.Close(); cErr != nil {
			t.Errorf("close hub2: %v", cErr)
		}
	}()

	store2, err := vault.OpenFileSecretStoreWithKeychain(hub2, &memKeychain{fail: true})
	if err != nil {
		t.Fatalf("OpenFileSecretStoreWithKeychain fallback: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(hub2.BasePath, "vault", "master.key")); statErr != nil {
		t.Fatalf("expected fallback on-disk master.key, got %v", statErr)
	}
	if err := store2.PutSecret(ctx, scope, "personal", "FALLBACK_KEY", "test", []byte("ok")); err != nil {
		t.Fatalf("PutSecret fallback: %v", err)
	}
}
