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

package workshopstate

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/canonical/workshop/internal/overlord/conflict"
	"github.com/canonical/workshop/internal/overlord/handlersetup"
	"github.com/canonical/workshop/internal/overlord/hookstate"
	"github.com/canonical/workshop/internal/overlord/ifacestate"
	"github.com/canonical/workshop/internal/overlord/sdkstate"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

type capabilityTransaction struct {
	User      string                               `json:"user"`
	Consumers []workshop.CapabilityConsumer        `json:"consumers"`
	Previous  map[string]*workshop.CapabilityState `json:"previous"`
	Desired   map[string]*workshop.CapabilityState `json:"desired"`
	Updated   map[string]bool                      `json:"updated"`
	Prepared  bool                                 `json:"prepared"`
	Begun     bool                                 `json:"begun"`
	Committed bool                                 `json:"committed"`
}

func cloneCapability(record workshop.CapabilityState) *workshop.CapabilityState {
	record.Declared = maps.Clone(record.Declared)
	if record.Declared == nil {
		record.Declared = make(map[string]workshop.CapabilityConsumer)
	}
	record.Running = maps.Clone(record.Running)
	if record.Running == nil {
		record.Running = make(map[string]bool)
	}
	return &record
}

func capabilityKeys(transaction *capabilityTransaction) []string {
	keys := slices.Collect(maps.Keys(transaction.Previous))
	slices.Sort(keys)
	return keys
}

func (w *WorkshopManager) planCapabilityTransaction(ctx context.Context, project workshop.Project, current, latest []Manifest, action string) (*capabilityTransaction, error) {
	user, err := capabilityUser(ctx)
	if err != nil {
		return nil, err
	}
	records, err := workshop.CapabilityStates(w.state)
	if err != nil {
		return nil, err
	}
	consumers := capabilityConsumers(project, current)
	maps.Copy(consumers, capabilityConsumers(project, latest))
	transaction := &capabilityTransaction{
		User:     user,
		Previous: make(map[string]*workshop.CapabilityState),
		Desired:  make(map[string]*workshop.CapabilityState),
	}
	for key, record := range records {
		if record.User != user {
			continue
		}
		for consumer := range record.Declared {
			if consumers[consumer] {
				transaction.Previous[key] = cloneCapability(record)
				transaction.Desired[key] = cloneCapability(record)
				break
			}
		}
	}

	requested := make(map[string]string)
	for _, manifest := range latest {
		consumer := workshop.CapabilityConsumer{ProjectID: project.ProjectId, Workshop: manifest.File.Name}
		for _, requirement := range manifest.File.Capabilities {
			key := workshop.CapabilityKey(user, requirement.Name)
			recipe, err := capabilityRecipe(requirement, project)
			if err != nil {
				return nil, err
			}
			if previous, ok := requested[key]; ok && previous != recipe {
				return nil, fmt.Errorf("capability %q declarations conflict in the requested workshops", requirement.Name)
			}
			requested[key] = recipe
			record, exists := records[key]
			if exists {
				if err := checkCapabilityAgreement(record, user, requirement.Name, recipe, consumers); err != nil {
					return nil, err
				}
			}
			idx := slices.IndexFunc(manifest.Capabilities, func(record workshop.CapabilityState) bool { return record.Name == requirement.Name })
			if idx < 0 {
				return nil, fmt.Errorf("capability %q artifacts have not been resolved", requirement.Name)
			}
			candidate := manifest.Capabilities[idx]
			if candidate.User != user || candidate.Recipe != recipe || candidate.File == nil || candidate.File.Name != requirement.Name {
				return nil, fmt.Errorf("capability %q resolved manifest does not match its declaration", requirement.Name)
			}
			if _, ok := transaction.Previous[key]; !ok {
				if exists {
					transaction.Previous[key] = cloneCapability(record)
				} else {
					transaction.Previous[key] = nil
				}
			}
			if planned := transaction.Desired[key]; planned != nil {
				candidate.Declared, candidate.Running = planned.Declared, planned.Running
			} else if exists {
				candidate.Declared, candidate.Running = maps.Clone(record.Declared), maps.Clone(record.Running)
			}
			// SDK updates retain the actual base root filesystem. A changed
			// explicit base is a genuine rebuild with SDK state migration.
			if exists && record.File.Base == candidate.File.Base {
				candidate.Image = record.Image
			}
			transaction.Desired[key] = cloneCapability(candidate)
			transaction.Desired[key].Declared[consumer.Key()] = consumer
		}
	}

	for key, desired := range transaction.Desired {
		for consumer := range consumers {
			switch action {
			case "launch", "refresh":
				keep := false
				for _, manifest := range latest {
					ref := workshop.CapabilityConsumer{ProjectID: project.ProjectId, Workshop: manifest.File.Name}
					if ref.Key() != consumer {
						continue
					}
					keep = slices.ContainsFunc(manifest.File.Capabilities, func(requirement workshop.CapabilityRequirement) bool {
						return workshop.CapabilityKey(user, requirement.Name) == key
					})
				}
				if keep {
					desired.Running[consumer] = true
				} else {
					delete(desired.Declared, consumer)
					delete(desired.Running, consumer)
				}
			case "start":
				if _, ok := desired.Declared[consumer]; ok {
					desired.Running[consumer] = true
				}
			case "stop":
				delete(desired.Running, consumer)
			case "remove":
				delete(desired.Declared, consumer)
				delete(desired.Running, consumer)
			}
		}
		if len(desired.Declared) == 0 {
			transaction.Desired[key] = nil
		}
	}
	for _, key := range capabilityKeys(transaction) {
		record := transaction.Desired[key]
		if record == nil {
			record = transaction.Previous[key]
		}
		if err := workshop.CheckCapabilityConflict(w.state, user, record.Name, ""); err != nil {
			return nil, err
		}
	}
	if len(transaction.Previous) > 0 {
		for _, manifests := range [][]Manifest{current, latest} {
			for _, manifest := range manifests {
				consumer := workshop.CapabilityConsumer{ProjectID: project.ProjectId, Workshop: manifest.File.Name}
				if consumers[consumer.Key()] {
					transaction.Consumers = append(transaction.Consumers, consumer)
					delete(consumers, consumer.Key())
				}
			}
		}
	}
	return transaction, nil
}

