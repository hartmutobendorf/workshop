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

package handlersetup

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/canonical/workshop/internal/overlord/ifacestate/schema"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

// SetTaskWorkshopManifest stores a runtime's manifest independently of the
// consumer manifests on the change. The caller must hold the state lock.
func SetTaskWorkshopManifest(task *state.Task, file *workshop.File, format sdk.Revision, image workshop.BaseImage, sdks []sdk.Setup, age Age) {
	task.Set("runtime-setup-task", task.ID())
	task.Set("runtime-"+string(age)+"-file", (*fileText)(file))
	task.Set("runtime-"+string(age)+"-format", format)
	task.Set("runtime-"+string(age)+"-base", image)
	task.Set("runtime-"+string(age)+"-sdks", sdks)
}

// InheritTaskWorkshopSetup gives an injected task its parent's runtime manifest
// and provisional declaration context. The caller must hold the state lock.
func InheritTaskWorkshopSetup(task, parent *state.Task) {
	for _, key := range []string{"runtime-setup-task", "capability-keys", "capability-consumer", "capability-requirements", "capability-transactional"} {
		var value json.RawMessage
		if err := parent.Get(key, &value); err == nil {
			task.Set(key, value)
		}
	}
}

func taskRuntimeSetup(task *state.Task) (*state.Task, error) {
	var id string
	if err := task.Get("runtime-setup-task", &id); errors.Is(err, state.ErrNoState) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	setup := task.State().Task(id)
	if setup == nil {
		return nil, fmt.Errorf("internal error: runtime setup task %q not found", id)
	}
	return setup, nil
}

// TaskWorkshopFile reads the task-local runtime definition, falling back to the
// ordinary consumer manifest. The caller must hold the state lock.
func TaskWorkshopFile(task *state.Task, age Age) (*workshop.File, error) {
	setup, err := taskRuntimeSetup(task)
	if err != nil {
		return nil, err
	}
	if setup == nil {
		name, err := Workshop(task)
		if err != nil {
			return nil, err
		}
		return WorkshopFile(task.Change(), name, age)
	}
	var file workshop.File
	if err := setup.Get("runtime-"+string(age)+"-file", (*fileText)(&file)); err != nil {
		return nil, err
	}
	return &file, nil
}

// TaskWorkshopFormat reads a runtime's format without using a consumer's name as
// its manifest key. The caller must hold the state lock.
func TaskWorkshopFormat(task *state.Task, age Age) (sdk.Revision, error) {
	setup, err := taskRuntimeSetup(task)
	if err != nil {
		return sdk.Revision{}, err
	}
	if setup == nil {
		name, err := Workshop(task)
		if err != nil {
			return sdk.Revision{}, err
		}
		return WorkshopFormat(task.Change(), name, age)
	}
	var format sdk.Revision
	err = setup.Get("runtime-"+string(age)+"-format", &format)
	return format, err
}

// TaskWorkshopBase reads a runtime's base image. The caller must hold the state
// lock.
func TaskWorkshopBase(task *state.Task, age Age) (workshop.BaseImage, error) {
	setup, err := taskRuntimeSetup(task)
	if err != nil {
		return workshop.BaseImage{}, err
	}
	if setup == nil {
		name, err := Workshop(task)
		if err != nil {
			return workshop.BaseImage{}, err
		}
		return WorkshopBase(task.Change(), name, age)
	}
	var image workshop.BaseImage
	err = setup.Get("runtime-"+string(age)+"-base", &image)
	return image, err
}

// TaskWorkshopSdks reads a runtime's SDK setups. The caller must hold the state
// lock.
func TaskWorkshopSdks(task *state.Task, age Age) ([]sdk.Setup, error) {
	setup, err := taskRuntimeSetup(task)
	if err != nil {
		return nil, err
	}
	if setup == nil {
		name, err := Workshop(task)
		if err != nil {
			return nil, err
		}
		return WorkshopSdks(task.Change(), name, age)
	}
	var sdks []sdk.Setup
	err = setup.Get("runtime-"+string(age)+"-sdks", &sdks)
	return sdks, err
}

func taskWorkshopSnapshot(task *state.Task, age Age) (*workshop.Snapshot, error) {
	format, err := TaskWorkshopFormat(task, age)
	if err != nil {
		return nil, err
	}
	image, err := TaskWorkshopBase(task, age)
	if err != nil {
		return nil, err
	}
	sdks, err := TaskWorkshopSdks(task, age)
	if err != nil {
		return nil, err
	}
	snapshot := workshop.SdkSnapshot(format, image, sdks)
	return &snapshot, nil
}

