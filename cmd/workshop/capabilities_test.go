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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/testutil"
)

type capabilitiesSuite struct {
	BaseWorkshopSuite
}

var _ = check.Suite(&capabilitiesSuite{})

func (s *capabilitiesSuite) SetUpTest(c *check.C) {
	s.BaseTest.SetUpTest(c)
	s.BaseWorkshopSuite.SetUpTest(c)
}

func (s *capabilitiesSuite) TearDownTest(c *check.C) {
	s.BaseWorkshopSuite.TearDownTest(c)
	s.BaseTest.TearDownTest(c)
}

func capabilityTableRows(output string) [][]string {
	var rows [][]string
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line != "" {
			rows = append(rows, strings.Fields(line))
		}
	}
	return rows
}

// TestArguments checks that capability names and other positional arguments are rejected.
func (s *capabilitiesSuite) TestArguments(c *check.C) {
	for _, tc := range []struct {
		args  []string
		count int
	}{
		{[]string{"capabilities", "github"}, 1},
		{[]string{"capabilities", "--global", "github", "extra"}, 2},
	} {
		cmd := (&CmdRoot{}).Command()
		cmd.SetArgs(tc.args)
		err := cmd.Execute()
		c.Check(err, check.ErrorMatches, fmt.Sprintf("accepts 0 arg\\(s\\), received %d", tc.count))
		c.Check(s.Stdout(), check.Equals, "")
	}
}

// TestEmpty checks that an empty project or global result produces no table or project-path lookup.
func (s *capabilitiesSuite) TestEmpty(c *check.C) {
	var calls []string
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/projects":
			fmt.Fprintln(w, `{"type":"sync","result":{"id":"project-a","path":"/projects/a"}}`)
		case "GET /v1/capabilities":
			fmt.Fprintln(w, `{"type":"sync","result":[]}`)
		default:
			c.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	for _, global := range []bool{false, true} {
		calls = nil
		args := []string{"capabilities"}
		expected := []string{"POST /v1/projects", "GET /v1/capabilities"}
		if global {
			args = append(args, "--global")
			expected = []string{"GET /v1/capabilities"}
		}
		cmd := (&CmdRoot{cwd: c.MkDir()}).Command()
		cmd.SetArgs(args)
		c.Check(cmd.Execute(), check.IsNil)
		c.Check(s.Stdout(), check.Equals, "")
		c.Check(calls, check.DeepEquals, expected)
	}
}

