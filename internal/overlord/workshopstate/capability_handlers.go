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
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"time"

	"gopkg.in/tomb.v2"

	"github.com/canonical/workshop/internal/overlord/conflict"
	"github.com/canonical/workshop/internal/overlord/handlersetup"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/workshop"
)

func registerCapabilityHandlers(manager *WorkshopManager, runner *state.TaskRunner) {
	runner.AddHandler("begin-capability-reconcile", handlersetup.OnDo(manager.doBeginCapabilityReconcile), handlersetup.OnUndo(manager.undoBeginCapabilityReconcile))
	runner.AddHandler("commit-capability-reconcile", handlersetup.OnDo(manager.doCommitCapabilityReconcile), handlersetup.OnUndo(manager.undoCommitCapabilityReconcile))
	runner.AddHandler("set-capability-running", handlersetup.OnDo(manager.doSetCapabilityRunning), handlersetup.OnUndo(manager.undoSetCapabilityRunning))
	runner.AddHandler("update-capability-runtime", handlersetup.OnDo(manager.doUpdateCapabilityRuntime), handlersetup.OnUndo(manager.undoUpdateCapabilityRuntime))
	runner.AddHandler("update-workshop-definition", handlersetup.OnDo(manager.doUpdateWorkshopDefinition), handlersetup.OnUndo(manager.undoUpdateWorkshopDefinition))
	runner.AddCleanup("begin-capability-reconcile", manager.cleanupCapabilityReconcile)
}

func transactionTask(task *state.Task) (*state.Task, error) {
	if task.Kind() == "begin-capability-reconcile" {
		return task, nil
	}
	var id string
	if err := task.Get("capability-transaction-task", &id); err != nil {
		return nil, err
	}
	carrier := task.State().Task(id)
	if carrier == nil {
		return nil, fmt.Errorf("internal error: capability transaction task %q not found", id)
	}
	return carrier, nil
}

func readCapabilityTransaction(task *state.Task) (*state.Task, *capabilityTransaction, error) {
	carrier, err := transactionTask(task)
	if err != nil {
		return nil, nil, err
	}
	var transaction capabilityTransaction
	if err := carrier.Get("capability-transaction", &transaction); err != nil {
		return nil, nil, err
	}
	return carrier, &transaction, nil
}

func validateCapabilityTransaction(st *state.State, change *state.Change, transaction *capabilityTransaction, records map[string]workshop.CapabilityState) error {
	user, err := handlersetup.User(change)
	if err != nil {
		return err
	}
	if user != transaction.User {
		return fmt.Errorf("capability transaction is not owned by the authenticated user")
	}
	for _, key := range capabilityKeys(transaction) {
		previous, desired := transaction.Previous[key], transaction.Desired[key]
		record := desired
		if record == nil {
			record = previous
		}
		if record == nil || record.User != user || key != workshop.CapabilityKey(user, record.Name) {
			return fmt.Errorf("capability transaction contains an invalid owner or identity")
		}
		if err := workshop.CheckCapabilityConflict(st, user, record.Name, change.ID()); err != nil {
			return err
		}
		actual, exists := records[key]
		if previous == nil {
			if exists {
				return fmt.Errorf("capability %q changed while the operation was being prepared", record.Name)
			}
		} else if !exists || !reflect.DeepEqual(cloneCapability(actual), previous) {
			return fmt.Errorf("capability %q changed while the operation was being prepared", record.Name)
		}
	}
	return nil
}

func (w *WorkshopManager) doBeginCapabilityReconcile(task *state.Task, _ *tomb.Tomb) error {
	st := task.State()
	st.Lock()
	defer st.Unlock()
	carrier, transaction, err := readCapabilityTransaction(task)
	if err != nil {
		return err
	}
	if transaction.Begun {
		return nil
	}
	records, err := workshop.CapabilityStates(st)
	if err != nil {
		return err
	}
	if err := validateCapabilityTransaction(st, task.Change(), transaction, records); err != nil {
		return err
	}
	var setup conflict.ChangeSetup
	if err := task.Change().Get("wait-setup", &setup); err != nil && !errors.Is(err, state.ErrNoState) {
		return err
	}
	if setup.Mode == conflict.ChangeWaitOnError.String() {
		const warning = `Capability reconciliation is always transactional: with "--wait-on-error", failures restore all consumers instead of pausing the shared service.`
		st.Warnf("%s", warning)
		task.Logf("%s", warning)
	}
	for key, desired := range transaction.Desired {
		if desired == nil {
			continue
		}
		provisional := cloneCapability(*desired)
		provisional.Declared = make(map[string]workshop.CapabilityConsumer)
		provisional.Running = make(map[string]bool)
		if previous := transaction.Previous[key]; previous != nil {
			maps.Copy(provisional.Declared, previous.Declared)
			maps.Copy(provisional.Running, previous.Running)
		}
		// Provisional runtime discovery must survive a daemon restart, but it
		// does not apply the initiating consumer's reference or authorize a
		// secret connection. Those references are committed after success.
		records[key] = *provisional
	}
	transaction.Begun, transaction.Prepared = true, true
	workshop.SetCapabilityStates(st, records)
	carrier.Set("capability-transaction", transaction)
	return nil
}

