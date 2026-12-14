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

package conflict_test

import (
	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/overlord/conflict"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/workshop"
)

// TestCapabilityOnlyRefreshBlocksConsumer checks that updating only a shared
// dependency still prevents concurrent ordinary operations on its initiators.
func (s *conflictSuite) TestCapabilityOnlyRefreshBlocksConsumer(c *check.C) {
	s.state.Lock()
	defer s.state.Unlock()
	change := s.state.NewChange("refresh", "Refresh shared capability")
	change.Set("project-id", s.project.ProjectId)
	task := s.state.NewTask("begin-capability-reconcile", "Reconcile shared service")
	task.Set("capability-consumers", []workshop.CapabilityConsumer{
		{ProjectID: s.project.ProjectId, Workshop: "dev"},
		{ProjectID: s.project.ProjectId, Workshop: "ci"},
	})
	change.AddTask(task)

	for _, name := range []string{"dev", "ci"} {
		err := conflict.CheckChangeConflict(s.state, s.project.ProjectId, name, nil)
		c.Check(err, check.ErrorMatches, `workshop "`+name+`" has "refresh" change in progress`)
		id, err := conflict.FindChangeByKind(s.state, s.project.ProjectId, name, "refresh")
		c.Assert(err, check.IsNil)
		c.Check(id, check.Equals, change.ID())
	}
	c.Check(conflict.CheckChangeConflict(s.state, "other-project", "dev", nil), check.IsNil)
	c.Check(conflict.CheckChangeConflict(s.state, s.project.ProjectId, "unrelated", nil), check.IsNil)
	change.SetStatus(state.DoneStatus)
	c.Check(conflict.CheckChangeConflict(s.state, s.project.ProjectId, "dev", nil), check.IsNil)
}
