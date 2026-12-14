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
	"context"
	"net/http"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/overlord/sdkstate"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

// TestSdkInfoCapability reports capability SDK usage without fabricating a
// software project or an ordinary workshop for that service container.
func (s *apiSuite) TestSdkInfoCapability(c *check.C) {
	s.daemon(c)
	user := s.ctx.Value(workshop.ContextUser).(string)
	ctx := context.WithValue(s.ctx, workshop.ContextProjectId, sdk.CapabilityProjectID(user))
	file := &workshop.File{Name: "github-readonly", Base: "ubuntu@24.04", Runtime: workshop.RuntimeLXDContainer}
	snapshot := workshop.BaseOnly(sdk.R(1), file.Base, file.Runtime, "fakeimage123")
	c.Assert(s.b.LaunchOrRebuildWorkshop(ctx, file, snapshot), check.IsNil)
	meta := sdk.Meta{
		Setup:   sdk.Setup{Name: "github-service", Source: sdk.TrySource, Revision: sdk.R(-1), Sha3_384: "capability-content"},
		SdkYAML: "name: github-service\nversion: 1.0\nsummary: GitHub service\n",
	}
	s.importSdkVolume(c, meta, 1024)
	c.Assert(s.b.InstallSdk(ctx, file.Name, meta.Setup), check.IsNil)

	s.vars = map[string]string{"name": "github-service"}
	req, err := s.createSdksRequest("GET", "/v1/sdks/github-service")
	c.Assert(err, check.IsNil)
	rsp := v1GetSdkInfo(apiCmd("/v1/sdks/{name}"), req, nil).(*resp)
	c.Assert(rsp.Type, check.Equals, ResponseTypeSync)
	c.Assert(rsp.Status, check.Equals, http.StatusOK)
	full := rsp.Result.(*sdkstate.SdkFullInfo)
	c.Check(full.Installed, check.DeepEquals, []sdkstate.SdkInstalled{{
		Capability: "github-readonly", Arch: "all",
		SdkVolume: sdkstate.SdkVolume{Name: "github-service", Version: "1.0", Revision: "x1", Size: 1024},
	}})
}
