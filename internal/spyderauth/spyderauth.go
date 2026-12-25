// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package spyderauth reads the credential that proves to spyder's daemon
// that a caller is this Mac's owner. Every spyder verb but the dashboard's
// reads asks for it.
package spyderauth

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Header carries the credential.
const Header = "X-Spyder-Local-Auth"

// Credential is the standard daemon's local credential.
func Credential() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return CredentialAt(filepath.Join(home, ".spyder", "local-auth"))
}

// CredentialAt reads the credential as spyder itself does
// (internal/localauth): a regular file, never a link, with mode 0600 exactly,
// holding 32 bytes as hex. Anything else is not sent anywhere.
func CredentialAt(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("spyder's local credential cannot be read: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return "", fmt.Errorf("spyder's local credential is not a regular file with mode 0600 (found %v)", info.Mode())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("spyder's local credential cannot be read: %w", err)
	}
	cred := strings.TrimSpace(string(b))
	if raw, err := hex.DecodeString(cred); err != nil || len(raw) != 32 {
		return "", errors.New("spyder's local credential file does not hold a credential")
	}
	return cred, nil
}
