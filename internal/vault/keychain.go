package vault

import (
	"errors"
	"strings"
)

const keychainServiceName = "alex-vault-master-key"

// ErrKeychainUnavailable indicates the host platform or current session has no accessible OS keychain.
var ErrKeychainUnavailable = errors.New("os keychain unavailable")

// KeychainBackend abstracts native OS secret storage (macOS Keychain, Linux Secret Service).
type KeychainBackend interface {
	Get(service, account string) (string, error)
	Set(service, account, value string) error
}

func keychainAccount(hubID string) string {
	hubID = strings.TrimSpace(hubID)
	if hubID == "" {
		hubID = "default"
	}
	return "hub:" + hubID
}
