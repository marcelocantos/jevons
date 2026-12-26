// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
)

// carReport is what -reconcile says of one car. Jevons matches Car against the
// same digest of the VINs it holds; no VIN is written.
type carReport struct {
	// Car is the SHA-256 of the VIN, in hex.
	Car    string `json:"car"`
	Online bool   `json:"online"`
	Paired bool   `json:"paired"`
	// Current: the car has taken the config this Mac holds.
	Current bool `json:"current"`
	// Sent: the config was sent to the car in this run.
	Sent bool `json:"sent"`
	// Why says what stands in the way when Current is false.
	Why string `json:"why,omitempty"`
}

// reconcileTo writes reconcile's reports as JSON.
func (h *helper) reconcileTo(w io.Writer) error {
	reports, err := h.reconcile(h.configure)
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(reports)
}

// reconcile compares what each car has taken with the config on this Mac, and
// sends it again (send) to each car that lacks it and can receive it now: one
// that is online and has paired the key. It never wakes a car: for a sleeping
// one Tesla holds the config until the car next connects.
func (h *helper) reconcile(send func([]string) error) ([]carReport, error) {
	want, err := h.wantedFields()
	if err != nil {
		return nil, err
	}
	paired, err := h.pairedVINs()
	if err != nil {
		return nil, err
	}
	var list struct {
		Response []struct {
			VIN   string `json:"vin"`
			State string `json:"state"`
		} `json:"response"`
	}
	if _, err := h.api(nil, h.audience, "GET", "/api/1/vehicles", nil, &list); err != nil {
		return nil, err
	}
	reports := make([]carReport, len(h.vins))
	var due []string
	var dueAt []int
	for i, vin := range h.vins {
		sum := sha256.Sum256([]byte(vin))
		r := &reports[i]
		r.Car = hex.EncodeToString(sum[:])
		for _, v := range list.Response {
			if v.VIN == vin {
				r.Online = v.State == "online"
			}
		}
		for _, v := range paired {
			r.Paired = r.Paired || v == vin
		}
		var st struct {
			Response struct {
				Synced bool `json:"synced"`
				Limit  bool `json:"limit_reached"`
				Config *struct {
					Hostname string         `json:"hostname"`
					Fields   map[string]any `json:"fields"`
				} `json:"config"`
			} `json:"response"`
		}
		if _, err := h.api(nil, h.audience, "GET", "/api/1/vehicles/"+vin+"/fleet_telemetry_config", nil, &st); err != nil {
			r.Why = "Tesla did not say what config it holds: " + scrub(err.Error())
			continue
		}
		c := st.Response.Config
		held := c != nil && c.Hostname == h.domain && reflect.DeepEqual(c.Fields, want)
		r.Current = held && st.Response.Synced
		switch {
		case r.Current:
		case !r.Paired:
			r.Why = "the app's key is not paired in this car: open https://tesla.com/_ak/" + h.domain + " in the Tesla app"
		case st.Response.Limit && c == nil:
			r.Why = "the car already streams to as many apps as it allows"
		case !r.Online:
			r.Why = "the car is asleep; it takes the config when it next connects"
		default:
			due, dueAt = append(due, vin), append(dueAt, i)
		}
	}
	if len(due) > 0 {
		err := send(due)
		for _, i := range dueAt {
			if err != nil {
				reports[i].Why = "sending the config failed: " + scrub(err.Error())
				continue
			}
			reports[i].Sent = true
			reports[i].Why = "the config was sent; the car has not confirmed it yet"
		}
	}
	return reports, nil
}

// wantedFields is the field list of the config file, as JSON decodes it.
func (h *helper) wantedFields() (map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(h.issuepipe, "deploy/fleet-telemetry-config.json"))
	if err != nil {
		return nil, err
	}
	var body struct {
		Config struct {
			Fields map[string]any `json:"fields"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	if len(body.Config.Fields) == 0 {
		return nil, fmt.Errorf("fleet-telemetry-config.json names no fields")
	}
	return body.Config.Fields, nil
}
