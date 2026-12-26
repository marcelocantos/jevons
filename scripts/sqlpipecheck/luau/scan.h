// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

#pragma once

#include <stddef.h>

#ifdef __cplusplus
extern "C"
#endif
// Returns *size bytes for the caller to free. Each record is a tag (t token,
// s string token, m module state, n named string, e parse error), a 32-bit line, a 32-bit
// length and the text.
char* sqlpipecheck_scan(const char* text, size_t length, size_t* size);
