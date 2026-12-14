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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/user"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/client"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/testutil"
	"github.com/canonical/workshop/internal/workshop"
)

func (s *apiSuite) capabilityListAPI(c *check.C) {
	s.capabilityAPI(c)
	restore := testutil.FakeFunc(func() (string, error) { return "c8640deb", nil }, &workshop.NewProjectId)
	defer restore()
	_, _, err := s.b.CreateOrLoadProject(s.ctx, c.MkDir())
	c.Assert(err, check.IsNil)

	capabilityProject := sdk.CapabilityProjectID(s.user.Username)
	repo := s.d.overlord.InterfaceManager().Repository()
	for _, projectID := range []string{s.project.ProjectId, "c8640deb", "foreign-project"} {
		c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: consumer
base: ubuntu@24.04
plugs:
  service:
    interface: tunnel
    endpoint: 127.0.0.1:8081/tcp
  denied:
    interface: tunnel
    endpoint: 127.0.0.1:8082/tcp
slots:
  events:
    interface: tunnel
    endpoint: 127.0.0.1:8083/tcp
`, projectID, "test-workshop")), check.IsNil)
	}
	c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: consumer
base: ubuntu@24.04
plugs:
  service:
    interface: tunnel
    endpoint: 127.0.0.1:8081/tcp
`, s.project.ProjectId, "not-declared")), check.IsNil)
	c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: github-events
base: ubuntu@24.04
plugs:
  events:
    interface: tunnel
    endpoint: 127.0.0.1:8084/tcp
`, capabilityProject, "github-readonly")), check.IsNil)
	c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: github-service
base: ubuntu@24.04
slots:
  api:
    interface: tunnel
    endpoint: 127.0.0.1:8080/tcp
`, capabilityProject, "github-admin")), check.IsNil)
	c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: system
base: ubuntu@24.04
type: system
slots:
  api:
    interface: tunnel
    endpoint: 127.0.0.1:8085/tcp
