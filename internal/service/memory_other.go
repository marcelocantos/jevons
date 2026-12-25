// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package service

import "errors"

func processMemory(int) (uint64, error) { return 0, errors.ErrUnsupported }

func startedPrograms(int) ([]MemoryProgram, error) { return nil, errors.ErrUnsupported }
