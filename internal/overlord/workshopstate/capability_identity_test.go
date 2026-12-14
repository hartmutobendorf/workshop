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

package workshopstate_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/fsutil"
	"github.com/canonical/workshop/internal/overlord/workshopstate"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
	"github.com/canonical/workshop/internal/workshop/fakebackend"
)

func (s *managerSuite) capabilityRuntime(c *check.C) (fsutil.Fs, []byte) {
	project := workshop.CapabilityProject("alice")
	fs := fsutil.NewBasePathFs(c.MkDir())
	token := []byte(strings.Repeat("A", 43))
	c.Assert(fs.MkdirAll(filepath.Dir(workshop.CapabilityRuntimeTokenGuestPath), 0o755), check.IsNil)
	c.Assert(fs.AtomicWriteTo(bytes.NewReader(token), workshop.CapabilityRuntimeTokenGuestPath, 0o444), check.IsNil)
	s.backend.Workshops[project.ProjectId] = map[string]*fakebackend.FakeWorkshop{
		"github-readonly": {
			Workshop:           &workshop.Workshop{User: "alice", Project: project, Name: "github-readonly", InstanceID: "cap-instance"},
			WorkshopFilesystem: fs,
		},
	}
	s.state.Lock()
	workshop.SetCapabilityStates(s.state, map[string]workshop.CapabilityState{
		workshop.CapabilityKey("alice", "github-readonly"): {User: "alice", Name: "github-readonly"},
	})
	s.state.Unlock()
	return fs, token
}

// TestCapabilityIdentityRequiresOwnerInstanceAndToken checks that guessing a
// UUID, presenting another owner's token, or pairing a token with a consumer's
// own instance cannot borrow the capability's credential channel.
func (s *managerSuite) TestCapabilityIdentityRequiresOwnerInstanceAndToken(c *check.C) {
	_, token := s.capabilityRuntime(c)
	owner := context.WithValue(context.Background(), workshop.ContextUser, "alice")
	s.addWorkshop(c, owner, "consumer", "consumer-instance")
	for _, test := range []struct{ user, instance, token string }{
		{"alice", "cap-instance", ""},
		{"bob", "cap-instance", string(token)},
		{"alice", "consumer-instance", string(token)},
		{"alice", "cap-instance", strings.Repeat("B", 43)},
	} {
		ctx := context.WithValue(context.Background(), workshop.ContextWorkshopUser, test.user)
		ctx = workshopstate.WithCapabilityRuntimeAuth(ctx, test.token)
		identity, err := s.manager.ResolveWorkshopInstanceID(ctx, test.instance)
		c.Assert(err, check.IsNil)
		c.Check(identity, check.IsNil)
	}
	ctx := context.WithValue(context.Background(), workshop.ContextWorkshopUser, "alice")
	ctx = workshopstate.WithCapabilityRuntimeAuth(ctx, string(token))
	identity, err := s.manager.ResolveWorkshopInstanceID(ctx, "cap-instance")
	c.Assert(err, check.IsNil)
	c.Assert(identity, check.NotNil)
	c.Check(identity.User, check.Equals, "alice")
	c.Check(identity.Project.ProjectId, check.Equals, sdk.CapabilityProjectID("alice"))
	c.Check(identity.Workshop, check.Equals, "github-readonly")
}

// TestCapabilityIdentityRejectsMissingOrMalformedToken checks that invalid
// runtime files never fall back to UUID-only authentication.
func (s *managerSuite) TestCapabilityIdentityRejectsMissingOrMalformedToken(c *check.C) {
	fs, token := s.capabilityRuntime(c)
	ctx := context.WithValue(context.Background(), workshop.ContextWorkshopUser, "alice")
	ctx = workshopstate.WithCapabilityRuntimeAuth(ctx, string(token))
	c.Assert(fs.Remove(workshop.CapabilityRuntimeTokenGuestPath), check.IsNil)
	identity, err := s.manager.ResolveWorkshopInstanceID(ctx, "cap-instance")
	c.Assert(err, check.IsNil)
	c.Check(identity, check.IsNil)
	c.Assert(fs.AtomicWriteTo(strings.NewReader(strings.Repeat("A", 4096)), workshop.CapabilityRuntimeTokenGuestPath, 0o444), check.IsNil)
	identity, err = s.manager.ResolveWorkshopInstanceID(ctx, "cap-instance")
	c.Assert(err, check.IsNil)
	c.Check(identity, check.IsNil)
}

// TestCapabilityIdentityRechecksReplacedInstance checks that filesystem I/O
// racing a replacement cannot approve the old UUID using the new runtime file.
func (s *managerSuite) TestCapabilityIdentityRechecksReplacedInstance(c *check.C) {
	fs, token := s.capabilityRuntime(c)
	restore := s.backend.SetWorkshopFsCallback(func(ctx context.Context, name string) (fsutil.Fs, error) {
		c.Check(ctx.Value(workshop.ContextUser), check.Equals, "alice")
		c.Check(name, check.Equals, "github-readonly")
		s.backend.Workshops[sdk.CapabilityProjectID("alice")][name].InstanceID = "replacement-instance"
		return fs, nil
	})
	defer restore()
	ctx := context.WithValue(context.Background(), workshop.ContextWorkshopUser, "alice")
	ctx = workshopstate.WithCapabilityRuntimeAuth(ctx, string(token))
	identity, err := s.manager.ResolveWorkshopInstanceID(ctx, "cap-instance")
	c.Assert(err, check.IsNil)
	c.Check(identity, check.IsNil)
}
