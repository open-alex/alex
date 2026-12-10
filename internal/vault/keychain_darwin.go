//go:build darwin

package vault

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type darwinKeychain struct{}

// DefaultKeychain returns the macOS native Keychain backend backed by `/usr/bin/security`.
func DefaultKeychain() KeychainBackend {
	return darwinKeychain{}
}

func (darwinKeychain) Get(service, account string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-a", account, "-w").Output()
	if err != nil {
		return "", fmt.Errorf("keychain.darwin.get: %w", errors.Join(ErrKeychainUnavailable, err))
	}
	val := strings.TrimSpace(string(out))
	if val == "" {
		return "", ErrKeychainUnavailable
	}
	return val, nil
}

func (darwinKeychain) Set(service, account, value string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "/usr/bin/security", "add-generic-password", "-U", "-s", service, "-a", account, "-w", value).Run(); err != nil {
		return fmt.Errorf("keychain.darwin.set: %w", errors.Join(ErrKeychainUnavailable, err))
	}
	return nil
}