`, "", "")), check.IsNil)

	consumerA := workshop.CapabilityConsumer{ProjectID: s.project.ProjectId, Workshop: "test-workshop"}
	consumerB := workshop.CapabilityConsumer{ProjectID: "c8640deb", Workshop: "test-workshop"}
	idleConsumer := workshop.CapabilityConsumer{ProjectID: s.project.ProjectId, Workshop: "idle-consumer"}
	st := s.d.state
	st.Lock()
	defer st.Unlock()
	records, err := workshop.CapabilityStates(st)
	c.Assert(err, check.IsNil)
	shared := records[workshop.CapabilityKey(s.user.Username, "github-readonly")]
	shared.File.Sdks = append(shared.File.Sdks, workshop.SdkRecord{Name: "github-events"})
	shared.Declared[consumerB.Key()] = consumerB
	shared.Declared[idleConsumer.Key()] = idleConsumer
	records[workshop.CapabilityKey(s.user.Username, shared.Name)] = shared
	adminFile := *shared.File
	adminFile.Name = "github-admin"
	records[workshop.CapabilityKey(s.user.Username, adminFile.Name)] = workshop.CapabilityState{
		User: s.user.Username, Name: adminFile.Name, File: &adminFile,
		Declared: map[string]workshop.CapabilityConsumer{consumerB.Key(): consumerB},
	}
	idleFile := *shared.File
	idleFile.Name = "idle-service"
	records[workshop.CapabilityKey(s.user.Username, idleFile.Name)] = workshop.CapabilityState{
		User: s.user.Username, Name: idleFile.Name, File: &idleFile,
		Declared: map[string]workshop.CapabilityConsumer{consumerA.Key(): consumerA},
	}
	workshop.SetCapabilityStates(st, records)
	st.Set("conns", map[string]any{
		fmt.Sprintf("b8639dea/test-workshop/consumer:service %s/github-readonly/github-service:api", capabilityProject): map[string]any{
			"interface": "tunnel",
		},
		fmt.Sprintf("c8640deb/test-workshop/consumer:service %s/github-readonly/github-service:api", capabilityProject): map[string]any{
			"interface": "tunnel", "auto": true,
		},
		fmt.Sprintf("%s/github-readonly/github-events:events b8639dea/test-workshop/consumer:events", capabilityProject): map[string]any{
			"interface": "tunnel",
		},
		fmt.Sprintf("c8640deb/test-workshop/consumer:service %s/github-admin/github-service:api", capabilityProject): map[string]any{
			"interface": "tunnel",
		},
		fmt.Sprintf("b8639dea/test-workshop/consumer:denied %s/github-readonly/github-service:api", capabilityProject): map[string]any{
			"interface": "tunnel", "undesired": true,
		},
		fmt.Sprintf("b8639dea/test-workshop/consumer:removed %s/github-readonly/github-service:api", capabilityProject): map[string]any{
			"interface": "tunnel",
		},
		fmt.Sprintf("b8639dea/not-declared/consumer:service %s/github-readonly/github-service:api", capabilityProject): map[string]any{
			"interface": "tunnel",
		},
		fmt.Sprintf("foreign-project/test-workshop/consumer:service %s/github-readonly/github-service:api", capabilityProject): map[string]any{
			"interface": "tunnel",
		},
		fmt.Sprintf("%s/github-readonly/github-service:token %s/github-readonly/system:github-token", capabilityProject, capabilityProject): map[string]any{
			"interface": "secret", "slot-static": map[string]any{"attributes": map[string]any{"service": "github"}},
		},
		fmt.Sprintf("%s/github-readonly/github-events:events //system:api", capabilityProject): map[string]any{
			"interface": "tunnel",
		},
		"b8639dea/test-workshop/consumer:service b8639dea/test-workshop/consumer:events": map[string]any{
			"interface": "tunnel",
		},
	})
}

func (s *apiSuite) listedCapabilities(c *check.C, query string) map[string][]client.Connection {
	req := httptest.NewRequest(http.MethodGet, "/v1/capabilities"+query, nil).WithContext(s.ctx)
	rsp := v1GetCapabilities(apiCmd("/v1/capabilities"), req, nil).(*resp)
	c.Assert(rsp.Status, check.Equals, http.StatusOK)
	data, err := json.Marshal(rsp.Result)
	c.Assert(err, check.IsNil)
	var result []client.Capability
	c.Assert(json.Unmarshal(data, &result), check.IsNil)
	capabilities := make(map[string][]client.Connection, len(result))
	for _, capability := range result {
		capabilities[capability.Name] = capability.Connections
	}
	c.Check(capabilities, check.HasLen, len(result))
	return capabilities
}

// TestCapabilitiesEmpty checks that both listing scopes return an empty array
// when no capability declarations have been applied.
func (s *apiSuite) TestCapabilitiesEmpty(c *check.C) {
	s.daemon(c)
	for _, query := range []string{"", "?project-id=" + s.project.ProjectId} {
		req := httptest.NewRequest(http.MethodGet, "/v1/capabilities"+query, nil).WithContext(s.ctx)
		rec := httptest.NewRecorder()
		v1GetCapabilities(apiCmd("/v1/capabilities"), req, nil).ServeHTTP(rec, req)
		c.Check(rec.Code, check.Equals, http.StatusOK)
		var body struct {
			Result json.RawMessage `json:"result"`
		}
		c.Assert(json.Unmarshal(rec.Body.Bytes(), &body), check.IsNil)
		c.Check(string(body.Result), check.Equals, "[]")
	}
}

// TestCapabilitiesGlobal checks that shared names appear once with established
// service links from all of the owner's projects, while unrelated links do not.
func (s *apiSuite) TestCapabilitiesGlobal(c *check.C) {
	s.capabilityListAPI(c)
	c.Check(s.listedCapabilities(c, ""), testutil.DeepUnsortedMatches, map[string][]client.Connection{
		"github-readonly": {
			{
				Plug:      client.PlugRef{ProjectId: "b8639dea", Workshop: "test-workshop", Sdk: "consumer", Name: "service"},
				Slot:      client.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"},
				Interface: "tunnel", Manual: true,
			},
			{
				Plug:      client.PlugRef{ProjectId: "c8640deb", Workshop: "test-workshop", Sdk: "consumer", Name: "service"},
				Slot:      client.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"},
				Interface: "tunnel",
			},
			{
				Plug:      client.PlugRef{Capability: "github-readonly", Sdk: "github-events", Name: "events"},
				Slot:      client.SlotRef{ProjectId: "b8639dea", Workshop: "test-workshop", Sdk: "consumer", Name: "events"},
				Interface: "tunnel", Manual: true,
			},
		},
		"github-admin": {{
			Plug:      client.PlugRef{ProjectId: "c8640deb", Workshop: "test-workshop", Sdk: "consumer", Name: "service"},
			Slot:      client.SlotRef{Capability: "github-admin", Sdk: "github-service", Name: "api"},
			Interface: "tunnel", Manual: true,
		}},
		"idle-service": {},
	})
}

// TestCapabilitiesInvalidCapabilityState checks that unreadable persisted
// declarations are reported as an API failure, not as an empty listing.
func (s *apiSuite) TestCapabilitiesInvalidCapabilityState(c *check.C) {
	s.capabilityAPI(c)
	s.d.state.Lock()
	s.d.state.Set("capabilities", true)
	s.d.state.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil).WithContext(s.ctx)
	rsp := v1GetCapabilities(apiCmd("/v1/capabilities"), req, nil).(*resp)
	c.Check(rsp.Status, check.Equals, http.StatusInternalServerError)
	c.Check(rsp.Type, check.Equals, ResponseTypeError)
	c.Check(rsp.Result, testutil.JsonEquals, map[string]any{
		"message": `cannot load capability declarations: internal error: could not unmarshal state entry "capabilities": json: cannot unmarshal bool into Go value of type map[string]workshop.CapabilityState`,
	})
}

// TestCapabilitiesInvalidConnectionState checks that connection-state failures
// remain visible instead of hiding established connections behind an empty list.
func (s *apiSuite) TestCapabilitiesInvalidConnectionState(c *check.C) {
	s.capabilityAPI(c)
	s.d.state.Lock()
	s.d.state.Set("conns", map[string]any{"not-a-connection": map[string]any{"interface": "tunnel"}})
	s.d.state.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil).WithContext(s.ctx)
	rsp := v1GetCapabilities(apiCmd("/v1/capabilities"), req, nil).(*resp)
	c.Check(rsp.Status, check.Equals, http.StatusInternalServerError)
	c.Check(rsp.Type, check.Equals, ResponseTypeError)
	c.Check(rsp.Result, testutil.JsonEquals, map[string]any{
		"message": `collecting connection information failed: malformed connection identifier: "not-a-connection"`,
	})
}

// TestCapabilitiesNoDeclarations checks that a registered, running capability
// is omitted once no applied workshop declaration references it.
func (s *apiSuite) TestCapabilitiesNoDeclarations(c *check.C) {
	s.capabilityAPI(c)
	st := s.d.state
	st.Lock()
	records, err := workshop.CapabilityStates(st)
	c.Assert(err, check.IsNil)
	key := workshop.CapabilityKey(s.user.Username, "github-readonly")
	record := records[key]
	record.Declared = nil
	record.Running = map[string]bool{s.project.ProjectId + "/test-workshop": true}
	records[key] = record
	workshop.SetCapabilityStates(st, records)
	st.Unlock()
	for _, query := range []string{"", "?project-id=" + s.project.ProjectId} {
		c.Check(s.listedCapabilities(c, query), check.DeepEquals, map[string][]client.Connection{})
	}
}

// TestCapabilitiesOmitsPrivateMetadata checks that service listings expose only
// public endpoint identities, never grants, attributes, recipes or runtime IDs.
func (s *apiSuite) TestCapabilitiesOmitsPrivateMetadata(c *check.C) {
	s.capabilityAPI(c)
	repo := s.d.overlord.InterfaceManager().Repository()
	c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: consumer
base: ubuntu@24.04
plugs:
  service:
    interface: tunnel
    endpoint: 127.0.0.1:8081/tcp
`, s.project.ProjectId, "test-workshop")), check.IsNil)
	capabilityProject := sdk.CapabilityProjectID(s.user.Username)
	st := s.d.state
	st.Lock()
	records, err := workshop.CapabilityStates(st)
	c.Assert(err, check.IsNil)
	record := records[workshop.CapabilityKey(s.user.Username, "github-readonly")]
	record.Recipe = "private source and credential selector"
	record.Origin = s.project
	records[workshop.CapabilityKey(s.user.Username, record.Name)] = record
	workshop.SetCapabilityStates(st, records)
	st.Set("conns", map[string]any{
		fmt.Sprintf("b8639dea/test-workshop/consumer:service %s/github-readonly/github-service:api", capabilityProject): map[string]any{
			"interface":   "tunnel",
			"plug-static": map[string]any{"credential": "private-static-plug"}, "plug-dynamic": map[string]any{"credential": "private-dynamic-plug"},
			"slot-static": map[string]any{"attributes": map[string]any{"service": "private-selector"}}, "slot-dynamic": map[string]any{"token": "private-token"},
		},
		fmt.Sprintf("%s/github-readonly/github-service:token %s/github-readonly/system:github-token", capabilityProject, capabilityProject): map[string]any{
			"interface": "secret", "slot-static": map[string]any{"attributes": map[string]any{"service": "private-selector"}},
		},
	})
	st.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil).WithContext(s.ctx)
	rsp := v1GetCapabilities(apiCmd("/v1/capabilities"), req, nil).(*resp)
	c.Assert(rsp.Status, check.Equals, http.StatusOK)
	c.Check(rsp.Result, testutil.JsonEquals, json.RawMessage(`[{
		"name":"github-readonly",
		"connections":[{
			"plug":{"project-id":"b8639dea","workshop":"test-workshop","sdk":"consumer","plug":"service"},
			"slot":{"project-id":"","workshop":"","capability":"github-readonly","sdk":"github-service","slot":"api"},
			"interface":"tunnel","manual":true
		}]
	}]`))
}

