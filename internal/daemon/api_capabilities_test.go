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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/client"
	"github.com/canonical/workshop/internal/fsutil"
	"github.com/canonical/workshop/internal/overlord/hookstate"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
	"github.com/canonical/workshop/internal/workshop/fakebackend"
)

func (s *apiSuite) capabilityAPI(c *check.C) *fakebackend.FakeWorkshop {
	s.daemon(c)
	project := workshop.CapabilityProject(s.user.Username)
	file := &workshop.File{
		Name: "github-readonly", Base: "ubuntu@24.04", Runtime: workshop.RuntimeLXDContainer,
		Sdks: []workshop.SdkRecord{{Name: "github-service"}},
	}
	fs := fsutil.NewBasePathFs(c.MkDir())
	runtime := &fakebackend.FakeWorkshop{
		Workshop:           &workshop.Workshop{User: s.user.Username, Name: file.Name, Project: project, File: file, InstanceID: "cap-instance", Running: true},
		WorkshopFilesystem: fs,
	}
	s.b.Workshops[project.ProjectId] = map[string]*fakebackend.FakeWorkshop{file.Name: runtime}
	consumer := workshop.CapabilityConsumer{ProjectID: s.project.ProjectId, Workshop: "test-workshop"}
	s.d.state.Lock()
	workshop.SetCapabilityStates(s.d.state, map[string]workshop.CapabilityState{
		workshop.CapabilityKey(s.user.Username, file.Name): {
			User: s.user.Username, Name: file.Name, File: file,
			Declared: map[string]workshop.CapabilityConsumer{consumer.Key(): consumer},
		},
	})
	s.d.state.Unlock()
	repo := s.d.overlord.InterfaceManager().Repository()
	c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: github-service
base: ubuntu@24.04
plugs:
  token:
    interface: secret
slots:
  api:
    interface: tunnel
    endpoint: 127.0.0.1:8080/tcp
`, project.ProjectId, file.Name)), check.IsNil)
	c.Assert(repo.AddSdk(sdk.MockInfo(c, `name: system
base: ubuntu@24.04
type: system
slots:
  github-token:
    interface: secret
    provider: keyring
    attributes:
      service: github
`, project.ProjectId, file.Name)), check.IsNil)
	return runtime
}

// TestConnectionsRejectsGuessedAndRawCapabilityScopes checks every listing
// scope, including a project-wide request without a workshop name, before any
// endpoint or keyring-selector information can be returned.
func (s *apiSuite) TestConnectionsRejectsGuessedAndRawCapabilityScopes(c *check.C) {
	s.capabilityAPI(c)
	foreign := context.WithValue(s.ctx, workshop.ContextUser, "bob")
	for _, test := range []struct {
		query  string
		ctx    context.Context
		status int
	}{
		{"?project-id=" + s.project.ProjectId + "&select=all", foreign, http.StatusNotFound},
		{"?project-id=" + sdk.CapabilityProjectID(s.user.Username) + "&select=all", s.ctx, http.StatusBadRequest},
		{"?project-id=" + sdk.CapabilityProjectID(s.user.Username) + "&workshop=github-readonly&select=all", foreign, http.StatusBadRequest},
		{"?capability=github-readonly&select=all", foreign, http.StatusNotFound},
		{"?capability=github-readonly&project-id=" + s.project.ProjectId, s.ctx, http.StatusBadRequest},
		{"?capability=github-readonly&workshop=github-readonly", s.ctx, http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/connections"+test.query, nil).WithContext(test.ctx)
		rsp := v1GetConnections(apiCmd("/v1/connections"), req, nil).(*resp)
		c.Check(rsp.Status, check.Equals, test.status, check.Commentf("query %q", test.query))
		c.Check(rsp.Type, check.Equals, ResponseTypeError)
	}
}

// TestConnectionsPublishesExplicitCapabilityIdentity checks both direct and
// applied-project listings, including disconnected secret plugs, without
// presenting the reserved namespace as an ordinary project/workshop identity.
func (s *apiSuite) TestConnectionsPublishesExplicitCapabilityIdentity(c *check.C) {
	s.capabilityAPI(c)
	for _, query := range []string{"?capability=github-readonly&select=all", "?project-id=" + s.project.ProjectId + "&select=all"} {
		req := httptest.NewRequest(http.MethodGet, "/v1/connections"+query, nil).WithContext(s.ctx)
		rsp := v1GetConnections(apiCmd("/v1/connections"), req, nil).(*resp)
		c.Assert(rsp.Status, check.Equals, http.StatusOK)
		data, err := json.Marshal(rsp.Result)
		c.Assert(err, check.IsNil)
		var result struct {
			Plugs []client.Plug
			Slots []client.Slot
		}
		c.Assert(json.Unmarshal(data, &result), check.IsNil)
		c.Assert(result.Plugs, check.HasLen, 1)
		c.Check(result.Plugs[0].Ref(), check.DeepEquals, client.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "token"})
		for _, slot := range result.Slots {
			c.Check(slot.Capability, check.Equals, "github-readonly")
			c.Check(slot.ProjectId, check.Equals, "")
			c.Check(slot.Workshop, check.Equals, "")
		}
	}
}

// TestCapabilityMutationRequiresExplicitOwnedSelector checks that neither a raw
// namespace nor a conflicting identity can select a capability for mutation.
func (s *apiSuite) TestCapabilityMutationRequiresExplicitOwnedSelector(c *check.C) {
	s.capabilityAPI(c)
	for _, endpoint := range []string{
		fmt.Sprintf(`{"project-id":%q,"workshop":"github-readonly","sdk":"github-service","plug":"token"}`, sdk.CapabilityProjectID(s.user.Username)),
		fmt.Sprintf(`{"capability":"github-readonly","project-id":%q,"sdk":"github-service","plug":"token"}`, s.project.ProjectId),
		`{"capability":"github-readonly","workshop":"github-readonly","sdk":"github-service","plug":"token"}`,
	} {
		body := `{"action":"connect","plugs":[` + endpoint + `],"slots":[{"capability":"github-readonly","sdk":"system","slot":"github-token"}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1/connections", strings.NewReader(body)).WithContext(s.ctx)
		rsp := v1PostConnections(apiCmd("/v1/connections"), req, nil).(*resp)
		c.Check(rsp.Status, check.Equals, http.StatusBadRequest)
	}
	body := `{"action":"connect","plugs":[{"capability":"github-readonly","sdk":"github-service","plug":"token"}],"slots":[{"capability":"github-readonly","sdk":"system","slot":"github-token"}]}`
	foreign := context.WithValue(s.ctx, workshop.ContextUser, "bob")
	req := httptest.NewRequest(http.MethodPost, "/v1/connections", strings.NewReader(body)).WithContext(foreign)
	rsp := v1PostConnections(apiCmd("/v1/connections"), req, nil).(*resp)
	c.Check(rsp.Status, check.Equals, http.StatusNotFound)
}

// TestCapabilityRuntimeHeaderAuthentication checks the real header middleware
// and workshopctl callback path, including a same-owner consumer's UUID guess.
func (s *apiSuite) TestCapabilityRuntimeHeaderAuthentication(c *check.C) {
	runtime := s.capabilityAPI(c)
	token := []byte(strings.Repeat("A", 43))
	c.Assert(runtime.WorkshopFilesystem.MkdirAll(filepath.Dir(workshop.CapabilityRuntimeTokenGuestPath), 0o755), check.IsNil)
	c.Assert(runtime.WorkshopFilesystem.AtomicWriteTo(bytes.NewReader(token), workshop.CapabilityRuntimeTokenGuestPath, 0o444), check.IsNil)
	for _, test := range []struct {
		user, instance, token string
		status                int
	}{
		{s.user.Username, "cap-instance", "", http.StatusForbidden},
		{s.user.Username, "cap-instance", strings.Repeat("B", 43), http.StatusForbidden},
		{"bob", "cap-instance", string(token), http.StatusForbidden},
		{s.user.Username, "cap-instance", string(token), http.StatusOK},
	} {
		ctx := context.WithValue(context.Background(), workshop.ContextWorkshopUser, test.user)
		req := httptest.NewRequest(http.MethodPost, "/v1/workshopctl", strings.NewReader(`{"args":["-h"]}`)).WithContext(ctx)
		req.Header.Set(workshopInstanceIDHeader, test.instance)
		req.Header.Set(workshop.CapabilityRuntimeAuthHeader, test.token)
		rsp := withWorkshopInstanceID(v1PostWorkshopCtl)(apiCmd("/v1/workshopctl"), req, nil).(*resp)
		c.Check(rsp.Status, check.Equals, test.status)
	}
}

// TestCapabilityHookCookieRequiresRuntimeAuthentication exercises an active
// hook's real cookie: knowing that cookie must not bypass capability-local
// authentication, including when a same-owner consumer guesses the UUID.
func (s *apiSuite) TestCapabilityHookCookieRequiresRuntimeAuthentication(c *check.C) {
	runtime := s.capabilityAPI(c)
	fs := runtime.WorkshopFilesystem
	token := strings.Repeat("A", 43)
	c.Assert(fs.MkdirAll(filepath.Dir(workshop.CapabilityRuntimeTokenGuestPath), 0o755), check.IsNil)
	c.Assert(fs.AtomicWriteTo(strings.NewReader(token), workshop.CapabilityRuntimeTokenGuestPath, 0o444), check.IsNil)
	hookPath := sdk.SdkHookPath("github-service", hookstate.SetupBase.String())
	c.Assert(fs.MkdirAll(filepath.Dir(hookPath), 0o755), check.IsNil)
	c.Assert(fs.WriteFile(hookPath, []byte("#!/bin/bash\n"), 0o644), check.IsNil)
	callbackRan := false
	s.b.ExecCallback = func(ctx context.Context, name string, args *workshop.Execution) (workshop.ExecContext, error) {
		callbackRan = true
		cookie := args.Environment["WORKSHOP_COOKIE"]
		c.Check(cookie, check.Not(check.Equals), "")
		for _, test := range []struct {
			user, instance, token string
			status                int
		}{
			{s.user.Username, runtime.InstanceID, "", http.StatusForbidden},
			{s.user.Username, "consumer-instance", token, http.StatusForbidden},
			{"bob", runtime.InstanceID, token, http.StatusForbidden},
			{s.user.Username, runtime.InstanceID, token, http.StatusOK},
		} {
			peer := context.WithValue(context.Background(), workshop.ContextWorkshopUser, test.user)
			body := fmt.Sprintf(`{"context-id":%q,"args":["-h"]}`, cookie)
			req := httptest.NewRequest(http.MethodPost, "/v1/workshopctl", strings.NewReader(body)).WithContext(peer)
			req.Header.Set(workshopInstanceIDHeader, test.instance)
			req.Header.Set(workshop.CapabilityRuntimeAuthHeader, test.token)
			rsp := withWorkshopInstanceID(v1PostWorkshopCtl)(apiCmd("/v1/workshopctl"), req, nil).(*resp)
			c.Check(rsp.Status, check.Equals, test.status)
		}
		return fakebackend.DoExecDefault(ctx, name, args)
	}
	defer func() { s.b.ExecCallback = fakebackend.DoExecDefault }()
	st := s.d.state
	st.Lock()
	task := hookstate.Hook(st, "github-service", 0, hookstate.SetupBase)
	task.Set("project", runtime.Project)
	task.Set("workshop", runtime.Name)
	change := st.NewChange("sample", "Authenticate capability hook callbacks")
	change.Set("user", s.user.Username)
	// The consumer owns the operation; its hook still runs in the capability.
	change.Set("project", s.project)
	change.AddTask(task)
	st.Unlock()
	c.Assert(s.d.overlord.StateEngine().Ensure(), check.IsNil)
	s.d.overlord.StateEngine().Wait()
	st.Lock()
	defer st.Unlock()
	c.Check(change.Err(), check.IsNil)
	c.Check(callbackRan, check.Equals, true)
}
