package vault

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/open-alex/alex/internal/domain"
)

// ErrDecryptFailed indicates ciphertext corruption or AAD scope mismatch.
var ErrDecryptFailed = errors.New("secret decryption failed")

// GenerateMasterKey generates a random 256-bit key for XChaCha20-Poly1305 encryption.
func GenerateMasterKey() ([]byte, error) {
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("vault.generate_master_key: %w", err)
	}
	return key, nil
}

// EncryptSecret seals plaintext using XChaCha20-Poly1305 with AAD bound to (tenant, space, name).
func EncryptSecret(masterKey, plaintext []byte, tenantID, spaceID, keyName string) ([]byte, error) {
	aad, err := formatAAD(tenantID, spaceID, keyName)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(masterKey)
	if err != nil {
		return nil, fmt.Errorf("vault.encrypt_secret.newx: %w", err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("vault.encrypt_secret.nonce: %w", err)
	}
	ciphertext := aead.Seal(nonce, nonce, plaintext, aad)
	return ciphertext, nil
}

// DecryptSecret opens a sealed secret, enforcing exact AAD scope match.
func DecryptSecret(masterKey, sealed []byte, tenantID, spaceID, keyName string) ([]byte, error) {
	if len(sealed) < chacha20poly1305.NonceSizeX {
		return nil, ErrDecryptFailed
	}
	aad, err := formatAAD(tenantID, spaceID, keyName)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(masterKey)
	if err != nil {
		return nil, fmt.Errorf("vault.decrypt_secret.newx: %w", err)
	}
	nonce := sealed[:chacha20poly1305.NonceSizeX]
	ciphertext := sealed[chacha20poly1305.NonceSizeX:]
	plain, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecryptFailed, err)
	}
	return plain, nil
}

func validateScopeSegment(field, val string) error {
	if strings.TrimSpace(val) == "" || strings.ContainsAny(val, "|\x00\r\n") {
		return fmt.Errorf("vault: invalid %s: %w", field, domain.ErrInvalidInput)
	}
	return nil
}

func formatAAD(tenantID, spaceID, keyName string) ([]byte, error) {
	if err := validateScopeSegment("tenant_id", tenantID); err != nil {
		return nil, err
	}
	if err := validateScopeSegment("space_id", spaceID); err != nil {
		return nil, err
	}
	if err := validateScopeSegment("name", keyName); err != nil {
		return nil, err
	}
	return []byte(tenantID + "|" + spaceID + "|" + keyName), nil
}