// TestErrors checks that project resolution, capability listing, and project-path errors reach the caller.
func (s *capabilitiesSuite) TestErrors(c *check.C) {
	var failure string
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		request := r.Method + " " + r.URL.Path
		if request == failure {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"type":"error","status-code":400,"result":{"message":%q}}`, "cannot read "+failure)
			return
		}
		switch request {
		case "POST /v1/projects":
			fmt.Fprintln(w, `{"type":"sync","result":{"id":"project-a","path":"/projects/a"}}`)
		case "GET /v1/capabilities":
			fmt.Fprintln(w, `{"type":"sync","result":[{"name":"github","connections":[{"interface":"tunnel","manual":false,"plug":{"project-id":"project-a","workshop":"dev","sdk":"app","plug":"api"},"slot":{"capability":"github","sdk":"service","slot":"api"}}]}]}`)
		default:
			c.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	for _, failure = range []string{"POST /v1/projects", "GET /v1/capabilities", "GET /v1/projects"} {
		cmd := (&CmdRoot{cwd: c.MkDir()}).Command()
		args := []string{"capabilities"}
		if failure == "GET /v1/projects" {
			args = append(args, "--global")
		}
		cmd.SetArgs(args)
		c.Check(cmd.Execute(), check.ErrorMatches, regexp.QuoteMeta("cannot read "+failure))
		c.Check(s.Stdout(), check.Equals, "")
	}
}

// TestFlagConflict checks that explicitly combining project and global selectors fails before making requests.
func (s *capabilitiesSuite) TestFlagConflict(c *check.C) {
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		c.Errorf("unexpected request: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	})
	for _, args := range [][]string{
		{"--project", "/projects/a", "capabilities", "--global"},
		{"capabilities", "--project", "/projects/a", "--global"},
		{"capabilities", "--global=false", "--project", "/projects/a"},
	} {
		cmd := (&CmdRoot{}).Command()
		cmd.SetArgs(args)
		c.Check(cmd.Execute(), check.ErrorMatches, `cannot list capabilities: "--project" incompatible with "--global"`)
		c.Check(s.Stdout(), check.Equals, "")
	}
}

// TestGlobal checks user-wide listing outside a project, project disambiguation, both endpoint directions, and row order.
func (s *capabilitiesSuite) TestGlobal(c *check.C) {
	home, err := os.UserHomeDir()
	c.Assert(err, check.IsNil)
	var calls []string
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		c.Check(r.Method, check.Equals, "GET")
		c.Check(r.URL.Query(), check.DeepEquals, url.Values{})
		switch r.URL.Path {
		case "/v1/capabilities":
			fmt.Fprintln(w, `{"type":"sync","result":[
				{"name":"idle","connections":[]},
				{"name":"github","connections":[
					{"interface":"tunnel","manual":false,"plug":{"project-id":"project-b","workshop":"dev","sdk":"app","plug":"api"},"slot":{"capability":"github","sdk":"service","slot":"api"}},
					{"interface":"tunnel","manual":true,"plug":{"capability":"github","sdk":"service","plug":"callback"},"slot":{"project-id":"project-a","workshop":"dev","sdk":"app","slot":"callback"}},
					{"interface":"tunnel","manual":false,"plug":{"project-id":"unknown-project","workshop":"dev","sdk":"app","plug":"api"},"slot":{"capability":"github","sdk":"service","slot":"api"}},
					{"interface":"tunnel","manual":false,"plug":{"project-id":"missing-path","workshop":"dev","sdk":"app","plug":"api"},"slot":{"capability":"github","sdk":"service","slot":"api"}}
				]}
			]}`)
		case "/v1/projects":
			EncodeResponseBody(c, w, map[string]any{"type": "sync", "result": []map[string]string{
				{"id": "project-b", "path": filepath.Join(home, "capabilities-project-b")},
				{"id": "project-a", "path": filepath.Join(home, "capabilities-project-a")},
				{"id": "missing-path", "path": "(missing)"},
			}})
		default:
			c.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	cmd := (&CmdRoot{cwd: c.MkDir()}).Command()
	cmd.SetArgs([]string{"capabilities", "--global"})
	c.Assert(cmd.Execute(), check.IsNil)
	c.Check(capabilityTableRows(s.Stdout()), check.DeepEquals, [][]string{
		{"CAPABILITY", "PROJECT", "INTERFACE", "PLUG", "SLOT"},
		{"github", "missing-path", "tunnel", "dev/app:api", "capability/github/service:api"},
		{"github", "unknown-project", "tunnel", "dev/app:api", "capability/github/service:api"},
		{"github", "~/capabilities-project-a", "tunnel", "capability/github/service:callback", "dev/app:callback"},
		{"github", "~/capabilities-project-b", "tunnel", "dev/app:api", "capability/github/service:api"},
		{"idle", "-", "-", "-", "-"},
	})
	c.Check(calls, check.DeepEquals, []string{"GET /v1/capabilities", "GET /v1/projects"})
	c.Check(s.Stderr(), check.Equals, "")
}

// TestNoHeaders checks header suppression and unconnected rows in project and global listings.
func (s *capabilitiesSuite) TestNoHeaders(c *check.C) {
	var calls []string
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/projects":
			fmt.Fprintln(w, `{"type":"sync","result":{"id":"project-a","path":"/projects/a"}}`)
		case "GET /v1/capabilities":
			fmt.Fprintln(w, `{"type":"sync","result":[{"name":"idle","connections":[]}]}`)
		default:
			c.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	for _, global := range []bool{false, true} {
		s.ResetStdStreams()
		calls = nil
		args := []string{"capabilities", "--no-headers"}
		expectedRow := []string{"idle", "-", "-", "-"}
		expectedCalls := []string{"POST /v1/projects", "GET /v1/capabilities"}
		if global {
			args = append(args, "--global")
			expectedRow = append(expectedRow, "-")
			expectedCalls = []string{"GET /v1/capabilities"}
		}
		cmd := (&CmdRoot{cwd: c.MkDir()}).Command()
		cmd.SetArgs(args)
		c.Check(cmd.Execute(), check.IsNil)
		c.Check(capabilityTableRows(s.Stdout()), check.DeepEquals, [][]string{expectedRow})
		c.Check(calls, check.DeepEquals, expectedCalls)
	}
}

// TestProjectCompletion checks that the project selector offers registered project paths for capabilities.
func (s *capabilitiesSuite) TestProjectCompletion(c *check.C) {
	projectPath := c.MkDir()
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		c.Check(r.Method, check.Equals, "GET")
		c.Check(r.URL.Path, check.Equals, "/v1/projects")
		EncodeResponseBody(c, w, map[string]any{"type": "sync", "result": []map[string]string{
			{"id": "project-a", "path": projectPath},
		}})
	})

	root := (&CmdRoot{}).Command()
	complete, ok := root.GetFlagCompletionFunc("project")
	c.Assert(ok, check.Equals, true)
	cmd, _, err := root.Find([]string{"capabilities"})
	c.Assert(err, check.IsNil)
	completions, directive := complete(cmd, nil, "/")
	c.Check(completions, check.DeepEquals, []string{projectPath})
	c.Check(directive, check.Equals, cobra.ShellCompDirectiveDefault)
}

// TestProjectConnections checks that current-project output retains workshop names and sorts capabilities and connections.
func (s *capabilitiesSuite) TestProjectConnections(c *check.C) {
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/projects":
			fmt.Fprintln(w, `{"type":"sync","result":{"id":"project-a","path":"/projects/a"}}`)
		case "GET /v1/capabilities":
			c.Check(r.URL.Query(), check.DeepEquals, url.Values{"project-id": {"project-a"}})
			fmt.Fprintln(w, `{"type":"sync","result":[
				{"name":"z-idle","connections":[]},
				{"name":"github","connections":[
					{"interface":"tunnel","manual":true,"plug":{"project-id":"project-a","workshop":"z-dev","sdk":"app","plug":"api"},"slot":{"capability":"github","sdk":"service","slot":"api"}},
					{"interface":"tunnel","manual":false,"plug":{"project-id":"project-a","workshop":"a-dev","sdk":"app","plug":"api"},"slot":{"capability":"github","sdk":"service","slot":"z-api"}},
					{"interface":"tunnel","manual":true,"plug":{"project-id":"project-a","workshop":"a-dev","sdk":"app","plug":"api"},"slot":{"capability":"github","sdk":"service","slot":"a-api"}},
					{"interface":"ssh-agent","manual":true,"plug":{"capability":"github","sdk":"service","plug":"agent"},"slot":{"project-id":"project-a","workshop":"dev","sdk":"app","slot":"agent"}}
				]},
				{"name":"a-idle","connections":[]}
			]}`)
		default:
			c.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	cmd := (&CmdRoot{cwd: c.MkDir()}).Command()
	cmd.SetArgs([]string{"capabilities"})
	c.Assert(cmd.Execute(), check.IsNil)
	c.Check(capabilityTableRows(s.Stdout()), check.DeepEquals, [][]string{
		{"CAPABILITY", "INTERFACE", "PLUG", "SLOT"},
		{"a-idle", "-", "-", "-"},
		{"github", "ssh-agent", "capability/github/service:agent", "dev/app:agent"},
		{"github", "tunnel", "a-dev/app:api", "capability/github/service:a-api"},
		{"github", "tunnel", "a-dev/app:api", "capability/github/service:z-api"},
		{"github", "tunnel", "z-dev/app:api", "capability/github/service:api"},
		{"z-idle", "-", "-", "-"},
	})
	c.Check(s.Stderr(), check.Equals, "")
}

// TestProjectScope checks default project resolution and relative project overrides before the scoped listing.
func (s *capabilitiesSuite) TestProjectScope(c *check.C) {
	var requestedPath string
	var calls []string
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/projects":
			c.Check(DecodedRequestBody(c, r), check.DeepEquals, map[string]any{"path": requestedPath})
			fmt.Fprintln(w, `{"type":"sync","result":{"id":"resolved-project","path":"/projects/resolved"}}`)
		case "GET /v1/capabilities":
			c.Check(r.URL.Query(), check.DeepEquals, url.Values{"project-id": {"resolved-project"}})
			fmt.Fprintln(w, `{"type":"sync","result":[{"name":"idle","connections":[]}]}`)
		default:
			c.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"capabilities"}, "/projects/current/subdir"},
		{[]string{"--project", "../../other", "capabilities"}, "/projects/other"},
		{[]string{"capabilities", "--project", "../../other"}, "/projects/other"},
	} {
		s.ResetStdStreams()
		calls = nil
		requestedPath = tc.path
		cmd := (&CmdRoot{cwd: "/projects/current/subdir"}).Command()
		cmd.SetArgs(tc.args)
		c.Assert(cmd.Execute(), check.IsNil)
		c.Check(capabilityTableRows(s.Stdout()), check.DeepEquals, [][]string{
			{"CAPABILITY", "INTERFACE", "PLUG", "SLOT"},
			{"idle", "-", "-", "-"},
		})
		c.Check(calls, check.DeepEquals, []string{"POST /v1/projects", "GET /v1/capabilities"})
	}
}

// TestWriterError checks that a failed table flush is returned to the caller.
func (s *capabilitiesSuite) TestWriterError(c *check.C) {
	s.RedirectClientToTestServer(func(w http.ResponseWriter, r *http.Request) {
		c.Check(r.Method, check.Equals, "GET")
		c.Check(r.URL.Path, check.Equals, "/v1/capabilities")
		fmt.Fprintln(w, `{"type":"sync","result":[{"name":"idle","connections":[]}]}`)
	})
	reader, writer := io.Pipe()
	c.Assert(reader.Close(), check.IsNil)
	s.AddCleanup(func() { _ = writer.Close() })
	Stdout = writer

	cmd := (&CmdRoot{}).Command()
	cmd.SetArgs([]string{"capabilities", "--global"})
	c.Check(cmd.Execute(), testutil.ErrorIs, io.ErrClosedPipe)
}
