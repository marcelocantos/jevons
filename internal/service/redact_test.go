// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"strings"
	"testing"
)

// Mythos, 2026-12-24, B3: every form a place, a number to reach someone on
// or a key is written in. Each is a whole text, and what must not be left of
// it. The places are Sydney's landmarks and the numbers are the ones kept
// for fiction.
func TestRedactHidesEveryForm(t *testing.T) {
	for name, c := range map[string]struct{ text, never, want string }{
		"live location":         {"Here: " + signalRelay + "/s/abc123#key0 now", "abc123 key0 share-relay", "Here: [a live location link] now"},
		"live, no scheme":       {"at share-relay.open-share-host.workers.dev/s/abc123#k", "abc123 share-relay", ""},
		"Google place":          {"See https://www.google.com/maps/place/Sydney+Opera+House/@-33.8567,151.2152,17z ok", "Opera House 33.8 151.2 google", "See [a map link] ok"},
		"Google, apostrophe":    {"https://www.google.com.au/maps/place/Harry's+Cafe+de+Wheels/", "Harry Cafe Wheels", "[a map link]"},
		"Google, no scheme":     {"google.com/maps/search/Bondi+Beach", "Bondi", "[a map link]"},
		"Google maps host":      {"https://maps.google.com/?q=Bondi+Beach", "Bondi", "[a map link]"},
		"Google short":          {"https://maps.app.goo.gl/AbCdEf123 and https://goo.gl/maps/xyz789", "AbCdEf xyz789", "[a map link] and [a map link]"},
		"Google app":            {"comgooglemaps://?q=Bondi+Beach", "Bondi", "[a map link]"},
		"Android navigation":    {"google.navigation:q=Bondi+Beach", "Bondi", "[a map link]"},
		"Apple place":           {"https://maps.apple.com/?q=Taronga+Zoo&ll=-33.843,151.241", "Taronga 33.8", "[a map link]"},
		"Apple place, new":      {"https://maps.apple.com/place?name=O'Connell%20St&address=1", "Connell", "[a map link]"},
		"Apple short":           {"https://maps.apple/p/AbC123", "AbC123", "[a map link]"},
		"Apple app":             {"maps://?q=Taronga", "Taronga", "[a map link]"},
		"OpenStreetMap":         {"https://www.openstreetmap.org/#map=17/-33.85678/151.21520 and https://www.openstreetmap.org/way/12345", "33.8 151.2 12345", "[a map link] and [a map link]"},
		"OpenStreetMap short":   {"https://osm.org/go/uNg0?m=", "uNg0", "[a map link]"},
		"a map in a link":       {"https://example.com/r?u=https%3A%2F%2Fmaps.google.com%2F%3Fq%3DBondi", "Bondi", ""},
		"a labelled map":        {"Meet at [Harry's Cafe](https://maps.apple.com/?q=x) at 5", "Harry", "Meet at [a map link] at 5"},
		"a labelled map, chat":  {"<https://maps.app.goo.gl/abc|Harry's Cafe> at 5", "Harry", "[a map link] at 5"},
		"a labelled map, HTML":  {`<a href="https://maps.app.goo.gl/abc">Harry's Cafe</a> at 5`, "Harry", "[a map link] at 5"},
		"geo":                   {"geo:-33.8567,151.2152?z=17", "33.8 151.2", "[a place]"},
		"what3words":            {"at ///filled.count.soap", "filled", "at [a place]"},
		"a plus code":           {"4RRH46V8+87 Sydney", "4RRH46V8", "[a place] Sydney"},
		"a pair":                {"at -33.86785, 151.20732 please", "33.8 151.2", "at [a place] please"},
		"a pair, no space":      {"(-33.86785,151.20732)", "33.8 151.2", "([a place])"},
		"a pair, by a space":    {"at -33.86785 151.20732 please", "33.8 151.2", "at [a place] please"},
		"a pair, semicolon":     {"-33.86785; 151.20732", "33.8 151.2", "[a place]"},
		"a pair, slash":         {"-33.86785/151.20732", "33.8 151.2", "[a place]"},
		"a pair, encoded":       {"ll=-33.86785%2C151.20732", "33.8 151.2", "ll=[a place]"},
		"a pair, two places":    {"-33.87, 151.21", "33.8 151.2", "[a place]"},
		"a pair, two, a space":  {"-33.87 151.21", "33.8 151.2", "[a place]"},
		"a pair, true minus":    {"−33.8679, 151.2073", "33.8 151.2", "[a place]"},
		"a pair, over lines":    {"[\n  151.20732,\n  -33.86785\n]", "33.8 151.2", "[\n  [a place]\n]"},
		"lat lon":               {"lat -33.87 lon 151.21", "33.8 151.2", "[a place] [a place]"},
		"latitude, longitude":   {"Latitude: -33.8, Longitude: 151.2", "33.8 151.2", "[a place], [a place]"},
		"lat and lon, JSON":     {`{"lat":-33.8,"lng":151.2}`, "33.8 151.2", ""},
		"lat and lon, escaped":  {`{\"lat\":-33.8,\"lng\":\"151.2\"}`, "33.8 151.2", ""},
		"lat in a longer name":  {"homeLat=-33.8 home_lon=151.2", "33.8 151.2", ""},
		"lat=, whole degrees":   {"lat=-33 lon=151", "33 151", "[a place] [a place]"},
		"degrees, minutes":      {`33° 52' 4" S, 151° 12' 26" E`, "33 52 151 26", "[a place], [a place]"},
		"degrees, true marks":   {"33°52′4.1″S 151°12′26.5″E", "33 52 151 26", "[a place] [a place]"},
		"degrees, escaped":      {`33°52'4\"S 151°12'26\"E`, "33 52 151 26", "[a place] [a place]"},
		"degrees, no side":      {`-33° 52' 4", 151° 12' 26"`, "52 26", ""},
		"degrees, spaces":       {"33 52 04 S 151 12 26 E", "52 12", "[a place] [a place]"},
		"degrees, side first":   {`S33° 52' 4" E151° 12' 26"`, "33 52 151 26", "[a place] [a place]"},
		"degrees, in words":     {"33.87 degrees south, 151.21 degrees east", "33.8 151.2", "[a place], [a place]"},
		"decimal, with a side":  {"33.8679 S, 151.2073 E", "33.8 151.2", "[a place], [a place]"},
		"a phone":               {"on +61 491 570 156 now", "491 570", "on [a phone number] now"},
		"a phone, together":     {"+61491570156", "570156", "[a phone number]"},
		"a phone, brackets":     {"+61 (0)2 5550 1234 or +1 (212) 555-0123", "5550 0123", "[a phone number] or [a phone number]"},
		"a phone, dots":         {"+1.212.555.0123", "0123", "[a phone number]"},
		"a mobile":              {"call 0491 570 156.", "0491 156", "call [a phone number]."},
		"a mobile, together":    {"0491570156", "0491", "[a phone number]"},
		"a mobile, dashes":      {"0491-570-156", "0491", "[a phone number]"},
		"a mobile, no plus":     {"61 491 570 156 and 61491570157", "491", "[a phone number] and [a phone number]"},
		"a landline":            {"(02) 5550 1234, 02 5550 1234, 0255501234", "5550", "[a phone number], [a phone number], [a phone number]"},
		"a landline, no area":   {"ring 5550 1234", "5550", "ring [a phone number]"},
		"a free number":         {"1800 975 711", "975", "[a phone number]"},
		"a US phone":            {"(212) 555-0123 or 212-555-0123", "0123", "[a phone number] or [a phone number]"},
		"an email":              {"to imogen.example+x@mail.example.com ok", "imogen", "to [an email address] ok"},
		"an email, encoded":     {"imogen%40example.com", "imogen", "[an email address]"},
		"an email, accents":     {"zoë@exämple.org", "zoë", "[an email address]"},
		"a bearer token":        {"Authorization: Bearer eyJhbGciOi.payload.sig", "eyJ", ""},
		"a labelled secret":     {`token=supersecret "password": "hunter2"`, "supersecret hunter2", ""},
		"a link's query":        {"https://relay.example/s?k=abc#frag", "k=abc frag", "https://relay.example/s?[query]"},
		"a link's sign-in":      {"https://imogen:hunter2@example.com/x", "imogen hunter2", ""},
		"a tailnet name":        {"mac.example.ts.net:18750", "colossus", "[a tailnet name]:18750"},
		"a key":                 {"0123456789abcdef0123456789abcdef", "0123", "[a key]"},
		"a token":               {strings.Repeat("aB3_", 11), "aB3_", "[a token]"},
		"an approval, old logs": {"step-up ABCDEFGHIJKLMNOPQRSTUVWX23 (publish): asked", "ABCDEF", "step-up [a key] (publish): asked"},
	} {
		got := Redact(c.text)
		for _, never := range strings.Fields(c.never) {
			if strings.Contains(got, never) {
				t.Errorf("%s: %q is left of %q: %q", name, never, c.text, got)
			}
		}
		if c.want != "" && got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if again := Redact(got); again != got {
			t.Errorf("%s: redacted twice, %q becomes %q", name, got, again)
		}
	}
}

