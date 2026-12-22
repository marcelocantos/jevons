// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// Connect signs this service in to a T3 environment with a one-time pairing
// code and records the connection in jevons.json. The token goes to the
// login keychain; the returned credential carries none. Other settings in
// jevons.json are kept. Thread and topics replace their settings only when
// given.
func Connect(ctx context.Context, root string, pair *conversation.PairArgs, thread, topics string) (conversation.Credential, error) {
	return connect(ctx, root, func(ctx context.Context) (*conversation.Credential, error) { return conversation.Pair(ctx, pair) }, thread, topics)
}

// ConnectInBrowser is Connect through the owner's browser
// (conversation.PairInBrowser), asking T3 for secrets:answer as well.
func ConnectInBrowser(ctx context.Context, root string, args *conversation.BrowserArgs, thread, topics string) (conversation.Credential, error) {
	return connect(ctx, root, func(ctx context.Context) (*conversation.Credential, error) {
		return conversation.PairInBrowser(ctx, args)
	}, thread, topics)
}

func connect(ctx context.Context, root string, signIn func(context.Context) (*conversation.Credential, error), thread, topics string) (conversation.Credential, error) {
	if err := privateRoot(root); err != nil {
		return conversation.Credential{}, err
	}
	if topics != "" && !filepath.IsAbs(topics) {
		return conversation.Credential{}, errors.New("topics must be an absolute path")
	}
	path := filepath.Join(root, "jevons.json")
	read := func() (map[string]json.RawMessage, error) {
		cfg := map[string]json.RawMessage{}
		if err := readPrivate(path, &cfg); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if thread != "" {
			cfg["thread"], _ = json.Marshal(thread)
		}
		if topics != "" {
			cfg["topics"], _ = json.Marshal(topics)
		}
		var current string
		_ = json.Unmarshal(cfg["thread"], &current)
		if current == "" {
			return nil, errors.New("name the conversation with --thread")
		}
		return cfg, nil
	}
	if _, err := read(); err != nil {
		return conversation.Credential{}, err
	}
	cred, err := signIn(ctx)
	if err != nil {
		return conversation.Credential{}, err
	}
	if err := storeSecret(keychainService, cred.ClientID, cred.AccessToken); err != nil {
		return conversation.Credential{}, err
	}
	cred.AccessToken = ""
	// Re-read and write under the registry lock, after the slow sign-in, so a
	// revoke meanwhile is not undone by writing back an older allow-list.
	err = Registry{Root: root}.access(true, func(*devices) error {
		cfg, err := read()
		if err != nil {
			return err
		}
		cfg["connection"], _ = json.Marshal(cred)
		return save(path, cfg)
	})
	return *cred, err
}
