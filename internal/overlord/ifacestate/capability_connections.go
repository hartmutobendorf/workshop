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
	"fmt"
	"slices"
	"strings"

	"gopkg.in/tomb.v2"

	"github.com/canonical/workshop/internal/interfaces"
	"github.com/canonical/workshop/internal/overlord/handlersetup"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

func capabilityDeclaredConnections(consumer *workshop.Workshop, file *workshop.File) []interfaces.ConnRef {
	var refs []interfaces.ConnRef
	for _, connection := range file.Connections {
		if connection.PlugRef.Capability == "" && connection.SlotRef.Capability == "" {
			continue
		}
		ref := workshopConnectionRef(consumer, connection)
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// ReconcileCapabilityConnections applies service-declaration changes without
// replacing the consumer. It must run after its new definition and capability
// endpoints are installed, and before the capability transaction commits.
// The caller holds the state lock and supplies provisional requirement metadata
// on the returned tasks. Planning uses only the consumer identity and files.
func ReconcileCapabilityConnections(st *state.State, consumer *workshop.Workshop, previous, desired *workshop.File) (*state.TaskSet, error) {
	oldRefs := capabilityDeclaredConnections(consumer, previous)
	newRefs := capabilityDeclaredConnections(consumer, desired)
	if len(oldRefs) == len(newRefs) && !slices.ContainsFunc(oldRefs, func(ref interfaces.ConnRef) bool { return !slices.Contains(newRefs, ref) }) {
		return state.NewTaskSet(), nil
	}
	task := st.NewTask("reconcile-capability-connections", fmt.Sprintf("Reconcile %q capability service connections", consumer.Name))
	task.Set("project", consumer.Project)
	task.Set("workshop", consumer.Name)
	task.Set("previous-capability-connections", oldRefs)
	task.Set("desired-capability-connections", newRefs)
	var keys []string
	for _, refs := range [][]interfaces.ConnRef{oldRefs, newRefs} {
		for _, ref := range refs {
			for _, key := range capabilityConnectionKeys(consumer.User, &ref) {
				if !slices.Contains(keys, key) {
					keys = append(keys, key)
				}
			}
		}
	}
	task.Set("capability-keys", keys)
	return state.NewTaskSet(task), nil
}

func (m *InterfaceManager) doReconcileCapabilityConnections(task *state.Task, tomb *tomb.Tomb) error {
	user, project, name, err := handlersetup.UserProjectWorkshop(task)
	if err != nil {
		return err
	}
	ctx, cancel := handlersetup.BackendContext(tomb, user, project.ProjectId)
	defer cancel()
	consumer, err := m.backend.Workshop(ctx, name)
	if err != nil {
		return err
	}
	st := task.State()
	st.Lock()
	defer st.Unlock()
	var previous, desired []interfaces.ConnRef
	if err := task.Get("previous-capability-connections", &previous); err != nil {
		return err
	}
	if err := task.Get("desired-capability-connections", &desired); err != nil {
		return err
	}
	conns, err := getConns(st)
	if err != nil {
		return err
	}

	type connectPlan struct {
		ref  interfaces.ConnRef
		bind string
	}
	var plans []connectPlan
	planned := make(map[interfaces.ConnRef]bool)
	plan := func(ref interfaces.ConnRef, bind string) {
		if _, exists := conns[ref.ID()]; exists || planned[ref] {
			// Existing manual grants and deliberate disconnections are not
			// changed by editing a service declaration.
			return
		}
		planned[ref] = true
		plans = append(plans, connectPlan{ref: ref, bind: bind})
	}
	checker := m.capabilityAutoConnectChecker(task, user, desired)
	for _, ref := range desired {
		if _, err := m.capabilityConnectionAllowed(task, user, &ref); err != nil {
			return err
		}
		if _, err := m.repo.ResolveConnect(ref.PlugRef.ProjectId, ref.PlugRef.Workshop, ref.PlugRef.Sdk, ref.PlugRef.Name,
			ref.SlotRef.ProjectId, ref.SlotRef.Workshop, ref.SlotRef.Sdk, ref.SlotRef.Name); err != nil {
			return err
		}
		master, slaves, err := m.maybeBoundInRuntime(consumer, ref.PlugRef)
		if err != nil {
			return err
		}
		if master != ref.PlugRef {
			continue
		}
		candidates := m.repo.AutoConnectCandidateSlots(ref.PlugRef.ProjectId, ref.PlugRef.Workshop,
			ref.PlugRef.Sdk, ref.PlugRef.Name, checker)
		if !slices.ContainsFunc(candidates, func(slot *sdk.SlotInfo) bool { return slot.Ref() == ref.SlotRef }) {
			// Explicit requests still obey automatic interface policy,
			// particularly the prohibition on declarative secret grants.
			continue
		}
		plan(ref, "")
		for _, slave := range slaves {
			plan(interfaces.ConnRef{PlugRef: slave, SlotRef: ref.SlotRef}, ref.ID())
		}
	}

	wasDeclared := make(map[string]bool, len(previous))
	isDeclared := make(map[string]bool, len(desired))
	for _, ref := range previous {
		wasDeclared[ref.ID()] = true
	}
	for _, ref := range desired {
		isDeclared[ref.ID()] = true
	}
	var stale []interfaces.ConnRef
	for id, conn := range conns {
		if !conn.Auto {
			continue
		}
		bound, _ := conn.DynamicPlugAttrs["bind"].(string)
		if (!wasDeclared[id] && !wasDeclared[bound]) || isDeclared[id] || isDeclared[bound] {
			continue
		}
		ref, err := interfaces.ParseConnRef(id)
		if err != nil {
			return err
		}
		stale = append(stale, *ref)
	}
	slices.SortFunc(stale, func(a, b interfaces.ConnRef) int { return strings.Compare(a.ID(), b.ID()) })
	tasks := state.NewTaskSet()
	seen := make(map[interfaces.ConnRef]bool, len(stale))
	for _, ref := range stale {
		maybeAddDisconnect(st, tasks, ref, true, seen)
	}
	for _, planned := range plans {
		ref := planned.ref
		connect := st.NewTask("connect", fmt.Sprintf("Connect %q to %q", ref.PlugRef.ShortRef(), ref.SlotRef.ShortRef()))
		connect.Set("plug", ref.PlugRef)
		connect.Set("slot", ref.SlotRef)
		connect.Set("auto", true)
		connect.Set("delayed-setup-profile", planned.bind != "")
		attrs := map[string]any{"auto-explicit": "true"}
		if planned.bind != "" {
			attrs["bind"] = planned.bind
		}
		connect.Set("plug-dynamic", attrs)
		if len(tasks.Tasks()) > 0 {
			connect.WaitFor(tasks.Tasks()[len(tasks.Tasks())-1])
		}
		tasks.AddTask(connect)
	}
	for _, child := range tasks.Tasks() {
		child.Set("project", consumer.Project)
		child.Set("workshop", consumer.Name)
	}
	handlersetup.InjectTasks(task, tasks)
	st.EnsureBefore(0)
	task.SetStatus(state.DoneStatus)
	return nil
}
