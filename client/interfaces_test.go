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
	"testing"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/client"
)

// FuzzRemount checks that accepted endpoint references preserve their spelling.
func FuzzRemount(f *testing.F) {
	testcases := []string{"albert/go:plug", "albert-test/go-sdk:plug7", "albert-test/go-sdk_:a-plug", "work_shop/go-sdk_:a-plug", "capability/github-readonly/github:api"}
	for _, tc := range testcases {
		f.Add(tc)
	}

	f.Fuzz(func(t *testing.T, a string) {
		ref, err := client.ParseShortPlugRef(a)
		if err == nil {
			if ref.String() != a {
				t.Errorf("plug %s cannot be reverted to a PlugRef after parsing", a)
			}
		}
	})
}

type endpointSuite struct{}

var _ = check.Suite(endpointSuite{})

// TestCapabilityEndpointReferences checks that capabilities retain explicit
// identity through parsing and formatting, including SDK-only slot selection.
func (endpointSuite) TestCapabilityEndpointReferences(c *check.C) {
	plug, err := client.ParseShortPlugRef("capability/github-readonly/github:api")
	c.Assert(err, check.IsNil)
	c.Check(*plug, check.DeepEquals, client.PlugRef{Capability: "github-readonly", Sdk: "github", Name: "api"})
	c.Check(plug.String(), check.Equals, "capability/github-readonly/github:api")
	slot, err := client.ParseShortSlotRef("capability/github-readonly/system:github-key")
	c.Assert(err, check.IsNil)
	c.Check(*slot, check.DeepEquals, client.SlotRef{Capability: "github-readonly", Sdk: "system", Name: "github-key"})
	c.Check(slot.String(), check.Equals, "capability/github-readonly/system:github-key")
	sk, err := client.ParseSlotSdkRef("capability/github-readonly/github")
	c.Assert(err, check.IsNil)
	c.Check(*sk, check.DeepEquals, client.SlotRef{Capability: "github-readonly", Sdk: "github"})
}

// TestCapabilityEndpointRejectsAmbiguousIdentity checks that a missing name,
// SDK or endpoint cannot silently select an ordinary workshop.
func (endpointSuite) TestCapabilityEndpointRejectsAmbiguousIdentity(c *check.C) {
	for _, value := range []string{"capability//github:api", "capability/github/:api", "capability/github/github:", "capability/github/github:api:other", "capability/alice/github/github:api"} {
		_, err := client.ParseShortPlugRef(value)
		c.Check(err, check.NotNil, check.Commentf("endpoint %q", value))
	}
}
