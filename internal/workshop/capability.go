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

package workshop

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/overlord/conflict"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/sdk"
)

// CapabilityConsumer identifies an applied declaration independently of whether
// its consuming workshop is currently running.
type CapabilityConsumer struct {
	ProjectID string `json:"project-id"`
	Workshop  string `json:"workshop"`
}

// Key identifies a consuming workshop across the owner's software projects.
func (c CapabilityConsumer) Key() string {
	return c.ProjectID + "/" + c.Workshop
}

// CapabilityState records ownership, the applied recipe and resolved artifacts,
// and separate declared and running consumers. It contains keyring selectors,
// never credential values. Origin locates project-local SDK sources only and
// does not give the capability access to that project's filesystem.
type CapabilityState struct {
	User     string                        `json:"user"`
	Name     string                        `json:"name"`
	Origin   Project                       `json:"origin"`
	Recipe   string                        `json:"recipe"`
	File     *File                         `json:"file"`
	Format   sdk.Revision                  `json:"format"`
	Image    BaseImage                     `json:"image"`
	Sdks     []sdk.Setup                   `json:"sdks"`
	Declared map[string]CapabilityConsumer `json:"declared"`
	Running  map[string]bool               `json:"running"`
}

// MarshalJSON retains the definition's YAML scalar types across state writes.
// Endpoint attributes are weakly typed; ordinary JSON would turn integers into
// floating-point values when the daemon reloads its state.
func (c CapabilityState) MarshalJSON() ([]byte, error) {
	type plain CapabilityState
	file, err := yaml.Marshal(c.File)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		*plain
		File string `json:"file"`
	}{plain: (*plain)(&c), File: string(file)})
}

// UnmarshalJSON restores the applied definition without changing attribute types.
func (c *CapabilityState) UnmarshalJSON(data []byte) error {
	type plain CapabilityState
	var decoded struct {
		*plain
		File string `json:"file"`
	}
	var result CapabilityState
	decoded.plain = (*plain)(&result)
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if err := yaml.Unmarshal([]byte(decoded.File), &result.File); err != nil {
		return err
	}
	*c = result
	return nil
}

// CapabilityKey identifies a named instance in its authenticated user's namespace.
func CapabilityKey(user, name string) string {
	return sdk.CapabilityProjectID(user) + "/" + name
}

// CapabilityProject supplies an internal runtime namespace, not a registered
// software project. Its empty path must never be mounted into a capability.
func CapabilityProject(user string) Project {
	return Project{ProjectId: sdk.CapabilityProjectID(user)}
}

// CapabilityStates reads persisted capability ownership and references. The
// caller must hold the state lock.
func CapabilityStates(st *state.State) (map[string]CapabilityState, error) {
	var records map[string]CapabilityState
	if err := st.Get("capabilities", &records); err != nil && !errors.Is(err, state.ErrNoState) {
		return nil, err
	}
	if records == nil {
		records = make(map[string]CapabilityState)
	}
	return records, nil
}

// SetCapabilityStates persists capability ownership and references. The caller
// must hold the state lock.
func SetCapabilityStates(st *state.State, records map[string]CapabilityState) {
	st.Set("capabilities", records)
}

// CheckCapabilityConflict rejects an operation while another change owns the
// same shared capability identity, including completed changes whose destructive
// cleanup is still pending. Tasks record their CapabilityKey values in
// "capability-keys"; the caller holds the lock and may ignore its own change.
func CheckCapabilityConflict(st *state.State, user, name, ignoreChange string) error {
	key := CapabilityKey(user, name)
	for _, change := range st.Changes() {
		if change.ID() == ignoreChange {
			continue
		}
		for _, task := range change.Tasks() {
			if change.IsReady() {
				var pending bool
				if err := task.Get("capability-cleanup-pending", &pending); err != nil && !errors.Is(err, state.ErrNoState) {
					return err
				}
				if !pending {
					continue
				}
			}
			var keys []string
			if err := task.Get("capability-keys", &keys); err != nil {
				if errors.Is(err, state.ErrNoState) {
					continue
				}
				return err
			}
			if slices.Contains(keys, key) {
				return &conflict.ChangeConflictError{
					ProjectId:    sdk.CapabilityProjectID(user),
					Workshop:     name,
					ChangeKind:   change.Kind(),
					ChangeStatus: change.Status().String(),
					ChangeID:     change.ID(),
					Message:      fmt.Sprintf("capability %q has %q change in progress", name, change.Kind()),
				}
			}
		}
	}
	return nil
}
