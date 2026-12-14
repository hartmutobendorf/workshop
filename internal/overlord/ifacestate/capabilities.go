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

package ifacestate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/canonical/workshop/internal/interfaces"
	"github.com/canonical/workshop/internal/interfaces/builtin"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

func capabilityConnectionKeys(user string, ref *interfaces.ConnRef) []string {
	var keys []string
	for _, endpoint := range []sdk.Ref{ref.PlugRef.SdkRef(), ref.SlotRef.SdkRef()} {
		if sdk.IsCapabilityProjectID(endpoint.ProjectId) {
			key := workshop.CapabilityKey(user, endpoint.Workshop)
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

func checkCapabilityConflicts(st *state.State, user string, ref *interfaces.ConnRef, changeID string) error {
	for _, endpoint := range []sdk.Ref{ref.PlugRef.SdkRef(), ref.SlotRef.SdkRef()} {
		if !sdk.IsCapabilityProjectID(endpoint.ProjectId) {
			continue
		}
		if endpoint.ProjectId != sdk.CapabilityProjectID(user) {
			return fmt.Errorf("cannot access capability %q", endpoint.Workshop)
		}
		if err := workshop.CheckCapabilityConflict(st, user, endpoint.Workshop, changeID); err != nil {
			return err
		}
	}
	return nil
}

func annotateCapabilityConnections(tasks *state.TaskSet, user string, ref *interfaces.ConnRef) {
	keys := capabilityConnectionKeys(user, ref)
	if len(keys) == 0 {
		return
	}
	for _, task := range tasks.Tasks() {
		task.Set("capability-keys", keys)
	}
}

// capabilityRelationship validates runtime ownership and the consumer's applied
// definition. Only lifecycle-created tasks can supply provisional requirements.
// The caller holds the state lock.
func capabilityRelationship(st *state.State, user string, plug, slot *workshop.Workshop, task *state.Task) (bool, error) {
	plugCap := sdk.IsCapabilityProjectID(plug.Project.ProjectId)
	slotCap := sdk.IsCapabilityProjectID(slot.Project.ProjectId)
	if !plugCap && !slotCap {
		return false, nil
	}
	if user == "" || plug.User != user || slot.User != user {
		return false, fmt.Errorf("cannot connect capability endpoints owned by another user")
	}
	records, err := workshop.CapabilityStates(st)
	if err != nil {
		return false, err
	}
	for _, runtime := range []*workshop.Workshop{plug, slot} {
		if !sdk.IsCapabilityProjectID(runtime.Project.ProjectId) {
			continue
		}
		record, exists := records[workshop.CapabilityKey(user, runtime.Name)]
		if runtime.Project.ProjectId != sdk.CapabilityProjectID(user) || !exists || record.User != user || record.Name != runtime.Name {
			return false, fmt.Errorf("cannot access capability %q", runtime.Name)
		}
	}
	if plugCap && slotCap {
		if plug.Project.ProjectId == slot.Project.ProjectId && plug.Name == slot.Name {
			return false, nil
		}
		return false, fmt.Errorf("cannot connect different capability instances")
	}
	capability, consumer := slot, plug
	if plugCap {
		capability, consumer = plug, slot
	}
	identity := workshop.CapabilityConsumer{ProjectID: consumer.Project.ProjectId, Workshop: consumer.Name}
	requirements := []workshop.CapabilityRequirement(nil)
	if consumer.File != nil {
		requirements = consumer.File.Capabilities
	}
	record := records[workshop.CapabilityKey(user, capability.Name)]
	declared, applied := record.Declared[identity.Key()]
	applied = applied && declared == identity
	if task != nil {
		var requestedConsumer workshop.CapabilityConsumer
		if err := task.Get("capability-consumer", &requestedConsumer); err != nil && !errors.Is(err, state.ErrNoState) {
			return false, err
		} else if err == nil && requestedConsumer == identity {
			var taskUser string
			if err := task.Change().Get("user", &taskUser); err != nil {
				return false, err
			}
			if taskUser != user {
				return false, fmt.Errorf("cannot authorize another user's capability requirement")
			}
			if err := task.Get("capability-requirements", &requirements); err != nil {
				return false, err
			}
			applied = true
		}
	}
	if !applied || !slices.ContainsFunc(requirements, func(requirement workshop.CapabilityRequirement) bool {
		return requirement.Name == capability.Name
	}) {
		return false, fmt.Errorf("workshop %q does not declare capability %q", consumer.Name, capability.Name)
	}
	return true, nil
}

func (m *InterfaceManager) capabilityConnectionAllowed(task *state.Task, user string, ref *interfaces.ConnRef) (bool, error) {
	if !sdk.IsCapabilityProjectID(ref.PlugRef.ProjectId) && !sdk.IsCapabilityProjectID(ref.SlotRef.ProjectId) {
		return false, nil
	}
	ctx := context.WithValue(context.Background(), workshop.ContextUser, user)
	plugCtx := context.WithValue(ctx, workshop.ContextProjectId, ref.PlugRef.ProjectId)
	plug, err := m.backend.Workshop(plugCtx, ref.PlugRef.Workshop)
	if err != nil {
		return false, err
	}
	slotCtx := context.WithValue(ctx, workshop.ContextProjectId, ref.SlotRef.ProjectId)
	slot, err := m.backend.Workshop(slotCtx, ref.SlotRef.Workshop)
	if err != nil {
		return false, err
	}
	return capabilityRelationship(m.state, user, plug, slot, task)
}

func (m *InterfaceManager) capabilityAutoConnectChecker(task *state.Task, user string, conns []interfaces.ConnRef) checker {
	return autoConnectCheckerWithPolicy(conns, func(plug *interfaces.ConnectedPlug, slot *interfaces.ConnectedSlot) (bool, error) {
		ref := interfaces.ConnRef{PlugRef: plug.Ref(), SlotRef: slot.Ref()}
		if (sdk.IsCapabilityProjectID(ref.PlugRef.ProjectId) || sdk.IsCapabilityProjectID(ref.SlotRef.ProjectId)) && !slices.Contains(conns, ref) {
			// Capability runtimes inherit no unrelated host facilities and a
			// declared dependency alone does not choose service endpoints.
			return false, nil
		}
		verified, err := m.capabilityConnectionAllowed(task, user, &ref)
		if err != nil {
			return false, err
		}
		return checkConnectionPolicy(plug, slot, true, verified)
	})
}

// registerCapabilityEndpoints discovers retained and stopped capability runtimes
// before reloadConnections is allowed to prune saved identities.
func (m *InterfaceManager) registerCapabilityEndpoints(names map[string][]string) error {
	records, err := workshop.CapabilityStates(m.state)
	if err != nil {
		return err
	}
	for key, record := range records {
		if record.User == "" || record.Name == "" || key != workshop.CapabilityKey(record.User, record.Name) {
			return fmt.Errorf("invalid persisted capability identity %q", key)
		}
		projectID := sdk.CapabilityProjectID(record.User)
		names[projectID] = append(names[projectID], record.Name)
		ctx := context.WithValue(context.Background(), workshop.ContextUser, record.User)
		ctx = context.WithValue(ctx, workshop.ContextProjectId, projectID)
		runtime, err := m.backend.Workshop(ctx, record.Name)
		if errors.Is(err, workshop.ErrWorkshopNotLaunched) {
			// A persisted launch or replacement can resume after registration.
			// Retain the identity so its valid saved connections are not pruned.
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot load capability %q: %w", record.Name, err)
		}
		if runtime.User != record.User || runtime.Project.ProjectId != projectID || runtime.Name != record.Name {
			return fmt.Errorf("capability %q runtime ownership does not match its record", record.Name)
		}
		if err := m.recreateInternalMounts(ctx, record.Name); err != nil {
			return fmt.Errorf("cannot create internal mounts for capability %q: %w", record.Name, err)
		}
		infos, err := runtime.SdkInfosByInstallOrder(ctx, builtin.Sanitize)
		if err != nil {
			return fmt.Errorf("cannot obtain installed SDKs for capability %q: %w", record.Name, err)
		}
		for _, info := range infos {
			if err := m.repo.AddSdk(info); err != nil {
				return fmt.Errorf("cannot register capability %q SDK %q: %w", record.Name, info.Name, err)
			}
		}
	}
	return nil
}

func (m *InterfaceManager) capabilityConnectionOwner(ref *interfaces.ConnRef) (string, error) {
	records, err := workshop.CapabilityStates(m.state)
	if err != nil {
		return "", err
	}
	for _, endpoint := range []sdk.Ref{ref.PlugRef.SdkRef(), ref.SlotRef.SdkRef()} {
		if !sdk.IsCapabilityProjectID(endpoint.ProjectId) {
			continue
		}
		record, exists := records[endpoint.ProjectId+"/"+endpoint.Workshop]
		if !exists || record.User == "" || record.Name != endpoint.Workshop || sdk.CapabilityProjectID(record.User) != endpoint.ProjectId {
			return "", fmt.Errorf("cannot access capability %q", endpoint.Workshop)
		}
		return record.User, nil
	}
	return "", nil
}

// DisconnectCapabilityConsumer releases only this consumer's service links to
// the named capability. Capability-local secret grants and other consumers'
// connections are retained. The caller must hold the state lock.
func DisconnectCapabilityConsumer(st *state.State, consumer *workshop.Workshop, name string) (*state.TaskSet, error) {
	conns, err := getConns(st)
	if err != nil {
		return nil, err
	}
	projectID := sdk.CapabilityProjectID(consumer.User)
	var refs []interfaces.ConnRef
	for id := range conns {
		ref, err := interfaces.ParseConnRef(id)
		if err != nil {
			return nil, err
		}
		plugConsumer := ref.PlugRef.ProjectId == consumer.Project.ProjectId && ref.PlugRef.Workshop == consumer.Name
		slotConsumer := ref.SlotRef.ProjectId == consumer.Project.ProjectId && ref.SlotRef.Workshop == consumer.Name
		plugCapability := ref.PlugRef.ProjectId == projectID && ref.PlugRef.Workshop == name
		slotCapability := ref.SlotRef.ProjectId == projectID && ref.SlotRef.Workshop == name
		if (plugConsumer && slotCapability) || (slotConsumer && plugCapability) {
			refs = append(refs, *ref)
		}
	}
	slices.SortFunc(refs, func(a, b interfaces.ConnRef) int { return strings.Compare(a.ID(), b.ID()) })
	tasks := state.NewTaskSet()
	seen := make(map[interfaces.ConnRef]bool, len(refs))
	for _, ref := range refs {
		maybeAddDisconnect(st, tasks, ref, true, seen)
	}
	for _, task := range tasks.Tasks() {
		task.Set("project", consumer.Project)
		task.Set("workshop", consumer.Name)
		task.Set("capability-keys", []string{workshop.CapabilityKey(consumer.User, name)})
	}
	return tasks, nil
}

// capabilityWorkshopConnections includes each applied consumer's explicit
// service requests when a shared provider is replaced without rebuilding those
// consumers. Capability-local connections remain isolated to the runtime file.
func (m *InterfaceManager) capabilityWorkshopConnections(task *state.Task, runtime *workshop.Workshop) ([]interfaces.ConnRef, error) {
	conns := workshopConns(runtime)
	if !sdk.IsCapabilityProjectID(runtime.Project.ProjectId) {
		return conns, nil
	}
	records, err := workshop.CapabilityStates(m.state)
	if err != nil {
		return nil, err
	}
	record, exists := records[workshop.CapabilityKey(runtime.User, runtime.Name)]
	if !exists || record.User != runtime.User || record.Name != runtime.Name || runtime.Project.ProjectId != sdk.CapabilityProjectID(runtime.User) {
		return nil, fmt.Errorf("cannot access capability %q", runtime.Name)
	}
	for key, identity := range record.Declared {
		if key != identity.Key() {
			return nil, fmt.Errorf("invalid capability consumer identity %q", key)
		}
		ctx := context.WithValue(context.Background(), workshop.ContextUser, runtime.User)
		ctx = context.WithValue(ctx, workshop.ContextProjectId, identity.ProjectID)
		consumer, err := m.backend.Workshop(ctx, identity.Workshop)
		if err != nil {
			return nil, err
		}
		for _, ref := range workshopConns(consumer) {
			plugHere := ref.PlugRef.ProjectId == runtime.Project.ProjectId && ref.PlugRef.Workshop == runtime.Name
			slotHere := ref.SlotRef.ProjectId == runtime.Project.ProjectId && ref.SlotRef.Workshop == runtime.Name
			if !plugHere && !slotHere {
				continue
			}
			if _, err := m.capabilityConnectionAllowed(task, runtime.User, &ref); err != nil {
				return nil, err
			}
			if !slices.Contains(conns, ref) {
				conns = append(conns, ref)
			}
		}
	}
	return conns, nil
}

func (m *InterfaceManager) maybeBoundInRuntime(current *workshop.Workshop, ref sdk.PlugRef) (sdk.PlugRef, []sdk.PlugRef, error) {
	runtime := current
	if ref.ProjectId != current.Project.ProjectId || ref.Workshop != current.Name {
		ctx := context.WithValue(context.Background(), workshop.ContextUser, current.User)
		ctx = context.WithValue(ctx, workshop.ContextProjectId, ref.ProjectId)
		var err error
		runtime, err = m.backend.Workshop(ctx, ref.Workshop)
		if err != nil {
			return sdk.PlugRef{}, nil, err
		}
		if runtime.User != current.User || runtime.Project.ProjectId != ref.ProjectId || runtime.Name != ref.Workshop {
			return sdk.PlugRef{}, nil, fmt.Errorf("cannot access connection's plug runtime")
		}
	}
	master, slaves := MaybeBound(runtime, ref)
	return master, slaves, nil
}

// capabilityConnectionAllowedOnReload considers persisted operation metadata
// while a reconciliation is provisional. Restart must neither discard a newly
// authorized service link nor treat a not-yet-committed definition as a release
// of the previous applied reference.
func (m *InterfaceManager) capabilityConnectionAllowedOnReload(user string, ref *interfaces.ConnRef) (bool, error) {
	allowed, originalErr := m.capabilityConnectionAllowed(nil, user, ref)
	if originalErr == nil {
		return allowed, nil
	}
	keys := capabilityConnectionKeys(user, ref)
	for _, change := range m.state.Changes() {
		if change.IsReady() {
			continue
		}
		var owner string
		if err := change.Get("user", &owner); err != nil || owner != user {
			continue
		}
		for _, task := range change.Tasks() {
			var pendingKeys []string
			if err := task.Get("capability-keys", &pendingKeys); err != nil || !slices.ContainsFunc(keys, func(key string) bool { return slices.Contains(pendingKeys, key) }) {
				continue
			}
			if allowed, err := m.capabilityConnectionAllowed(task, user, ref); err == nil {
				return allowed, nil
			}
			// A definition-removal task may already have written the new
			// backend file. The still-applied reference remains authoritative
			// until this operation commits, or rollback restores that file.
			plugCap, slotCap := sdk.IsCapabilityProjectID(ref.PlugRef.ProjectId), sdk.IsCapabilityProjectID(ref.SlotRef.ProjectId)
			if plugCap == slotCap {
				continue
			}
			capability, consumer := ref.SlotRef.SdkRef(), ref.PlugRef.SdkRef()
			if plugCap {
				capability, consumer = ref.PlugRef.SdkRef(), ref.SlotRef.SdkRef()
			}
			if capability.ProjectId != sdk.CapabilityProjectID(user) {
				continue
			}
			records, err := workshop.CapabilityStates(m.state)
			if err != nil {
				return false, err
			}
			record := records[workshop.CapabilityKey(user, capability.Workshop)]
			identity := workshop.CapabilityConsumer{ProjectID: consumer.ProjectId, Workshop: consumer.Workshop}
			declared, exists := record.Declared[identity.Key()]
			if !exists || declared != identity || record.User != user || record.Name != capability.Workshop {
				continue
			}
			ctx := context.WithValue(context.Background(), workshop.ContextUser, user)
			ctx = context.WithValue(ctx, workshop.ContextProjectId, consumer.ProjectId)
			runtime, err := m.backend.Workshop(ctx, consumer.Workshop)
			if err != nil {
				return false, err
			}
			if runtime.User == user && runtime.Project.ProjectId == consumer.ProjectId && runtime.Name == consumer.Workshop {
				return true, nil
			}
		}
	}
	return false, originalErr
}