func restoreCapabilityRecords(st *state.State, transaction *capabilityTransaction) error {
	records, err := workshop.CapabilityStates(st)
	if err != nil {
		return err
	}
	for key, previous := range transaction.Previous {
		if previous == nil {
			delete(records, key)
		} else {
			records[key] = *previous
		}
	}
	workshop.SetCapabilityStates(st, records)
	return nil
}

func (w *WorkshopManager) undoBeginCapabilityReconcile(task *state.Task, _ *tomb.Tomb) error {
	st := task.State()
	st.Lock()
	defer st.Unlock()
	carrier, transaction, err := readCapabilityTransaction(task)
	if err != nil {
		return err
	}
	if !transaction.Begun {
		return nil
	}
	if err := restoreCapabilityRecords(st, transaction); err != nil {
		return err
	}
	transaction.Begun, transaction.Committed = false, false
	carrier.Set("capability-transaction", transaction)
	return nil
}

func (w *WorkshopManager) doCommitCapabilityReconcile(task *state.Task, _ *tomb.Tomb) error {
	st := task.State()
	st.Lock()
	defer st.Unlock()
	carrier, transaction, err := readCapabilityTransaction(task)
	if err != nil {
		return err
	}
	if transaction.Committed {
		return nil
	}
	if !transaction.Begun {
		return fmt.Errorf("internal error: capability transaction has not been prepared")
	}
	records, err := workshop.CapabilityStates(st)
	if err != nil {
		return err
	}
	for key, desired := range transaction.Desired {
		if desired == nil {
			delete(records, key)
		} else {
			records[key] = *desired
		}
	}
	transaction.Committed = true
	workshop.SetCapabilityStates(st, records)
	carrier.Set("capability-transaction", transaction)
	return nil
}

func (w *WorkshopManager) undoCommitCapabilityReconcile(task *state.Task, _ *tomb.Tomb) error {
	st := task.State()
	st.Lock()
	defer st.Unlock()
	carrier, transaction, err := readCapabilityTransaction(task)
	if err != nil {
		return err
	}
	if err := restoreCapabilityRecords(st, transaction); err != nil {
		return err
	}
	transaction.Committed = false
	carrier.Set("capability-transaction", transaction)
	return nil
}

func (w *WorkshopManager) setCapabilityRunning(ctx context.Context, name string, running bool) error {
	instance, err := w.backend.Workshop(ctx, name)
	if err != nil {
		return err
	}
	if instance.Running == running {
		return nil
	}
	if running {
		return w.backend.StartWorkshop(ctx, name)
	}
	return w.backend.StopWorkshop(ctx, name, false)
}

func (w *WorkshopManager) doSetCapabilityRunning(task *state.Task, tomb *tomb.Tomb) error {
	user, project, name, err := handlersetup.UserProjectWorkshop(task)
	if err != nil {
		return err
	}
	ctx, cancel := handlersetup.BackendContext(tomb, user, project.ProjectId)
	defer cancel()
	instance, err := w.backend.Workshop(ctx, name)
	if err != nil {
		return err
	}
	st := task.State()
	st.Lock()
	var running, previous bool
	err = task.Get("running", &running)
	if err == nil {
		if err := task.Get("previous-running", &previous); errors.Is(err, state.ErrNoState) {
			task.Set("previous-running", instance.Running)
		} else if err != nil {
			st.Unlock()
			return err
		}
	}
	st.Unlock()
	if err != nil {
		return err
	}
	if err := w.setCapabilityRunning(ctx, name, running); err != nil {
		st.Lock()
		readErr := task.Get("previous-running", &previous)
		st.Unlock()
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		return errors.Join(err, w.setCapabilityRunning(context.WithoutCancel(ctx), name, previous))
	}
	return nil
}

func (w *WorkshopManager) undoSetCapabilityRunning(task *state.Task, tomb *tomb.Tomb) error {
	user, project, name, err := handlersetup.UserProjectWorkshop(task)
	if err != nil {
		return err
	}
	st := task.State()
	st.Lock()
	var running bool
	err = task.Get("previous-running", &running)
	st.Unlock()
	if err != nil {
		return err
	}
	ctx, cancel := handlersetup.BackendContext(tomb, user, project.ProjectId)
	defer cancel()
	return w.setCapabilityRunning(ctx, name, running)
}

