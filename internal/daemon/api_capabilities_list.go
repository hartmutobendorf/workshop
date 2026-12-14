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
	"net/http"

	"github.com/canonical/workshop/internal/interfaces"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

type capabilityJSON struct {
	Name        string           `json:"name"`
	Connections []connectionJSON `json:"connections"`
}

func v1GetCapabilities(c *Command, r *http.Request, _ *userState) Response {
	user, _ := r.Context().Value(workshop.ContextUser).(string)
	if user == "" {
		return statusForbidden("no authenticated host user")
	}
	projectID := r.URL.Query().Get("project-id")
	if sdk.IsCapabilityProjectID(projectID) {
		return statusBadRequest(`"project-id" must identify a software project, not a capability namespace`)
	}

	st := c.d.overlord.State()
	st.Lock()
	if projectID != "" {
		if _, err := c.d.overlord.WorkshopManager().Project(r.Context(), projectID); err != nil {
			st.Unlock()
			return statusNotFound("cannot access project: %w", err)
		}
	}
	records, err := workshop.CapabilityStates(st)
	st.Unlock()
	if err != nil {
		return statusInternalError("cannot load capability declarations: %w", err)
	}

	capabilities := []capabilityJSON{}
	indices := make(map[string]int)
	for key, record := range records {
		if record.User != user || record.Name == "" || key != workshop.CapabilityKey(user, record.Name) {
			continue
		}
		for consumerKey, consumer := range record.Declared {
			if consumerKey != consumer.Key() || consumer.ProjectID == "" || consumer.Workshop == "" || sdk.IsCapabilityProjectID(consumer.ProjectID) {
				continue
			}
			if projectID != "" && consumer.ProjectID != projectID {
				continue
			}
			indices[key] = len(capabilities)
			capabilities = append(capabilities, capabilityJSON{Name: record.Name, Connections: []connectionJSON{}})
			break
		}
	}

	ifaceMgr := c.d.overlord.InterfaceManager()
	connStates, err := ifaceMgr.ConnectionStates()
	if err != nil {
		return statusInternalError("collecting connection information failed: %w", err)
	}
	repo := ifaceMgr.Repository()
	for id, connState := range connStates {
		if connState.Undesired {
			continue
		}
		ref, err := interfaces.ParseConnRef(id)
		if err != nil {
			return statusInternalError("collecting connection information failed: %w", err)
		}
		plugCapability, slotCapability := sdk.IsCapabilityProjectID(ref.PlugRef.ProjectId), sdk.IsCapabilityProjectID(ref.SlotRef.ProjectId)
		if plugCapability == slotCapability {
			continue
		}
		capability, consumer := ref.SlotRef.SdkRef(), ref.PlugRef.SdkRef()
		if plugCapability {
			capability, consumer = ref.PlugRef.SdkRef(), ref.SlotRef.SdkRef()
		}
		key := capability.ProjectId + "/" + capability.Workshop
		index, exists := indices[key]
		if !exists || consumer.ProjectId == "" || consumer.Workshop == "" || (projectID != "" && consumer.ProjectId != projectID) {
			continue
		}
		identity := workshop.CapabilityConsumer{ProjectID: consumer.ProjectId, Workshop: consumer.Workshop}
		if declared, exists := records[key].Declared[identity.Key()]; !exists || declared != identity {
			continue
		}
		if repo.Plug(ref.PlugRef.ProjectId, ref.PlugRef.Workshop, ref.PlugRef.Sdk, ref.PlugRef.Name) == nil ||
			repo.Slot(ref.SlotRef.ProjectId, ref.SlotRef.Workshop, ref.SlotRef.Sdk, ref.SlotRef.Name) == nil {
			continue
		}
		capabilities[index].Connections = append(capabilities[index].Connections, connectionJSON{
			Plug: ref.PlugRef, Slot: ref.SlotRef, Interface: connState.Interface, Manual: !connState.Auto,
		})
	}
	return SyncResponse(capabilities, http.StatusOK)
}
