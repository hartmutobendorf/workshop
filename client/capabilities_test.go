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

package client_test

import (
	"errors"
	"net/http"
	"regexp"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/client"
	"github.com/canonical/workshop/internal/testutil"
)

// TestClientCapabilitiesAPIError checks that listing failures retain the
// daemon's public error message and HTTP status rather than becoming no results.
func (cs *clientSuite) TestClientCapabilitiesAPIError(c *check.C) {
	cs.status = http.StatusNotFound
	cs.rsp = `{
		"type":"error","status":"Not Found","status-code":404,
		"result":{"message":"cannot access project: project \"missing\" not found"}
	}`

	capabilities, err := cs.cli.Capabilities(&client.CapabilityOptions{ProjectId: "missing"})

	c.Check(capabilities, check.IsNil)
	c.Check(err, check.DeepEquals, &client.Error{
		Message: `cannot access project: project "missing" not found`, StatusCode: http.StatusNotFound,
	})
}

// TestClientCapabilitiesEmpty checks that an empty capability listing remains
// an empty array after decoding.
func (cs *clientSuite) TestClientCapabilitiesEmpty(c *check.C) {
	cs.rsp = `{"type":"sync","status-code":200,"result":[]}`

	capabilities, err := cs.cli.Capabilities(nil)

	c.Assert(err, check.IsNil)
	c.Check(capabilities, check.DeepEquals, []client.Capability{})
}

// TestClientCapabilitiesGlobal checks that nil and empty options select the
// user's full listing and preserve explicit endpoints, projects and server order.
func (cs *clientSuite) TestClientCapabilitiesGlobal(c *check.C) {
	cs.rsp = `{
		"type":"sync","status-code":200,"result":[
			{"name":"github-readonly","connections":[
				{
					"plug":{"project-id":"project-a","workshop":"dev","sdk":"consumer","plug":"api"},
					"slot":{"capability":"github-readonly","sdk":"github-service","slot":"api"},
					"interface":"tunnel","manual":true
				},
				{
					"plug":{"capability":"github-readonly","sdk":"github-service","plug":"events"},
					"slot":{"project-id":"project-b","workshop":"dev","sdk":"consumer","slot":"events"},
					"interface":"tunnel","manual":false
				}
			]},
			{"name":"github-admin","connections":[]}
		]
	}`
	for _, opts := range []*client.CapabilityOptions{nil, {}} {
		capabilities, err := cs.cli.Capabilities(opts)

		c.Assert(err, check.IsNil)
		c.Check(cs.req.Method, check.Equals, http.MethodGet)
		c.Check(cs.req.URL.Path, check.Equals, "/v1/capabilities")
		c.Check(cs.req.URL.RawQuery, check.Equals, "")
		c.Check(capabilities, check.DeepEquals, []client.Capability{
			{
				Name: "github-readonly",
				Connections: []client.Connection{
					{
						Plug:      client.PlugRef{ProjectId: "project-a", Workshop: "dev", Sdk: "consumer", Name: "api"},
						Slot:      client.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"},
						Interface: "tunnel", Manual: true,
					},
					{
						Plug:      client.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "events"},
						Slot:      client.SlotRef{ProjectId: "project-b", Workshop: "dev", Sdk: "consumer", Name: "events"},
						Interface: "tunnel",
					},
				},
			},
			{Name: "github-admin", Connections: []client.Connection{}},
		})
	}
}

// TestClientCapabilitiesInvalidResult checks that a malformed listing result
// is returned as a decoding error instead of being silently discarded.
func (cs *clientSuite) TestClientCapabilitiesInvalidResult(c *check.C) {
	cs.rsp = `{"type":"sync","status-code":200,"result":{}}`

	_, err := cs.cli.Capabilities(nil)

	c.Check(err, check.ErrorMatches, regexp.QuoteMeta("cannot unmarshal: json: cannot unmarshal object into Go value of type []client.Capability"))
}

// TestClientCapabilitiesProject checks that an explicit consuming project is
// sent as the sole selector and its named capability connections are decoded.
func (cs *clientSuite) TestClientCapabilitiesProject(c *check.C) {
	cs.rsp = `{
		"type":"sync","status-code":200,"result":[{
			"name":"github-readonly","connections":[{
				"plug":{"project-id":"b8639dea","workshop":"dev","sdk":"consumer","plug":"api"},
				"slot":{"capability":"github-readonly","sdk":"github-service","slot":"api"},
				"interface":"tunnel","manual":true
			}]
		}]
	}`

	capabilities, err := cs.cli.Capabilities(&client.CapabilityOptions{ProjectId: "b8639dea"})

	c.Assert(err, check.IsNil)
	c.Check(cs.req.Method, check.Equals, http.MethodGet)
	c.Check(cs.req.URL.Path, check.Equals, "/v1/capabilities")
	c.Check(cs.req.URL.RawQuery, check.Equals, "project-id=b8639dea")
	c.Check(capabilities, check.DeepEquals, []client.Capability{{
		Name: "github-readonly", Connections: []client.Connection{{
			Plug:      client.PlugRef{ProjectId: "b8639dea", Workshop: "dev", Sdk: "consumer", Name: "api"},
			Slot:      client.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"},
			Interface: "tunnel", Manual: true,
		}},
	}})
}

// TestClientCapabilitiesTransportError checks that callers can still identify
// the underlying communication failure when the capability request fails.
func (cs *clientSuite) TestClientCapabilitiesTransportError(c *check.C) {
	failure := errors.New("connection refused")
	cs.err = failure

	capabilities, err := cs.cli.Capabilities(nil)

	c.Check(capabilities, check.IsNil)
	c.Check(err, testutil.ErrorIs, failure)
}

// TestClientCapabilitiesUnexpectedResponse checks that an asynchronous
// response cannot masquerade as a successful capability listing.
func (cs *clientSuite) TestClientCapabilitiesUnexpectedResponse(c *check.C) {
	cs.rsp = `{"type":"async","status-code":202,"change":"24","result":[]}`

	capabilities, err := cs.cli.Capabilities(nil)

	c.Check(capabilities, check.IsNil)
	c.Check(err, check.ErrorMatches, `expected sync response, got "async"`)
}
