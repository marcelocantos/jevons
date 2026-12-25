// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package service

import (
	"context"
	"os/exec"
)

// browseOnMac opens a web address in the Mac's default browser. The address
// is one argument of open, never part of a shell line; browseProblem has
// checked it begins http(s)://, so it can't read as an option, and -u opens it
// as a web address even if a file has that path.
func browseOnMac(ctx context.Context, url string) error {
	return exec.CommandContext(ctx, "/usr/bin/open", "-u", url).Run()
}
