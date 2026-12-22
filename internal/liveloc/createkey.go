// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package liveloc

import (
	"errors"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

// CreateKeyService is the login-keychain item that holds the production
// create key for the public host. The Mac service and `jevons location`
// read it from here. The key is never printed.
const CreateKeyService = "jevons-live-location-create-key"

const createKeyAccount = "create-key"

var createKeyHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CreateKey reads the production create key from the login keychain.
func CreateKey() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("the create key is kept in the Mac login keychain")
	}
	out, err := exec.Command("/usr/bin/security", "find-generic-password",
		"-s", CreateKeyService, "-a", createKeyAccount, "-w").Output()
	if err != nil {
		return "", errors.New("nothing in the login keychain for the live location create key")
	}
	key := strings.TrimSpace(string(out))
	if !createKeyHex.MatchString(key) {
		return "", errors.New("the live location create key in the login keychain is not 64 lowercase hex digits")
	}
	return key, nil
}