func setCapabilityConsumerContext(tasks *state.TaskSet, project workshop.Project, file *workshop.File) {
	consumer := workshop.CapabilityConsumer{ProjectID: project.ProjectId, Workshop: file.Name}
	for _, task := range tasks.Tasks() {
		task.Set("capability-consumer", consumer)
		task.Set("capability-requirements", file.Capabilities)
	}
}

func setCapabilityRuntimeSetup(tasks *state.TaskSet, user string, previous, desired *workshop.CapabilityState) {
	if len(tasks.Tasks()) == 0 {
		return
	}
	setup := tasks.Tasks()[0]
	if previous != nil {
		handlersetup.SetTaskWorkshopManifest(setup, previous.File, previous.Format, previous.Image, previous.Sdks, handlersetup.OldWorkshop)
	}
	if desired == nil {
		desired = previous
	}
	handlersetup.SetTaskWorkshopManifest(setup, desired.File, desired.Format, desired.Image, desired.Sdks, handlersetup.NewWorkshop)
	for _, task := range tasks.Tasks() {
		task.Set("runtime-setup-task", setup.ID())
		task.Set("project", workshop.CapabilityProject(user))
		task.Set("workshop", desired.Name)
		task.Set("capability-keys", []string{workshop.CapabilityKey(user, desired.Name)})
	}
}

func appendCapabilitySet(all *state.TaskSet, previous **state.TaskSet, tasks *state.TaskSet) {
	if len(tasks.Tasks()) == 0 {
		return
	}
	if *previous != nil {
		tasks.WaitAll(*previous)
	}
	all.AddAll(tasks)
	*previous = tasks
}

