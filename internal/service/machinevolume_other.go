// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package service

// No cached macOS mount table on other hosts.
func volumeFree(string) (float64, bool) { return 0, false }
