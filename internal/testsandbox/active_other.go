// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package testsandbox

// Active is false: the test sandbox is macOS's.
func Active() bool { return false }