func (w *WorkshopManager) updateCapabilityRuntime(task *state.Task, tomb *tomb.Tomb, age handlersetup.Age) error {
	user, project, name, err := handlersetup.UserProjectWorkshop(task)
	if err != nil {
		return err
	}
	updater, ok := w.backend.(workshop.CapabilityRuntimeUpdater)
	if !ok {
		return fmt.Errorf("backend does not support state-preserving capability updates")
	}
	st := task.State()
	st.Lock()
	file, err := handlersetup.TaskWorkshopFile(task, age)
	if err != nil {
		st.Unlock()
		return err
	}
	format, err := handlersetup.TaskWorkshopFormat(task, age)
	if err != nil {
		st.Unlock()
		return err
	}
	image, err := handlersetup.TaskWorkshopBase(task, age)
	st.Unlock()
	if err != nil {
		return err
	}
	ctx, cancel := handlersetup.BackendContext(tomb, user, project.ProjectId)
	defer cancel()
	return updater.UpdateCapabilityRuntime(ctx, name, file, format, image)
}

func (w *WorkshopManager) doUpdateCapabilityRuntime(task *state.Task, tomb *tomb.Tomb) error {
	return w.updateCapabilityRuntime(task, tomb, handlersetup.NewWorkshop)
}

func (w *WorkshopManager) undoUpdateCapabilityRuntime(task *state.Task, tomb *tomb.Tomb) error {
	return w.updateCapabilityRuntime(task, tomb, handlersetup.OldWorkshop)
}

func (w *WorkshopManager) updateWorkshopDefinition(task *state.Task, tomb *tomb.Tomb, age handlersetup.Age) error {
	user, project, name, err := handlersetup.UserProjectWorkshop(task)
	if err != nil {
		return err
	}
	updater, ok := w.backend.(workshop.WorkshopFileUpdater)
	if !ok {
		return fmt.Errorf("backend does not support applying workshop definitions without rebuilding")
	}
	st := task.State()
	st.Lock()
	file, err := handlersetup.TaskWorkshopFile(task, age)
	st.Unlock()
	if err != nil {
		return err
	}
	ctx, cancel := handlersetup.BackendContext(tomb, user, project.ProjectId)
	defer cancel()
	return updater.UpdateWorkshopFile(ctx, name, file)
}

func (w *WorkshopManager) doUpdateWorkshopDefinition(task *state.Task, tomb *tomb.Tomb) error {
	return w.updateWorkshopDefinition(task, tomb, handlersetup.NewWorkshop)
}

func (w *WorkshopManager) undoUpdateWorkshopDefinition(task *state.Task, tomb *tomb.Tomb) error {
	return w.updateWorkshopDefinition(task, tomb, handlersetup.OldWorkshop)
}

func (w *WorkshopManager) cleanupCapabilityReconcile(task *state.Task, tomb *tomb.Tomb) error {
	st := task.State()
	st.Lock()
	_, transaction, err := readCapabilityTransaction(task)
	st.Unlock()
	if err != nil {
		return err
	}
	for _, key := range capabilityKeys(transaction) {
		previous, desired := transaction.Previous[key], transaction.Desired[key]
		released := transaction.Committed && desired == nil
		provisional := !transaction.Committed && transaction.Prepared && previous == nil
		updated := transaction.Committed && transaction.Updated[key]
		if !released && !provisional && !updated {
			continue
		}
		record := desired
		if record == nil {
			record = previous
		}
		ctx, cancel := handlersetup.BackendContext(tomb, transaction.User, workshop.CapabilityProject(transaction.User).ProjectId)
		err := w.cleanupCapability(ctx, record.Name, released || provisional)
		cancel()
		if err != nil {
			st.Lock()
			task.Logf("cannot finish capability %q cleanup: %v", record.Name, err)
			st.Unlock()
			return &state.Retry{After: time.Second}
		}
	}
	st.Lock()
	task.Set("capability-cleanup-pending", false)
	st.Unlock()
	return nil
}

func (w *WorkshopManager) cleanupCapability(ctx context.Context, name string, released bool) error {
	if released {
		if err := w.backend.RemoveWorkshop(ctx, name); err != nil && !errors.Is(err, workshop.ErrWorkshopNotLaunched) {
			return err
		}
	}
	if err := w.backend.RemoveWorkshopStash(ctx, name); err != nil {
		return err
	}
	projectID := ctx.Value(workshop.ContextProjectId).(string)
	if released {
		user := ctx.Value(workshop.ContextUser).(string)
		if err := w.cleanupWorkshopUserData(user, projectID, name); err != nil {
			return err
		}
		if err := w.cleanupWorkshopCache(projectID, name); err != nil {
			return err
		}
		if err := w.cleanupWorkshopData(projectID, name); err != nil {
			return err
		}
		return nil
	}
	// State export is only temporary migration storage. Service-owned rootfs
	// state remains in place for same-base updates.
	return os.RemoveAll(workshop.StateStorageDir(projectID, name))
}
