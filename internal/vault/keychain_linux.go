//go:build linux

package vault

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type linuxKeychain struct{}

// DefaultKeychain returns the Linux Secret Service backend backed by `secret-tool`.
func DefaultKeychain() KeychainBackend {
	return linuxKeychain{}
}

func (linuxKeychain) Get(service, account string) (string, error) {
	if _, err := exec.LookPath("secret-tool"); err != nil {
		return "", ErrKeychainUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "secret-tool", "lookup", "service", service, "account", account).Output()
	if err != nil {
		return "", fmt.Errorf("keychain.linux.get: %w", errors.Join(ErrKeychainUnavailable, err))
	}
	val := strings.TrimSpace(string(out))
	if val == "" {
		return "", ErrKeychainUnavailable
	}
	return val, nil
}

func (linuxKeychain) Set(service, account, value string) error {
	if _, err := exec.LookPath("secret-tool"); err != nil {
		return ErrKeychainUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "secret-tool", "store", "--label=Alex Vault Master Key", "service", service, "account", account)
	cmd.Stdin = strings.NewReader(value)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("keychain.linux.set: %w", errors.Join(ErrKeychainUnavailable, err))
	}
	return nil
}