// TestCapabilitiesProjectScope checks that a project sees its declarations and
// service links only, including the reverse capability-plug direction.
func (s *apiSuite) TestCapabilitiesProjectScope(c *check.C) {
	s.capabilityListAPI(c)
	c.Check(s.listedCapabilities(c, "?project-id=b8639dea"), testutil.DeepUnsortedMatches, map[string][]client.Connection{
		"github-readonly": {
			{
				Plug:      client.PlugRef{ProjectId: "b8639dea", Workshop: "test-workshop", Sdk: "consumer", Name: "service"},
				Slot:      client.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"},
				Interface: "tunnel", Manual: true,
			},
			{
				Plug:      client.PlugRef{Capability: "github-readonly", Sdk: "github-events", Name: "events"},
				Slot:      client.SlotRef{ProjectId: "b8639dea", Workshop: "test-workshop", Sdk: "consumer", Name: "events"},
				Interface: "tunnel", Manual: true,
			},
		},
		"idle-service": {},
	})
	c.Check(s.listedCapabilities(c, "?project-id=c8640deb"), testutil.DeepUnsortedMatches, map[string][]client.Connection{
		"github-readonly": {{
			Plug:      client.PlugRef{ProjectId: "c8640deb", Workshop: "test-workshop", Sdk: "consumer", Name: "service"},
			Slot:      client.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"},
			Interface: "tunnel",
		}},
		"github-admin": {{
			Plug:      client.PlugRef{ProjectId: "c8640deb", Workshop: "test-workshop", Sdk: "consumer", Name: "service"},
			Slot:      client.SlotRef{Capability: "github-admin", Sdk: "github-service", Name: "api"},
			Interface: "tunnel", Manual: true,
		}},
	})
}

