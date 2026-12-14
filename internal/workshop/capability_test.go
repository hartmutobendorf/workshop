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

package workshop_test

import (
	"bytes"
	"encoding/json"
	"errors"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/overlord/conflict"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

type capabilityStateSuite struct{}

var _ = check.Suite(capabilityStateSuite{})

// TestCleanupBlocksRecreation checks that a successful change retains its shared
// identity reservation until destructive cleanup finishes, including restart.
func (capabilityStateSuite) TestCleanupBlocksRecreation(c *check.C) {
	st := state.New(nil)
	st.Lock()
	change := st.NewChange("remove", "Remove final capability declaration")
	task := st.NewTask("begin-capability-reconcile", "Release shared instance")
	task.Set("capability-keys", []string{workshop.CapabilityKey("alice", "github-readonly")})
	task.Set("capability-cleanup-pending", true)
	change.AddTask(task)
	change.SetStatus(state.DoneStatus)
	data, err := json.Marshal(st)
	st.Unlock()
	c.Assert(err, check.IsNil)

	reloaded, err := state.ReadState(nil, bytes.NewReader(data))
	c.Assert(err, check.IsNil)
	reloaded.Lock()
	defer reloaded.Unlock()
	c.Check(workshop.CheckCapabilityConflict(reloaded, "alice", "github-readonly", ""),
		check.ErrorMatches, `capability "github-readonly" has "remove" change in progress`)
	reloaded.Task(task.ID()).Set("capability-cleanup-pending", false)
	c.Check(workshop.CheckCapabilityConflict(reloaded, "alice", "github-readonly", ""), check.IsNil)
}

// TestConflictIsUserWide checks that a connection operation in another project
// blocks a shared update without blocking another user's same-named capability.
func (capabilityStateSuite) TestConflictIsUserWide(c *check.C) {
	st := state.New(nil)
	st.Lock()
	defer st.Unlock()

	change := st.NewChange("connect", "Connect shared service")
	change.Set("project-id", "project-b")
	task := st.NewTask("connect", "Connect B")
	task.Set("capability-keys", []string{workshop.CapabilityKey("alice", "github-readonly")})
	change.AddTask(task)

	err := workshop.CheckCapabilityConflict(st, "alice", "github-readonly", "")
	var busy *conflict.ChangeConflictError
	c.Assert(errors.As(err, &busy), check.Equals, true)
	c.Check(busy.ChangeID, check.Equals, change.ID())
	c.Check(busy.Workshop, check.Equals, "github-readonly")
	c.Check(workshop.CheckCapabilityConflict(st, "bob", "github-readonly", ""), check.IsNil)
	c.Check(workshop.CheckCapabilityConflict(st, "alice", "github-admin", ""), check.IsNil)
	c.Check(workshop.CheckCapabilityConflict(st, "alice", "github-readonly", change.ID()), check.IsNil)

	change.SetStatus(state.DoneStatus)
	c.Check(workshop.CheckCapabilityConflict(st, "alice", "github-readonly", ""), check.IsNil)
}

// TestRestartPreservesAppliedReferences checks that daemon-state serialization
// retains stopped declarations, running consumers, selectors, and integer ports.
func (capabilityStateSuite) TestRestartPreservesAppliedReferences(c *check.C) {
	st := state.New(nil)
	st.Lock()
	a := workshop.CapabilityConsumer{ProjectID: "project-a", Workshop: "dev"}
	b := workshop.CapabilityConsumer{ProjectID: "project-b", Workshop: "dev"}
	key := workshop.CapabilityKey("alice", "github-readonly")
	original := map[string]workshop.CapabilityState{
		key: {
			User: "alice", Name: "github-readonly",
			Origin: workshop.Project{ProjectId: "project-a", Path: "/src/project-a"},
			Recipe: "agreed recipe",
			File: &workshop.File{
				Name: "github-readonly", Base: "ubuntu@24.04", Runtime: workshop.RuntimeLXDContainer,
				Sdks: []workshop.SdkRecord{
					{Name: "github", Source: sdk.TrySource, Slots: map[string]any{
						"service": map[string]any{"interface": "tunnel", "endpoint": 3000},
					}},
					{Name: "system", Source: sdk.SystemSource, Slots: map[string]any{
						"api-key": map[string]any{"interface": "secret", "attributes": map[string]any{"service": "github", "account": "alice"}},
					}},
				},
			},
			Format:   sdk.Revision{N: 12},
			Image:    workshop.BaseImage{Name: "ubuntu@24.04", Runtime: workshop.RuntimeLXDContainer, Fingerprint: "base-image"},
			Sdks:     []sdk.Setup{{Name: "github", Source: sdk.TrySource, Revision: sdk.Revision{N: -1}, Sha3_384: "content-digest"}},
			Declared: map[string]workshop.CapabilityConsumer{a.Key(): a, b.Key(): b},
			Running:  map[string]bool{a.Key(): true},
		},
	}
	workshop.SetCapabilityStates(st, original)
	data, err := json.Marshal(st)
	st.Unlock()
	c.Assert(err, check.IsNil)

	reloaded, err := state.ReadState(nil, bytes.NewReader(data))
	c.Assert(err, check.IsNil)
	reloaded.Lock()
	defer reloaded.Unlock()
	records, err := workshop.CapabilityStates(reloaded)
	c.Assert(err, check.IsNil)
	c.Check(records, check.DeepEquals, original)
	c.Check(records[key].Running[b.Key()], check.Equals, false)
}
