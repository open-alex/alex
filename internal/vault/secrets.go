package vault

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
)

const (
	vaultMasterKeyRel = "vault/master.key"
	vaultSecretsRel   = "vault/secrets.json"
)

type sealedSecretEntry struct {
	TenantID    string    `json:"tenant_id"`
	SpaceID     string    `json:"space_id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	SealedB64   string    `json:"sealed_b64"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// FileSecretStore implements domain.SecretStore backed by XChaCha20-Poly1305 AEAD files
// inside $ALEX_HOME/hubs/<hub_id>/vault/ via os.Root containment.
type FileSecretStore struct {
	hubRoot   *fsroot.HubRoot
	ioSem     chan struct{} // ctx-aware cap-1 semaphore serializing secrets.json read-modify-write without holding a mutex across disk I/O
	masterKey []byte
}

func (s *FileSecretStore) acquireIO(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case s.ioSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *FileSecretStore) releaseIO() {
	<-s.ioSem
}

// OpenFileSecretStore loads or initializes the Hub Vault master key from:
//  1. ALEX_VAULT_MASTER_KEY environment variable (highest precedence)
//  2. Native OS Keychain (when ALEX_VAULT_USE_KEYCHAIN=1 is set)
//  3. $ALEX_HOME/hubs/<hub_id>/vault/master.key (0600, os.Root-contained fallback)
func OpenFileSecretStore(hubRoot *fsroot.HubRoot) (*FileSecretStore, error) {
	var kc KeychainBackend
	if strings.TrimSpace(os.Getenv("ALEX_VAULT_USE_KEYCHAIN")) == "1" {
		kc = DefaultKeychain()
	}
	return OpenFileSecretStoreWithKeychain(hubRoot, kc)
}

// OpenFileSecretStoreWithKeychain loads or initializes the Hub Vault master key using an
// optional OS Keychain backend before falling back to the 0600 file under hubRoot.
func OpenFileSecretStoreWithKeychain(hubRoot *fsroot.HubRoot, kc KeychainBackend) (*FileSecretStore, error) {
	if hubRoot == nil || hubRoot.Root == nil {
		return nil, fmt.Errorf("vault.open_secrets: hub root unavailable")
	}
	key, err := loadOrCreateMasterKey(hubRoot, kc)
	if err != nil {
		return nil, err
	}
	return &FileSecretStore{
		hubRoot:   hubRoot,
		ioSem:     make(chan struct{}, 1),
		masterKey: key,
	}, nil
}

func loadOrCreateMasterKey(hubRoot *fsroot.HubRoot, kc KeychainBackend) ([]byte, error) {
	if envHex := strings.TrimSpace(os.Getenv("ALEX_VAULT_MASTER_KEY")); envHex != "" {
		raw, err := hex.DecodeString(envHex)
		if err != nil || len(raw) != chacha20poly1305.KeySize {
			return nil, fmt.Errorf("vault.master_key: ALEX_VAULT_MASTER_KEY must be %d-byte hex", chacha20poly1305.KeySize)
		}
		return raw, nil
	}
	if kc != nil {
		if kcHex, err := kc.Get(keychainServiceName, keychainAccount(hubRoot.HubID)); err == nil {
			decoded, decErr := hex.DecodeString(strings.TrimSpace(kcHex))
			if decErr != nil || len(decoded) != chacha20poly1305.KeySize {
				return nil, fmt.Errorf("vault.master_key: corrupted keychain entry")
			}
			return decoded, nil
		}
	}
	raw, err := hubRoot.Root.ReadFile(filepath.FromSlash(vaultMasterKeyRel))
	if err == nil {
		decoded, decErr := hex.DecodeString(strings.TrimSpace(string(raw)))
		if decErr != nil || len(decoded) != chacha20poly1305.KeySize {
			return nil, fmt.Errorf("vault.master_key: corrupted key file")
		}
		return decoded, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("vault.master_key.read: %w", err)
	}
	key, err := GenerateMasterKey()
	if err != nil {
		return nil, err
	}
	keyHex := hex.EncodeToString(key)
	if kc != nil {
		if setErr := kc.Set(keychainServiceName, keychainAccount(hubRoot.HubID), keyHex); setErr == nil {
			return key, nil
		}
	}
	if err := hubRoot.WriteAtomic(filepath.FromSlash(vaultMasterKeyRel), []byte(keyHex+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("vault.master_key.write: %w", err)
	}
	return key, nil
}

// PutSecret encrypts and atomically stores a secret bound to (tenant_id, space_id, name).
func (s *FileSecretStore) PutSecret(ctx context.Context, scope domain.AuthScope, spaceID, name, description string, plaintext []byte) error {
	if strings.TrimSpace(name) == "" || len(plaintext) == 0 {
		return fmt.Errorf("secret name and plaintext required: %w", domain.ErrInvalidInput)
	}
	if err := validateScopeSegment("tenant_id", scope.TenantID); err != nil {
		return err
	}
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	if err := validateScopeSegment("space_id", spaceID); err != nil {
		return err
	}
	if err := validateScopeSegment("name", name); err != nil {
		return err
	}
	sealed, err := EncryptSecret(s.masterKey, plaintext, scope.TenantID, spaceID, name)
	if err != nil {
		return err
	}

	if err := s.acquireIO(ctx); err != nil {
		return err
	}
	defer s.releaseIO()
	entries, err := s.loadEntriesLocked()
	if err != nil {
		return err
	}
	key := secretMapKey(scope.TenantID, spaceID, name)
	entries[key] = sealedSecretEntry{
		TenantID:    scope.TenantID,
		SpaceID:     spaceID,
		Name:        name,
		Description: description,
		SealedB64:   base64.StdEncoding.EncodeToString(sealed),
		UpdatedAt:   time.Now().UTC(),
	}
	return s.saveEntriesLocked(entries)
}

// ListSecrets returns non-sensitive secret metadata for (tenant, optional space).
func (s *FileSecretStore) ListSecrets(ctx context.Context, scope domain.AuthScope, spaceID string) ([]domain.SecretMetadata, error) {
	if err := validateScopeSegment("tenant_id", scope.TenantID); err != nil {
		return nil, err
	}
	if err := s.acquireIO(ctx); err != nil {
		return nil, err
	}
	entries, err := s.loadEntriesLocked()
	s.releaseIO()
	if err != nil {
		return nil, err
	}
	out := make([]domain.SecretMetadata, 0, len(entries))
	for _, e := range entries {
		if e.TenantID != scope.TenantID {
			continue
		}
		if spaceID != "" && e.SpaceID != spaceID {
			continue
		}
		out = append(out, domain.SecretMetadata{
			TenantID:    e.TenantID,
			SpaceID:     e.SpaceID,
			Name:        e.Name,
			Description: e.Description,
			UpdatedAt:   e.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SpaceID != out[j].SpaceID {
			return out[i].SpaceID < out[j].SpaceID
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// DeleteSecret removes a secret from the Vault store.
func (s *FileSecretStore) DeleteSecret(ctx context.Context, scope domain.AuthScope, spaceID, name string) error {
	if err := validateScopeSegment("tenant_id", scope.TenantID); err != nil {
		return err
	}
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	if err := validateScopeSegment("space_id", spaceID); err != nil {
		return err
	}
	if err := validateScopeSegment("name", name); err != nil {
		return err
	}
	if err := s.acquireIO(ctx); err != nil {
		return err
	}
	defer s.releaseIO()
	entries, err := s.loadEntriesLocked()
	if err != nil {
		return err
	}
	key := secretMapKey(scope.TenantID, spaceID, name)
	if _, ok := entries[key]; !ok {
		return domain.ErrNotFound
	}
	delete(entries, key)
	return s.saveEntriesLocked(entries)
}

// ResolveSecret decrypts a secret enforcing exact (tenant, space, name) AAD scope binding.
func (s *FileSecretStore) ResolveSecret(ctx context.Context, scope domain.AuthScope, spaceID, name string) ([]byte, error) {
	if err := validateScopeSegment("tenant_id", scope.TenantID); err != nil {
		return nil, err
	}
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	if err := validateScopeSegment("space_id", spaceID); err != nil {
		return nil, err
	}
	if err := validateScopeSegment("name", name); err != nil {
		return nil, err
	}
	if err := s.acquireIO(ctx); err != nil {
		return nil, err
	}
	entries, err := s.loadEntriesLocked()
	s.releaseIO()
	if err != nil {
		return nil, err
	}
	e, ok := entries[secretMapKey(scope.TenantID, spaceID, name)]
	if !ok {
		return nil, domain.ErrNotFound
	}
	sealed, err := base64.StdEncoding.DecodeString(e.SealedB64)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	return DecryptSecret(s.masterKey, sealed, scope.TenantID, spaceID, name)
}

func (s *FileSecretStore) loadEntriesLocked() (map[string]sealedSecretEntry, error) {
	raw, err := s.hubRoot.Root.ReadFile(filepath.FromSlash(vaultSecretsRel))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make(map[string]sealedSecretEntry), nil
		}
		return nil, fmt.Errorf("vault.load_secrets: %w", err)
	}
	var entries map[string]sealedSecretEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("vault.parse_secrets: %w", err)
	}
	if entries == nil {
		entries = make(map[string]sealedSecretEntry)
	}
	return entries, nil
}

func (s *FileSecretStore) saveEntriesLocked(entries map[string]sealedSecretEntry) error {
	raw, err := json.Marshal(entries)
	if err != nil {
		return fmt.Errorf("vault.marshal_secrets: %w", err)
	}
	return s.hubRoot.WriteAtomic(filepath.FromSlash(vaultSecretsRel), raw, 0o600)
}

func secretMapKey(tenantID, spaceID, name string) string {
	return tenantID + "|" + spaceID + "|" + name
}