// TestCapabilitiesRejectsInaccessibleScopes checks that guessed namespaces and
// another user's software projects cannot select capability information.
func (s *apiSuite) TestCapabilitiesRejectsInaccessibleScopes(c *check.C) {
	s.capabilityAPI(c)
	foreign := context.WithValue(s.ctx, workshop.ContextUser, "bob")
	for _, test := range []struct {
		project string
		ctx     context.Context
		status  int
		message string
	}{
		{sdk.CapabilityProjectID(s.user.Username), s.ctx, http.StatusBadRequest, `"project-id" must identify a software project, not a capability namespace`},
		{sdk.CapabilityProjectID("bob"), s.ctx, http.StatusBadRequest, `"project-id" must identify a software project, not a capability namespace`},
		{s.project.ProjectId, foreign, http.StatusNotFound, `cannot access project: project "b8639dea" not found`},
		{"missing", s.ctx, http.StatusNotFound, `cannot access project: project "missing" not found`},
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/capabilities?project-id="+test.project, nil).WithContext(test.ctx)
		rsp := v1GetCapabilities(apiCmd("/v1/capabilities"), req, nil).(*resp)
		c.Check(rsp.Status, check.Equals, test.status)
		c.Check(rsp.Type, check.Equals, ResponseTypeError)
		c.Check(rsp.Result, testutil.JsonEquals, map[string]any{"message": test.message})
	}
}