func capabilityRunningTask(st *state.State, name string, running bool) *state.TaskSet {
	action := "Stop"
	if running {
		action = "Start"
	}
	task := st.NewTask("set-capability-running", fmt.Sprintf("%s %q capability", action, name))
	task.Set("running", running)
	return state.NewTaskSet(task)
}

// capabilityInstallSdks deliberately does not create shared SDK snapshots: a
// capability may already contain credentials and private service state.
func capabilityInstallSdks(st *state.State, setups []sdk.Setup) *state.TaskSet {
	all := state.NewTaskSet()
	var previous *state.TaskSet
	for _, setup := range setups {
		appendCapabilitySet(all, &previous, state.NewTaskSet(sdkstate.Install(st, setup.Name)))
		appendCapabilitySet(all, &previous, state.NewTaskSet(hookstate.Hook(st, setup.Name, 0, hookstate.SetupBase)))
	}
	return all
}

func refreshCapability(st *state.State, user string, previous, desired *workshop.CapabilityState, option conflict.RefreshOption) *state.TaskSet {
	all := state.NewTaskSet()
	var last *state.TaskSet
	add := func(tasks *state.TaskSet) { appendCapabilitySet(all, &last, tasks) }
	add(retrieveSdks(st, desired.Sdks))
	if previous.File.Base != desired.File.Base {
		add(state.NewTaskSet(retrieveBase(st, desired.Image)))
	}
	add(state.NewTaskSet(st.NewTask("create-state-storage", "Create capability SDK state storage")))
	save, restore := saveRestore(previous.Sdks, desired.Sdks)
	add(runHooks(st, save, 0, hookstate.SaveState))
	oldSdks := slices.Clone(previous.Sdks)
	slices.Reverse(oldSdks)
	add(disconnectSdks(st, oldSdks, option == conflict.RefreshRestore))
	discard := st.NewTask("discard-conns", fmt.Sprintf("Discard %q capability undesired connections", desired.Name))
	add(state.NewTaskSet(discard))
	add(capabilityRunningTask(st, desired.Name, false))
	// The complete old rootfs and SDK mounts remain recoverable until every
	// consumer operation has succeeded. In-place installation retains service
	// files even when SDKs do not implement save-state hooks.
	add(state.NewTaskSet(st.NewTask("stash-workshop", fmt.Sprintf("Stash previous %q capability", desired.Name))))
	add(uninstallSdks(st, oldSdks))
	if previous.File.Base == desired.File.Base {
		metadata := st.NewTask("update-capability-runtime", fmt.Sprintf("Update %q capability runtime metadata", desired.Name))
		add(state.NewTaskSet(metadata))
	} else {
		add(rebuildWorkshop(st, desired.Name, nil))
	}
	add(capabilityRunningTask(st, desired.Name, true))
	add(capabilityInstallSdks(st, desired.Sdks))
	if option == conflict.RefreshUpdate {
		restoreConns := st.NewTask("restore-conns", fmt.Sprintf("Restore %q capability connections", desired.Name))
		restoreConns.Set("discard-conns-task", discard.ID())
		add(state.NewTaskSet(restoreConns))
	}
	add(autoconnectSdks(st, desired.Name, desired.Sdks))
	add(runHooks(st, restore, 0, hookstate.RestoreState))
	add(runHooks(st, desired.Sdks, checkHealthTimeout, hookstate.CheckHealth))
	if len(desired.Running) == 0 {
		add(capabilityRunningTask(st, desired.Name, false))
	}
	setCapabilityRuntimeSetup(all, user, previous, desired)
	return all
}

func releaseCapability(st *state.State, user string, previous *workshop.CapabilityState) *state.TaskSet {
	all := state.NewTaskSet()
	var last *state.TaskSet
	add := func(tasks *state.TaskSet) { appendCapabilitySet(all, &last, tasks) }
	oldSdks := slices.Clone(previous.Sdks)
	slices.Reverse(oldSdks)
	add(disconnectSdks(st, oldSdks, true))
	add(state.NewTaskSet(st.NewTask("discard-conns", fmt.Sprintf("Discard %q capability connections", previous.Name))))
	add(capabilityRunningTask(st, previous.Name, false))
	add(uninstallSdks(st, oldSdks))
	setCapabilityRuntimeSetup(all, user, previous, nil)
	return all
}

