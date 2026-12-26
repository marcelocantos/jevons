// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import "github.com/marcelocantos/jevons/internal/service"

// padDevice is one pairing as `jevons pad list --json` and the devices tool
// say it.
type padDevice struct {
	ID, Name, Node string
	Chat           bool
	// ChatApproval is how the pairing's chat stands where a fingerprint must
	// approve it, and ChatWaits that it has none yet: Chat is then only
	// asked for.
	ChatApproval string `json:",omitempty"`
	ChatWaits    bool   `json:",omitempty"`
	Received     int
	Synced       int64
	Running      service.RunningBundle `json:",omitzero"`
}

type padDeviceList struct {
	Devices []padDevice
	Windows []service.Window
	Code    service.Code
}

// padDevices is the paired devices as the registry, each device's last sync
// and the service's step-up pairings say: what `jevons pad list --json`
// prints.
func padDevices(root string, list []service.Device, seen map[string]service.Seen, windows []service.Window, approval map[string]service.StepUpPairingInfo) (padDeviceList, error) {
	code, err := service.CodeState(root)
	if err != nil {
		return padDeviceList{}, err
	}
	out := padDeviceList{Devices: []padDevice{}, Windows: windows, Code: code}
	for _, d := range list {
		x := padDevice{ID: d.ID, Name: d.Name, Node: d.Node, Chat: d.Chat, Received: -1}
		if p, ok := approval[d.ID]; ok && d.Chat {
			x.ChatApproval, x.ChatWaits = p.Words, !p.Chat
		}
		if s, ok := seen[d.ID]; ok {
			x.Received = s.Position
			x.Running = s.Running
			if !s.Synced.IsZero() {
				x.Synced = s.Synced.Unix()
			}
		}
		out.Devices = append(out.Devices, x)
	}
	return out, nil
}

// padDevicesNow reads all of it for root: the registry, the sync files, the
// pairing windows and, when the service runs, its pairings' chat approval.
func padDevicesNow(root string, stepUp func(string, service.StepUpCommand) (service.StepUpReply, error)) (padDeviceList, error) {
	list, err := (service.Registry{Root: root}).Devices()
	if err != nil {
		return padDeviceList{}, err
	}
	ids := make([]string, len(list))
	for i, d := range list {
		ids[i] = d.ID
	}
	windows, err := service.Windows(root)
	if err != nil {
		return padDeviceList{}, err
	}
	return padDevices(root, list, service.Received(root, ids), windows, chatApprovals(root, list, stepUp))
}

// chatApprovals is how the chat of each pairing stands, by its device. Chat in
// the registry is chat asked for. Whether the pairing has it is the running
// service's to say (a fingerprint's approval, docs/design/step-up.md): one
// that is not running, or needs none, says nothing here, and one that cannot
// read its own record says so of every device.
func chatApprovals(root string, list []service.Device, stepUp func(string, service.StepUpCommand) (service.StepUpReply, error)) map[string]service.StepUpPairingInfo {
	approval := map[string]service.StepUpPairingInfo{}
	reply, err := stepUp(root, service.StepUpCommand{Op: "pairings"})
	switch {
	case err != nil && reply.StepUp:
		for _, d := range list {
			approval[d.ID] = service.StepUpPairingInfo{Device: d.ID, Name: d.Name, Words: "not known whether it is approved: " + err.Error()}
		}
	case err == nil && reply.Gated:
		for _, p := range reply.Pairings {
			approval[p.Device] = p
		}
	}
	return approval
}