// TestCapabilitiesRequiresHostUser checks that a workshop peer or an empty user
// identity cannot turn an unscoped request into access to another user's data.
func (s *apiSuite) TestCapabilitiesRequiresHostUser(c *check.C) {
	s.capabilityAPI(c)
	for _, ctx := range []context.Context{
		context.Background(),
		context.WithValue(context.Background(), workshop.ContextWorkshopUser, s.user.Username),
		context.WithValue(context.Background(), workshop.ContextUser, ""),
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil).WithContext(ctx)
		rsp := v1GetCapabilities(apiCmd("/v1/capabilities"), req, nil).(*resp)
		c.Check(rsp.Status, check.Equals, http.StatusForbidden)
		c.Check(rsp.Type, check.Equals, ResponseTypeError)
		c.Check(rsp.Result, testutil.JsonEquals, map[string]any{"message": "no authenticated host user"})
	}
}

// TestCapabilitiesRouteAuthentication checks the real route with trusted host
// identities and rejects guest and untrusted workshop requests.
func (s *apiSuite) TestCapabilitiesRouteAuthentication(c *check.C) {
	s.capabilityAPI(c)
	restore := testutil.FakeFunc(func(uid string) (*user.User, error) {
		if uid == "42" {
			return s.user, nil
		}
		return &user.User{Uid: uid, Username: "bob"}, nil
	}, &LookupUserId)
	defer restore()
	for _, test := range []struct {
		ctx    context.Context
		status int
		result string
	}{
		{context.WithValue(s.ctx, contextUcrednet, ucrednet{pid: 100, uid: 42, trusted: true}), http.StatusOK, `[{"name":"github-readonly","connections":[]}]`},
		{context.WithValue(s.ctx, contextUcrednet, ucrednet{pid: 100, uid: 43, trusted: true}), http.StatusOK, `[]`},
		{context.Background(), http.StatusUnauthorized, ""},
		{context.WithValue(s.ctx, contextUcrednet, ucrednet{pid: 100, uid: 42, trusted: false}), http.StatusUnauthorized, ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/capabilities", nil).WithContext(test.ctx)
		rec := httptest.NewRecorder()
		s.d.router.ServeHTTP(rec, req)
		c.Check(rec.Code, check.Equals, test.status)
		var body struct {
			Type   string          `json:"type"`
			Result json.RawMessage `json:"result"`
		}
		c.Assert(json.Unmarshal(rec.Body.Bytes(), &body), check.IsNil)
		if test.status == http.StatusOK {
			c.Check(body.Type, check.Equals, "sync")
			c.Check(body.Result, testutil.JsonEquals, json.RawMessage(test.result))
		} else {
			c.Check(body.Type, check.Equals, "error")
		}
	}
}

// TestCapabilitiesStoppedWithoutRegisteredEndpoints checks that applied
// declarations survive idle runtimes and missing endpoint registrations.
func (s *apiSuite) TestCapabilitiesStoppedWithoutRegisteredEndpoints(c *check.C) {
	runtime := s.capabilityAPI(c)
	runtime.Running = false
	st := s.d.state
	st.Lock()
	records, err := workshop.CapabilityStates(st)
	c.Assert(err, check.IsNil)
	record := records[workshop.CapabilityKey(s.user.Username, "github-readonly")]
	file := *record.File
	file.Name = "unregistered-service"
	record.Name, record.File = file.Name, &file
	records[workshop.CapabilityKey(s.user.Username, record.Name)] = record
	workshop.SetCapabilityStates(st, records)
	st.Unlock()
	for _, query := range []string{"", "?project-id=" + s.project.ProjectId} {
		c.Check(s.listedCapabilities(c, query), testutil.DeepUnsortedMatches, map[string][]client.Connection{
			"github-readonly": {}, "unregistered-service": {},
		})
	}
}

// TestCapabilitiesValidAppliedIdentities checks that foreign, mis-keyed and
// undeclared records never become capabilities merely by existing in state.
func (s *apiSuite) TestCapabilitiesValidAppliedIdentities(c *check.C) {
	s.capabilityAPI(c)
	st := s.d.state
	st.Lock()
	records, err := workshop.CapabilityStates(st)
	c.Assert(err, check.IsNil)
	record := records[workshop.CapabilityKey(s.user.Username, "github-readonly")]
	for _, name := range []string{"foreign", "wrong-key", "wrong-consumer-key", "no-declarations", "capability-consumer", "empty-consumer"} {
		copy := record
		file := *record.File
		file.Name = name
		copy.Name, copy.File = name, &file
		key := workshop.CapabilityKey(s.user.Username, name)
		switch name {
		case "foreign":
			copy.User = "bob"
			key = workshop.CapabilityKey("bob", name)
		case "wrong-key":
			key = workshop.CapabilityKey(s.user.Username, "different-name")
		case "wrong-consumer-key":
			copy.Declared = map[string]workshop.CapabilityConsumer{"incorrect": {ProjectID: s.project.ProjectId, Workshop: "test-workshop"}}
		case "no-declarations":
			copy.Declared = nil
		case "capability-consumer":
			consumer := workshop.CapabilityConsumer{ProjectID: sdk.CapabilityProjectID(s.user.Username), Workshop: "github-readonly"}
			copy.Declared = map[string]workshop.CapabilityConsumer{consumer.Key(): consumer}
		case "empty-consumer":
			consumer := workshop.CapabilityConsumer{ProjectID: s.project.ProjectId}
			copy.Declared = map[string]workshop.CapabilityConsumer{consumer.Key(): consumer}
		}
		records[key] = copy
	}
	workshop.SetCapabilityStates(st, records)
	st.Unlock()
	for _, query := range []string{"", "?project-id=" + s.project.ProjectId} {
		c.Check(s.listedCapabilities(c, query), testutil.DeepUnsortedMatches, map[string][]client.Connection{"github-readonly": {}})
	}
}
