// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package trend

import "strings"

// API list prices in US dollars per million tokens, fixed: the same table
// prices the whole year, so the trend moves only when the work does. Taken
// from LiteLLM's rate card as mnemo fetched it on 2026-12-14. A model not
// listed takes its family's row.
type price struct{ in, out, read, write float64 }

var claudePrices = []struct {
	prefix string
	p      price
}{
	{"claude-opus-5-5", price{4, 20, 0.2, 5}},
	{"claude-opus-4-1", price{15, 75, 1.5, 18.75}},
	{"claude-opus-4-0", price{15, 75, 1.5, 18.75}},
	{"claude-opus-4-2025", price{15, 75, 1.5, 18.75}},
	{"claude-opus", price{5, 25, 0.5, 6.25}},
	{"claude-sonnet-5-5", price{2, 10, 0.1, 2.5}},
	{"claude-sonnet-5", price{2, 10, 0.2, 2.5}},
	{"claude-sonnet", price{3, 15, 0.3, 3.75}},
	{"claude-haiku-5-5", price{0.1, 0.5, 0.01, 0.125}},
	{"claude-haiku", price{1, 5, 0.1, 1.25}},
	{"claude-fable-5-2", price{8, 40, 0.2, 10}},
	{"claude-fable", price{10, 50, 1, 12.5}},
	{"claude-mythos", price{8, 40, 0.2, 10}},
}

// Claude's own default when a model is unnamed: Opus.
var claudeDefault = price{5, 25, 0.5, 6.25}

// Codex records input tokens with the cached part included and no model,
// so one blended rate prices them all: gpt-5.3-codex ($1.75 in, $0.175
// cached, $14 out) with nine input tokens in ten taken from the cache, as
// a long agent turn typically has.
var codexPrice = price{in: 0.1*1.75 + 0.9*0.175, out: 14}

func priceOf(provider, model string) price {
	if provider == Codex {
		return codexPrice
	}
	m := strings.ReplaceAll(strings.TrimPrefix(strings.ToLower(model), "anthropic/"), ".", "-")
	for _, row := range claudePrices {
		if strings.HasPrefix(m, row.prefix) {
			return row.p
		}
	}
	return claudeDefault
}
