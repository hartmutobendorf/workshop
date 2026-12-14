// -*- Mode: Go; indent-tabs-mode: t -*-

/*
 * Copyright (C) 2016-2018 Canonical Ltd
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

package daemon

import (
	"github.com/canonical/workshop/internal/sdk"
)

// plugJSON aids in marshaling snap.PlugInfo into JSON.
type plugJSON struct {
	ProjectId  string         `json:"project-id"`
	Workshop   string         `json:"workshop"`
	Capability string         `json:"capability,omitempty"`
	Sdk        string         `json:"sdk"`
	Name       string         `json:"plug"`
	Interface  string         `json:"interface,omitempty"`
	Attrs      map[string]any `json:"attrs,omitempty"`
	Label      string         `json:"label,omitempty"`
	Bind       *sdk.PlugRef   `json:"bind,omitempty"`
	// Connections are synthesized, they are not on the original type.
	Connections []sdk.SlotRef `json:"connections,omitempty"`
}

// slotJSON aids in marshaling snap.SlotInfo into JSON.
type slotJSON struct {
	ProjectId  string         `json:"project-id"`
	Workshop   string         `json:"workshop"`
	Capability string         `json:"capability,omitempty"`
	Sdk        string         `json:"sdk"`
	Name       string         `json:"slot"`
	Interface  string         `json:"interface,omitempty"`
	Attrs      map[string]any `json:"attrs,omitempty"`
	Label      string         `json:"label,omitempty"`
	// Connections are synthesized, they are not on the original type.
	Connections []sdk.PlugRef `json:"connections,omitempty"`
}

// interfaceAction is an action performed on the interface system.
type interfaceAction struct {
	Action string     `json:"action"`
	Forget bool       `json:"forget,omitempty"`
	Plugs  []plugJSON `json:"plugs,omitempty"`
	Slots  []slotJSON `json:"slots,omitempty"`
}

// connectionsJSON aids in marshalling information about a single connection
// into JSON
type connectionJSON struct {
	Slot      sdk.SlotRef    `json:"slot"`
	Plug      sdk.PlugRef    `json:"plug"`
	Interface string         `json:"interface"`
	Manual    bool           `json:"manual,omitempty"`
	SlotAttrs map[string]any `json:"slot-attrs,omitempty"`
	PlugAttrs map[string]any `json:"plug-attrs,omitempty"`
}

// connectionsJSON aids in marshaling connections into JSON.
type connectionsJSON struct {
	Established []connectionJSON `json:"established"`
	Undesired   []connectionJSON `json:"undesired,omitempty"`
	Plugs       []*plugJSON      `json:"plugs"`
	Slots       []*slotJSON      `json:"slots"`
}
