// -*- Mode: Go; indent-tabs-mode: t -*-

/*
 * Copyright (C) 2016 Canonical Ltd
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License version 3 as
 * published by the Free Software Foundation.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <http://www.gnu.org/licenses/>.
 *
 */

package client

import (
	"fmt"
	"strings"
)

// Plug represents the potential of a given snap to connect to a slot.
type Plug struct {
	ProjectId   string         `json:"project-id"`
	Workshop    string         `json:"workshop"`
	Capability  string         `json:"capability,omitempty"`
	Sdk         string         `json:"sdk"`
	Name        string         `json:"plug"`
	Interface   string         `json:"interface,omitempty"`
	Attrs       map[string]any `json:"attrs,omitempty"`
	Label       string         `json:"label,omitempty"`
	Bind        *PlugRef       `json:"bind,omitempty"`
	Connections []SlotRef      `json:"connections,omitempty"`
}

func (p *Plug) Ref() PlugRef {
	return PlugRef{ProjectId: p.ProjectId, Workshop: p.Workshop, Capability: p.Capability, Sdk: p.Sdk, Name: p.Name}
}

// PlugRef is a reference to a plug.
type PlugRef struct {
	ProjectId  string `json:"project-id"`
	Workshop   string `json:"workshop"`
	Capability string `json:"capability,omitempty"`
	Sdk        string `json:"sdk"`
	Name       string `json:"plug"`
}

// Slot represents a capacity offered by a snap.
type Slot struct {
	ProjectId   string         `json:"project-id"`
	Workshop    string         `json:"workshop"`
	Capability  string         `json:"capability,omitempty"`
	Sdk         string         `json:"sdk"`
	Name        string         `json:"slot"`
	Interface   string         `json:"interface,omitempty"`
	Attrs       map[string]any `json:"attrs,omitempty"`
	Label       string         `json:"label,omitempty"`
	Connections []PlugRef      `json:"connections,omitempty"`
}

// SlotRef is a reference to a slot.
type SlotRef struct {
	ProjectId  string `json:"project-id"`
	Workshop   string `json:"workshop"`
	Capability string `json:"capability,omitempty"`
	Sdk        string `json:"sdk"`
	Name       string `json:"slot"`
}

// Interface holds information about a given interface and its instances.
type Interface struct {
	Name    string `json:"name,omitempty"`
	Summary string `json:"summary,omitempty"`
	DocURL  string `json:"doc-url,omitempty"`
	Plugs   []Plug `json:"plugs,omitempty"`
	Slots   []Slot `json:"slots,omitempty"`
}

// InterfaceAction represents an action performed on the interface system.
type InterfaceAction struct {
	Action string `json:"action"`
	Forget bool   `json:"forget,omitempty"`
	Plugs  []Plug `json:"plugs,omitempty"`
	Slots  []Slot `json:"slots,omitempty"`
}

// InterfaceOptions represents opt-in elements include in responses.
type InterfaceOptions struct {
	Names     []string
	Doc       bool
	Plugs     bool
	Slots     bool
	Connected bool
}

// DisconnectOptions represents extra options for disconnect op
type DisconnectOptions struct {
	Forget bool
}

// String returns the explicit CLI spelling of a plug reference.
func (p PlugRef) String() string {
	if p.Capability != "" {
		return "capability/" + p.Capability + "/" + p.Sdk + ":" + p.Name
	}
	return p.Workshop + "/" + p.Sdk + ":" + p.Name
}

// Ref returns the identity of a slot.
func (s Slot) Ref() SlotRef {
	return SlotRef{ProjectId: s.ProjectId, Workshop: s.Workshop, Capability: s.Capability, Sdk: s.Sdk, Name: s.Name}
}

// String returns the explicit CLI spelling of a slot reference.
func (s SlotRef) String() string {
	return PlugRef(s).String()
}

// ParseShortPlugRef parses a workshop or explicitly named capability endpoint.
func ParseShortPlugRef(plug string) (*PlugRef, error) {
	owner, name, found := strings.Cut(plug, ":")
	if !found || name == "" || strings.Contains(name, ":") {
		return nil, fmt.Errorf("invalid plug or slot reference %q (expected <WORKSHOP>/<SDK>:<PLUG> or capability/<NAME>/<SDK>:<PLUG>)", plug)
	}
	ref, err := parseEndpointSdkRef(owner)
	if err != nil {
		return nil, err
	}
	ref.Name = name
	return ref, nil
}

// ParseShortSlotRef parses a workshop or explicitly named capability endpoint.
func ParseShortSlotRef(slot string) (*SlotRef, error) {
	ref, err := ParseShortPlugRef(slot)
	if err != nil {
		return nil, err
	}
	return (*SlotRef)(ref), nil
}

// ParseSlotSdkRef parses a workshop or capability SDK without a slot name.
func ParseSlotSdkRef(slot string) (*SlotRef, error) {
	ref, err := parseEndpointSdkRef(slot)
	if err != nil {
		return nil, err
	}
	return (*SlotRef)(ref), nil
}

func parseEndpointSdkRef(value string) (*PlugRef, error) {
	parts := strings.Split(value, "/")
	if len(parts) == 3 && parts[0] == "capability" && parts[1] != "" && parts[2] != "" && !strings.Contains(value, ":") {
		return &PlugRef{Capability: parts[1], Sdk: parts[2]}, nil
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" && !strings.Contains(value, ":") {
		return &PlugRef{Workshop: parts[0], Sdk: parts[1]}, nil
	}
	return nil, fmt.Errorf("invalid SDK reference %q (expected <WORKSHOP>/<SDK> or capability/<NAME>/<SDK>)", value)
}
