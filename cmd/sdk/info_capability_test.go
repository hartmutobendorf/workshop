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

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/client"
)

// TestInfoCapability distinguishes user-wide capability installations from
// ordinary project workshops in the SDK info command's actual output.
func (s *sdkSuite) TestInfoCapability(c *check.C) {
	info := client.SdkFullInfo{
		Name: "github-service",
		Installed: []client.SdkInstalled{{
			Capability: "github-readonly", Base: "ubuntu@24.04", Arch: "all",
			SdkVolume: client.SdkVolume{Name: "github-service", Version: "1.0", Revision: "x1"},
		}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.Check(r.Method, check.Equals, "GET")
		c.Check(r.URL.Path, check.Equals, "/v1/sdks/github-service")
		c.Check(json.NewEncoder(w).Encode(map[string]any{"type": "sync", "result": info}), check.IsNil)
	}))
	defer srv.Close()
	ClientConfig.BaseURL = srv.URL

	cmd := (&CmdRoot{}).Command()
	cmd.SetArgs([]string{"info", "github-service", "--arch=all"})
	c.Assert(cmd.Execute(), check.IsNil)
	c.Check(strings.Fields(s.Stdout()), check.DeepEquals, []string{
		"name:", "github-service", "INSTALLED", "PROJECT", "RUNTIME", "CHANNEL", "VERSION", "BASE", "ARCH", "REV",
		"-", "capability/github-readonly", "-", "1.0", "ubuntu@24.04", "all", "x1",
	})
}