func (w *WorkshopManager) reconcileCapabilityTasks(ctx context.Context, project workshop.Project, current, latest []Manifest, transaction *capabilityTransaction, consumers []*state.TaskSet, action string, option conflict.RefreshOption) ([]*state.TaskSet, error) {
	if len(transaction.Previous) == 0 {
		return consumers, nil
	}
	all := state.NewTaskSet()
	begin := w.state.NewTask("begin-capability-reconcile", "Prepare shared capability dependencies")
	begin.Set("capability-transaction", transaction)
	begin.Set("capability-keys", capabilityKeys(transaction))
	begin.Set("capability-consumers", transaction.Consumers)
	begin.Set("capability-cleanup-pending", true)
	begin.Set("project", project)
	all.AddTask(begin)
	pre := state.NewTaskSet(begin)
	transaction.Updated = make(map[string]bool)

	for _, key := range capabilityKeys(transaction) {
		previous, desired := transaction.Previous[key], transaction.Desired[key]
		var tasks *state.TaskSet
		switch {
		case desired == nil:
			tasks = releaseCapability(w.state, transaction.User, previous)
		case previous == nil:
			tasks = launch(w.state, workshop.CapabilityProject(transaction.User), capabilityManifest(*desired), 0)
			setCapabilityRuntimeSetup(tasks, transaction.User, nil, desired)
		case (action == "refresh" && option == conflict.RefreshRestore) || previous.Recipe != desired.Recipe || !reflect.DeepEqual(previous.Sdks, desired.Sdks) || hasUpdates(capabilityManifest(*previous), capabilityManifest(*desired)):
			transaction.Updated[key] = true
			tasks = refreshCapability(w.state, transaction.User, previous, desired, option)
		case len(desired.Running) > 0 && action != "stop" && action != "remove":
			tasks = capabilityRunningTask(w.state, desired.Name, true)
			setCapabilityRuntimeSetup(tasks, transaction.User, previous, desired)
		case (action == "remove" || action == "refresh") && len(desired.Running) == 0:
			tasks = capabilityRunningTask(w.state, desired.Name, false)
			setCapabilityRuntimeSetup(tasks, transaction.User, previous, desired)
		}
		if tasks != nil {
			tasks.WaitAll(pre)
			all.AddAll(tasks)
			pre = tasks
		}
	}

	// Capability requirements and service links apply independently of the
	// consuming root filesystem. Reconcile links after its new definition is
	// available, but before any shared transaction commits or removes backups.
	if action == "refresh" {
		for i, latestManifest := range latest {
			previousManifest := current[i]
			if reflect.DeepEqual(previousManifest.File.Capabilities, latestManifest.File.Capabilities) && sameConnections(previousManifest.File.Connections, latestManifest.File.Connections, true) {
				continue
			}
			var applied *state.Task
			if !hasUpdates(previousManifest, latestManifest) {
				applied = w.state.NewTask("update-workshop-definition", fmt.Sprintf("Apply %q capability requirements and service connections", latestManifest.File.Name))
				applied.Set("workshop", latestManifest.File.Name)
				applied.Set("project", project)
				handlersetup.SetTaskWorkshopManifest(applied, previousManifest.File, previousManifest.Format, previousManifest.Image, previousManifest.Sdks, handlersetup.OldWorkshop)
				handlersetup.SetTaskWorkshopManifest(applied, latestManifest.File, latestManifest.Format, latestManifest.Image, latestManifest.Sdks, handlersetup.NewWorkshop)
				consumers = append(consumers, state.NewTaskSet(applied))
			} else {
				for _, tasks := range consumers {
					last := tasks.MaybeEdge(EdgeRefreshLastTaskBeforeCleanup)
					if last == nil {
						continue
					}
					var name string
					if err := last.Get("workshop", &name); err != nil {
						return nil, err
					}
					if name == latestManifest.File.Name {
						applied = last
						break
					}
				}
			}
			consumer := &workshop.Workshop{User: transaction.User, Project: project, Name: previousManifest.File.Name, File: previousManifest.File}
			connections, err := ifacestate.ReconcileCapabilityConnections(w.state, consumer, previousManifest.File, latestManifest.File)
			if err != nil {
				return nil, err
			}
			for _, task := range connections.Tasks() {
				handlersetup.SetTaskWorkshopManifest(task, previousManifest.File, previousManifest.Format, previousManifest.Image, previousManifest.Sdks, handlersetup.OldWorkshop)
				handlersetup.SetTaskWorkshopManifest(task, latestManifest.File, latestManifest.Format, latestManifest.Image, latestManifest.Sdks, handlersetup.NewWorkshop)
				if applied != nil {
					task.WaitFor(applied)
				}
			}
			consumers = append(consumers, connections)
		}
	}

	for _, manifest := range current {
		if action != "refresh" {
			break
		}
		consumer := workshop.CapabilityConsumer{ProjectID: project.ProjectId, Workshop: manifest.File.Name}
		for _, key := range capabilityKeys(transaction) {
			previous, desired := transaction.Previous[key], transaction.Desired[key]
			if previous == nil || desired == nil {
				continue
			}
			if _, ok := previous.Declared[consumer.Key()]; !ok {
				continue
			}
			if _, ok := desired.Declared[consumer.Key()]; ok {
				continue
			}
			wp, err := w.Workshop(ctx, manifest.File.Name, project.ProjectId)
			if err != nil {
				return nil, err
			}
			disconnect, err := ifacestate.DisconnectCapabilityConsumer(w.state, wp, previous.Name)
			if err != nil {
				return nil, err
			}
			disconnect.WaitAll(pre)
			all.AddAll(disconnect)
			if len(disconnect.Tasks()) > 0 {
				pre = disconnect
			}
		}
	}

	commit := w.state.NewTask("commit-capability-reconcile", "Commit applied capability references")
	commit.Set("capability-transaction-task", begin.ID())
	commit.Set("capability-keys", capabilityKeys(transaction))
	commit.WaitAll(pre)
	for _, tasks := range consumers {
		if len(tasks.Tasks()) == 0 {
			continue
		}
		for _, task := range tasks.Tasks() {
			var name string
			if err := task.Get("workshop", &name); err != nil {
				continue
			}
			for _, manifest := range latest {
				if manifest.File.Name == name {
					setCapabilityConsumerContext(state.NewTaskSet(task), project, manifest.File)
					break
				}
			}
			task.Set("capability-keys", capabilityKeys(transaction))
		}
		tasks.WaitAll(pre)
		if last := tasks.MaybeEdge(EdgeRefreshLastTaskBeforeCleanup); last != nil {
			commit.WaitFor(last)
			if cleanup := tasks.MaybeEdge(EdgeRefreshFirstCleanupTask); cleanup != nil {
				cleanup.WaitFor(commit)
			}
		} else {
			commit.WaitAll(tasks)
		}
		all.AddAll(tasks)
	}
	if action == "stop" {
		post := state.NewTaskSet()
		for _, key := range capabilityKeys(transaction) {
			desired := transaction.Desired[key]
			if desired == nil || len(desired.Running) > 0 {
				continue
			}
			tasks := capabilityRunningTask(w.state, desired.Name, false)
			setCapabilityRuntimeSetup(tasks, transaction.User, transaction.Previous[key], desired)
			for _, consumer := range consumers {
				tasks.WaitAll(consumer)
			}
			tasks.WaitAll(pre)
			post.AddAll(tasks)
		}
		commit.WaitAll(post)
		all.AddAll(post)
	}
	all.AddTask(commit)
	for _, task := range all.Tasks() {
		task.Set("capability-transactional", true)
	}
	begin.Set("capability-transaction", transaction)
	return []*state.TaskSet{all}, nil
}
