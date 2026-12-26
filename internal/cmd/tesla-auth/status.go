// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"io"
)

// status writes what Tesla says of each car, using only reads: whether it is
// online, what firmware it runs, whether it paired the key, which telemetry
// config Tesla holds for it and any errors the car reported. Nothing is sent
// to a car and no car is woken. A car is named by the first four characters
// of its VIN (its model), never more.
func (h *helper) status(w io.Writer) error {
	var fs struct {
		Response struct {
			Paired []string                  `json:"key_paired_vins"`
			Info   map[string]map[string]any `json:"vehicle_info"`
		} `json:"response"`
	}
	if _, err := h.api(nil, h.audience, "POST", "/api/1/vehicles/fleet_status", map[string]any{"vins": h.vins}, &fs); err != nil {
		return err
	}
	var list struct {
		Response []struct {
			VIN   string `json:"vin"`
			State string `json:"state"`
		} `json:"response"`
	}
	if _, err := h.api(nil, h.audience, "GET", "/api/1/vehicles", nil, &list); err != nil {
		return err
	}
	for _, vin := range h.vins {
		name := vin[:4]
		state := "unknown"
		for _, v := range list.Response {
			if v.VIN == vin {
				state = v.State
			}
		}
		paired := false
		for _, v := range fs.Response.Paired {
			paired = paired || v == vin
		}
		info, _ := json.Marshal(fs.Response.Info[vin])
		fmt.Fprintf(w, "%s: state=%s paired=%t info=%s\n", name, state, paired, redact(string(info)))
		var cfg struct {
			Response map[string]any `json:"response"`
		}
		if _, err := h.api(nil, h.audience, "GET", "/api/1/vehicles/"+vin+"/fleet_telemetry_config", nil, &cfg); err != nil {
			fmt.Fprintf(w, "%s: config: %s\n", name, scrub(err.Error()))
		} else {
			fields := 0
			if c, ok := cfg.Response["config"].(map[string]any); ok {
				f, _ := c["fields"].(map[string]any)
				fields = len(f)
				delete(c, "fields")
				delete(c, "ca")
			}
			rest, _ := json.Marshal(cfg.Response)
			fmt.Fprintf(w, "%s: config: fields=%d %s\n", name, fields, redact(string(rest)))
		}
		var errs struct {
			Response map[string]any `json:"response"`
		}
		if _, err := h.api(nil, h.audience, "GET", "/api/1/vehicles/"+vin+"/fleet_telemetry_errors", nil, &errs); err != nil {
			fmt.Fprintf(w, "%s: errors: %s\n", name, scrub(err.Error()))
		} else {
			e, _ := json.Marshal(errs.Response)
			fmt.Fprintf(w, "%s: errors: %s\n", name, scrub(string(e)))
		}
	}
	return nil
}
