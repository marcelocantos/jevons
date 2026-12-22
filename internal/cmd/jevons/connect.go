// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/service"
)

// connectInBrowser signs the service in through the owner's browser and says
// whether T3 let it answer agents' secret prompts. The page asks the owner
// to choose the access level, to tick "Also let it answer secret prompts"
// and to approve; this waits up to ten minutes for that.
func connectInBrowser(root, url, access, name, thread, topics string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cred, err := service.ConnectInBrowser(ctx, root, &conversation.BrowserArgs{
		URL: url, Access: access, ClientName: name,
		Show: func(address string) error {
			fmt.Printf("Approve Jevons in the browser. Choose %s, tick \"Also let it answer secret prompts\" and approve.\nIf no browser opened, open this address on this Mac:\n%s\n", access, address)
			_ = exec.Command("/usr/bin/open", address).Run()
			return nil
		},
	}, thread, topics)
	if err != nil {
		return err
	}
	fmt.Printf("Connected to %s until %s.\n", cred.Label, cred.ExpiresAt.Local().Format(time.DateTime))
	if cred.AnswersSecrets() {
		fmt.Println("Jevons may answer agents' secret prompts. Restart the service for the pad to show them.")
	} else {
		fmt.Fprintln(os.Stderr, "T3 did not let Jevons answer secret prompts (the box was not ticked, or this T3 does not offer it). Everything else works; run this again to change it.")
	}
	return nil
}
