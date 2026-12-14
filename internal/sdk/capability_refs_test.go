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

package sdk_test

import (
	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/sdk"
)

type capabilityReferenceSuite struct{}

var _ = check.Suite(&capabilityReferenceSuite{})

// TestCapabilityDiagnosticReference checks that a same-named workshop and
// capability are distinguishable in errors without changing persistent IDs.
func (capabilityReferenceSuite) TestCapabilityDiagnosticReference(c *check.C) {
	project := sdk.CapabilityProjectID("alice")
	ref := sdk.Ref{ProjectId: project, Workshop: "github-readonly", Sdk: "github-service"}
	c.Check(ref.ShortRef(), check.Equals, "capability/github-readonly/github-service")
	c.Check(ref.String(), check.Equals, project+"/github-readonly/github-service")
	plug := sdk.PlugRef{ProjectId: project, Workshop: ref.Workshop, Sdk: ref.Sdk, Name: "token"}
	slot := sdk.SlotRef{ProjectId: project, Workshop: ref.Workshop, Sdk: ref.Sdk, Name: "api"}
	c.Check(plug.ShortRef(), check.Equals, "capability/github-readonly/github-service:token")
	c.Check(slot.ShortRef(), check.Equals, "capability/github-readonly/github-service:api")
	ref.ProjectId = "12345678"
	c.Check(ref.ShortRef(), check.Equals, "github-readonly/github-service")
}