// What an agent needs to read stays as it was.
func TestRedactLeavesOrdinaryWords(t *testing.T) {
	for _, text := range []string{
		"2026/12/24 23:28:05 device 3w64ulqnlzxa bundle d4e9ee37 took 1ms",
		"2026-12-24T23:28:05.123456+11:00",
		"It is 25°C, up from 21.5 °C, and 60% humid.",
		"took 12.34 ms, 56.78 ms",
		"memory 12.34 56.78 MB",
		"v0.106.0 and 1.25.33, 2.50.11",
		"$12.50, $13.20",
		"12-24 23:28:05.123 E Tag: failed",
		"the plan is flat: 3 layers",
		"thread 0b51c1f7-1234-4abc-9876-54b2b45a1f00 of 1766578085123",
		"/Volumes/Storage/worktrees/jevons-live/internal/service/redact.go:42",
		"https://github.com/marcelocantos/jevons/pull/12",
		"between 2024-2025 and 2026 1224",
		"file:///a.b.c.txt",
		"How long 2.5 hours is, latest 3 of 4",
		"commit c674bccb6 on jevons/live",
	} {
		if got := Redact(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}

func TestRedactJSONKeepsNamesAndLayout(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	raw, _ := json.MarshalIndent(map[string]any{
		"revision": hash, "request_id": strings.Repeat("AB", 13), "text": hash + " <b>", "source": "local home = '-33.86785, 151.20732'", "id": "call +61 491 570 156",
		"state":   map[string]any{"lat": -33.86785, "homeLng": 151.20732, "pin": []any{-33.86785, 151.20732}, "n": 3, "bars": []any{1.5, 2.25}, "+61491570156": "x"},
		"quoted":  "say \"hi\" at -33.86785, 151.20732\nthen \\ go",
		"nothing": nil, "yes": true,
	}, "", "  ")
	got := string(RedactJSON(raw, "source"))
	var back map[string]any
	if err := json.Unmarshal([]byte(got), &back); err != nil {
		t.Fatalf("%v:\n%s", err, got)
	}
	state := back["state"].(map[string]any)
	if back["revision"] != hash || back["request_id"] != strings.Repeat("AB", 13) || back["text"] != "[a key] <b>" || back["source"] != "local home = '-33.86785, 151.20732'" || back["id"] != "call [a phone number]" ||
		back["quoted"] != "say \"hi\" at [a place]\nthen \\ go" || back["nothing"] != nil || back["yes"] != true ||
		state["lat"] != "[a place]" || state["homeLng"] != "[a place]" || len(state["pin"].([]any)) != 1 || state["n"] != 3.0 || len(state["bars"].([]any)) != 2 {
		t.Fatalf("%s", got)
	}
	if strings.Contains(got, "570") || strings.Contains(got, "151.2") && strings.Count(got, "151.2") != 1 {
		t.Fatalf("%s", got)
	}
	if plain := []byte(`{"a": [1, -2.5e3, "x"], "b": {}}`); string(RedactJSON(plain)) != string(plain) {
		t.Fatalf("%s", RedactJSON(plain))
	}
}