// TaskWorkshopSdkSnapshot reads the task-local snapshot up to lastIntact. The
// empty name selects the base image. The caller must hold the state lock.
func TaskWorkshopSdkSnapshot(task *state.Task, lastIntact string) (*workshop.Snapshot, error) {
	snapshot, err := taskWorkshopSnapshot(task, NewWorkshop)
	if err != nil {
		return nil, err
	}
	if lastIntact == "" {
		snapshot.Sdks = nil
		return snapshot, nil
	}
	idx := slices.IndexFunc(snapshot.Sdks, func(s sdk.ContentID) bool { return s.Name == lastIntact })
	if idx < 0 {
		return nil, fmt.Errorf("internal error: runtime has no %q SDK", lastIntact)
	}
	snapshot.Sdks = snapshot.Sdks[:idx+1]
	return snapshot, nil
}

// TaskWorkshopPreservedConns reads connections belonging to this runtime rather
// than an identically named consumer. The caller must hold the state lock.
func TaskWorkshopPreservedConns(task *state.Task) (map[string]schema.PreservedConn, error) {
	setup, err := taskRuntimeSetup(task)
	if err != nil {
		return nil, err
	}
	if setup == nil {
		name, err := Workshop(task)
		if err != nil {
			return nil, err
		}
		return WorkshopPreservedConns(task.Change(), name)
	}
	var conns map[string]schema.PreservedConn
	if err := setup.Get("runtime-preserved-conns", &conns); err != nil && !errors.Is(err, state.ErrNoState) {
		return nil, err
	}
	return conns, nil
}

// SetTaskWorkshopPreservedConns persists connections in the same runtime scope
// used by TaskWorkshopPreservedConns. The caller must hold the state lock.
func SetTaskWorkshopPreservedConns(task *state.Task, conns map[string]schema.PreservedConn) error {
	setup, err := taskRuntimeSetup(task)
	if err != nil {
		return err
	}
	if setup == nil {
		name, err := Workshop(task)
		if err != nil {
			return err
		}
		task.Change().Set(WorkshopPreservedConnsKey(name), conns)
	} else {
		setup.Set("runtime-preserved-conns", conns)
	}
	return nil
}

type runtimeSnapshotUse struct {
	Snapshot workshop.Snapshot `json:"snapshot"`
	Time     time.Time         `json:"time"`
}

// SetTaskSnapshotLastUsed records snapshot use without aliasing a same-named
// consumer manifest. The caller must hold the state lock.
func SetTaskSnapshotLastUsed(task *state.Task, age Age, when time.Time) error {
	setup, err := taskRuntimeSetup(task)
	if err != nil {
		return err
	}
	if setup == nil {
		name, err := Workshop(task)
		if err != nil {
			return err
		}
		return SetSnapshotLastUsed(task.Change(), name, age, task.ID(), when)
	}
	snapshot, err := taskWorkshopSnapshot(task, age)
	if err != nil {
		return err
	}
	task.Set("runtime-snapshot-last-used", runtimeSnapshotUse{Snapshot: *snapshot, Time: when})
	return nil
}

// TaskSnapshotLastUsedByTask reads either a runtime-local or ordinary snapshot
// use record. The caller must hold the state lock.
func TaskSnapshotLastUsedByTask(task *state.Task) (*workshop.Snapshot, time.Time, error) {
	var use runtimeSnapshotUse
	if err := task.Get("runtime-snapshot-last-used", &use); errors.Is(err, state.ErrNoState) {
		return SnapshotLastUsedByTask(task)
	} else if err != nil {
		return nil, time.Time{}, err
	}
	return &use.Snapshot, use.Time, nil
}

// RuntimeSnapshotLastUsed finds the latest use across ordinary and isolated
// runtime manifests. The caller must hold the state lock.
func RuntimeSnapshotLastUsed(change *state.Change, snapshot workshop.Snapshot) (string, time.Time, error) {
	id, when, err := SnapshotLastUsed(change, snapshot)
	if err != nil && !errors.Is(err, state.ErrNoState) {
		return "", time.Time{}, err
	}
	for _, task := range change.Tasks() {
		var use runtimeSnapshotUse
		if err := task.Get("runtime-snapshot-last-used", &use); errors.Is(err, state.ErrNoState) {
			continue
		} else if err != nil {
			return "", time.Time{}, err
		}
		if !use.Snapshot.IsBasedOn(snapshot) {
			continue
		}
		if id == "" || use.Time.After(when) || (use.Time.Equal(when) && task.ID() > id) {
			id, when = task.ID(), use.Time
		}
	}
	if id == "" {
		return "", time.Time{}, state.ErrNoState
	}
	return id, when, nil
}
