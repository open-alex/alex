//go:build !darwin && !linux

package vault

type noopKeychain struct{}

// DefaultKeychain returns a stub backend on platforms without native keychain CLI support.
func DefaultKeychain() KeychainBackend {
	return noopKeychain{}
}

func (noopKeychain) Get(_, _ string) (string, error) { return "", ErrKeychainUnavailable }
func (noopKeychain) Set(_, _, _ string) error        { return ErrKeychainUnavailable }
