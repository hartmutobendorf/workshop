// Copyright (c) 2026 Canonical Ltd
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License version 3 as
// published by the Free Software Foundation.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program.  If not, see <http://www.gnu.org/licenses/>.

package daemon

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/overlord/workshopstate"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

// connectionRuntime authorizes the canonical identity obtained after public
// selector validation. A reserved project ID is an address, never authority.
// The caller holds the state lock.
func connectionRuntime(ctx context.Context, st *state.State, manager *workshopstate.WorkshopManager, projectID, name string) (*workshop.Workshop, error) {
	user, _ := ctx.Value(workshop.ContextUser).(string)
	if user == "" {
		return nil, fmt.Errorf("no authenticated host user")
	}
	if sdk.IsCapabilityProjectID(projectID) {
		if projectID != sdk.CapabilityProjectID(user) {
			return nil, fmt.Errorf("capability not found")
		}
		records, err := workshop.CapabilityStates(st)
		if err != nil {
			return nil, err
		}
		record, exists := records[workshop.CapabilityKey(user, name)]
		if !exists || record.User != user || record.Name != name {
			return nil, fmt.Errorf("capability not found")
		}
	} else if _, err := manager.Project(ctx, projectID); err != nil {
		return nil, err
	}
	runtime, err := manager.Workshop(ctx, name, projectID)
	if err != nil {
		return nil, err
	}
	if runtime.User != user || runtime.Project.ProjectId != projectID || runtime.Name != name {
		return nil, fmt.Errorf("runtime not found")
	}
	return runtime, nil
}

// normalizeInterfaceSelector maps only an explicit capability selector into the
// authenticated owner's internal namespace. It rejects raw reserved IDs even
// when a caller guessed their own namespace correctly.
func normalizeInterfaceSelector(capability string, projectID, name *string, user string) error {
	if capability != "" {
		if *projectID != "" || *name != "" {
			return fmt.Errorf("capability cannot be combined with project-id or workshop")
		}
		*projectID, *name = sdk.CapabilityProjectID(user), capability
		return nil
	}
	if sdk.IsCapabilityProjectID(*projectID) {
		return fmt.Errorf("capability endpoints require an explicit capability selector")
	}
	return nil
}

type publicPlugReference struct {
	ProjectID  string `json:"project-id"`
	Workshop   string `json:"workshop"`
	Capability string `json:"capability,omitempty"`
	Sdk        string `json:"sdk"`
	Name       string `json:"plug"`
}

type publicSlotReference struct {
	ProjectID  string `json:"project-id"`
	Workshop   string `json:"workshop"`
	Capability string `json:"capability,omitempty"`
	Sdk        string `json:"sdk"`
	Name       string `json:"slot"`
}

func publicPlug(ref sdk.PlugRef) publicPlugReference {
	result := publicPlugReference{ProjectID: ref.ProjectId, Workshop: ref.Workshop, Sdk: ref.Sdk, Name: ref.Name}
	if sdk.IsCapabilityProjectID(ref.ProjectId) {
		result.ProjectID, result.Workshop, result.Capability = "", "", ref.Workshop
	}
	return result
}

func publicSlot(ref sdk.SlotRef) publicSlotReference {
	result := publicSlotReference{ProjectID: ref.ProjectId, Workshop: ref.Workshop, Sdk: ref.Sdk, Name: ref.Name}
	if sdk.IsCapabilityProjectID(ref.ProjectId) {
		result.ProjectID, result.Workshop, result.Capability = "", "", ref.Workshop
	}
	return result
}

// MarshalJSON retains canonical references internally for sorting and state,
// while keeping capability identities explicit throughout the public response.
func (plug plugJSON) MarshalJSON() ([]byte, error) {
	type fields plugJSON
	ref := publicPlug(sdk.PlugRef{ProjectId: plug.ProjectId, Workshop: plug.Workshop, Sdk: plug.Sdk, Name: plug.Name})
	if plug.Capability != "" {
		ref.Capability = plug.Capability
	}
	var bind *publicPlugReference
	if plug.Bind != nil {
		converted := publicPlug(*plug.Bind)
		bind = &converted
	}
	var connections []publicSlotReference
	if len(plug.Connections) > 0 {
		connections = make([]publicSlotReference, len(plug.Connections))
		for i, conn := range plug.Connections {
			connections[i] = publicSlot(conn)
		}
	}
	return json.Marshal(struct {
		fields
		ProjectID   string                `json:"project-id"`
		Workshop    string                `json:"workshop"`
		Capability  string                `json:"capability,omitempty"`
		Bind        *publicPlugReference  `json:"bind,omitempty"`
		Connections []publicSlotReference `json:"connections,omitempty"`
	}{fields: fields(plug), ProjectID: ref.ProjectID, Workshop: ref.Workshop, Capability: ref.Capability, Bind: bind, Connections: connections})
}

func (slot slotJSON) MarshalJSON() ([]byte, error) {
	type fields slotJSON
	ref := publicSlot(sdk.SlotRef{ProjectId: slot.ProjectId, Workshop: slot.Workshop, Sdk: slot.Sdk, Name: slot.Name})
	if slot.Capability != "" {
		ref.Capability = slot.Capability
	}
	var connections []publicPlugReference
	if len(slot.Connections) > 0 {
		connections = make([]publicPlugReference, len(slot.Connections))
		for i, conn := range slot.Connections {
			connections[i] = publicPlug(conn)
		}
	}
	return json.Marshal(struct {
		fields
		ProjectID   string                `json:"project-id"`
		Workshop    string                `json:"workshop"`
		Capability  string                `json:"capability,omitempty"`
		Connections []publicPlugReference `json:"connections,omitempty"`
	}{fields: fields(slot), ProjectID: ref.ProjectID, Workshop: ref.Workshop, Capability: ref.Capability, Connections: connections})
}

func (conn connectionJSON) MarshalJSON() ([]byte, error) {
	type fields connectionJSON
	return json.Marshal(struct {
		fields
		Plug publicPlugReference `json:"plug"`
		Slot publicSlotReference `json:"slot"`
	}{fields: fields(conn), Plug: publicPlug(conn.Plug), Slot: publicSlot(conn.Slot)})
}
