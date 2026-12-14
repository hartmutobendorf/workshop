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

package workshopstate

import (
	"regexp"

	"gopkg.in/check.v1"
	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

type capabilityRecipeSuite struct{}

var _ = check.Suite(capabilityRecipeSuite{})

func capabilityRecipeRequirement() workshop.CapabilityRequirement {
	return workshop.CapabilityRequirement{
		Name: "shared-service",
		Base: "ubuntu@24.04",
		Sdks: []workshop.SdkRecord{
			{
				Name:   "service",
				Source: sdk.TrySource,
				Plugs: map[string]workshop.PlugOrBind{
					"client": {Plug: map[string]any{"interface": "tunnel", "endpoint": 8080}},
					"token":  {Plug: "secret"},
				},
				Slots: map[string]any{
					"api": map[string]any{"interface": "tunnel", "endpoint": 8080},
				},
			},
			{
				Name:   "system",
				Source: sdk.SystemSource,
				Slots: map[string]any{
					"service-token": map[string]any{
						"interface":  "secret",
						"attributes": map[string]any{"service": "workshop-test", "account": "readonly"},
					},
				},
			},
		},
	}
}

func capabilityRecipeWithBindings() workshop.CapabilityRequirement {
	requirement := capabilityRecipeRequirement()
	requirement.Sdks[0].Plugs["bound"] = workshop.PlugOrBind{
		Bind: &workshop.PlugRef{Sdk: "helper", Name: "client"},
	}
	requirement.Sdks = append(requirement.Sdks, workshop.SdkRecord{
		Name:   "helper",
		Source: sdk.ProjectSource,
		Plugs: map[string]workshop.PlugOrBind{
			"client": {Plug: "tunnel"},
			"other":  {Plug: "tunnel"},
		},
	})
	return requirement
}

// TestDefaultsAndProtocolEquivalence checks omitted endpoint attributes and
// explicit loopback/TCP defaults agree on both declared plugs and slots.
func (capabilityRecipeSuite) TestDefaultsAndProtocolEquivalence(c *check.C) {
	baseline := capabilityRecipeRequirement()
	delete(baseline.Sdks[0].Plugs["client"].Plug.(map[string]any), "endpoint")
	delete(baseline.Sdks[0].Slots["api"].(map[string]any), "endpoint")
	want, err := capabilityRecipe(baseline, workshop.Project{})
	c.Assert(err, check.IsNil)

	for _, endpoint := range []any{nil, "", "tcp", "localhost", "localhost/tcp", "127.0.0.1", "127.0.0.1/tcp"} {
		requirement := capabilityRecipeRequirement()
		plug := requirement.Sdks[0].Plugs["client"].Plug.(map[string]any)
		slot := requirement.Sdks[0].Slots["api"].(map[string]any)
		if endpoint == nil {
			delete(plug, "endpoint")
			delete(slot, "endpoint")
		} else {
			plug["endpoint"], slot["endpoint"] = endpoint, endpoint
		}
		got, err := capabilityRecipe(requirement, workshop.Project{})
		c.Assert(err, check.IsNil, check.Commentf("endpoint %v", endpoint))
		c.Check(got, check.Equals, want, check.Commentf("endpoint %v", endpoint))
	}
}

// TestGenuineTunnelChanges checks changed provider or consumer addresses,
// ports, and protocols remain declaration conflicts after normalization.
func (capabilityRecipeSuite) TestGenuineTunnelChanges(c *check.C) {
	want, err := capabilityRecipe(capabilityRecipeRequirement(), workshop.Project{})
	c.Assert(err, check.IsNil)
	for _, test := range []struct {
		name   string
		change func(*workshop.CapabilityRequirement)
	}{
		{"provider port", func(r *workshop.CapabilityRequirement) {
			r.Sdks[0].Slots["api"].(map[string]any)["endpoint"] = 8081
		}},
		{"consumer port", func(r *workshop.CapabilityRequirement) {
			r.Sdks[0].Plugs["client"].Plug.(map[string]any)["endpoint"] = 8081
		}},
		{"protocol", func(r *workshop.CapabilityRequirement) {
			r.Sdks[0].Slots["api"].(map[string]any)["endpoint"] = "localhost:8080/udp"
		}},
		{"address", func(r *workshop.CapabilityRequirement) {
			r.Sdks[0].Slots["api"].(map[string]any)["endpoint"] = "127.0.0.2:8080"
		}},
	} {
		requirement := capabilityRecipeRequirement()
		test.change(&requirement)
		got, err := capabilityRecipe(requirement, workshop.Project{})
		c.Assert(err, check.IsNil, check.Commentf("%s", test.name))
		c.Check(got, check.Not(check.Equals), want, check.Commentf("%s", test.name))
	}
}

// TestInvalidTunnelEndpoint checks a malformed declaration is rejected instead
// of losing an endpoint when the interface sanitizer prunes invalid entries.
func (capabilityRecipeSuite) TestInvalidTunnelEndpoint(c *check.C) {
	requirement := capabilityRecipeRequirement()
	requirement.Sdks[0].Slots["api"].(map[string]any)["endpoint"] = "not-an-address:8080"
	_, err := capabilityRecipe(requirement, workshop.Project{})
	c.Check(err, check.ErrorMatches, regexp.QuoteMeta(`cannot normalize capability "shared-service" SDK "service" additions: "service" SDK has bad slots: api (invalid IP address "not-an-address")`))
}

// TestLoopbackAliasEquivalence checks numeric ports, host aliases, and explicit
// addresses use the same runtime-normalized declaration on both tunnel sides.
func (capabilityRecipeSuite) TestLoopbackAliasEquivalence(c *check.C) {
	for _, family := range []struct {
		canonical string
		endpoints []any
	}{
		{"127.0.0.1:8080/tcp", []any{8080, int64(8080), "8080", "localhost:8080", "localhost:8080/tcp", "127.0.0.1:8080", "127.0.0.1:8080/tcp"}},
		{"[::1]:8080/tcp", []any{"ip6-localhost:8080", "ip6-loopback:8080", "[::1]:8080", "[::1]:8080/tcp"}},
	} {
		baseline := capabilityRecipeRequirement()
		baseline.Sdks[0].Plugs["client"].Plug.(map[string]any)["endpoint"] = family.canonical
		baseline.Sdks[0].Slots["api"].(map[string]any)["endpoint"] = family.canonical
		want, err := capabilityRecipe(baseline, workshop.Project{})
		c.Assert(err, check.IsNil)
		for _, endpoint := range family.endpoints {
			requirement := capabilityRecipeRequirement()
			requirement.Sdks[0].Plugs["client"].Plug.(map[string]any)["endpoint"] = endpoint
			requirement.Sdks[0].Slots["api"].(map[string]any)["endpoint"] = endpoint
			got, err := capabilityRecipe(requirement, workshop.Project{})
			c.Assert(err, check.IsNil, check.Commentf("endpoint %v", endpoint))
			c.Check(got, check.Equals, want, check.Commentf("endpoint %v", endpoint))
		}
	}
}

// TestNormalizationDoesNotMutateDeclaration checks runtime sanitation does not
// replace numeric endpoints or add secret defaults in the applied definition.
func (capabilityRecipeSuite) TestNormalizationDoesNotMutateDeclaration(c *check.C) {
	requirement := capabilityRecipeRequirement()
	before, err := yaml.Marshal(requirement)
	c.Assert(err, check.IsNil)
	_, err = capabilityRecipe(requirement, workshop.Project{})
	c.Assert(err, check.IsNil)
	after, err := yaml.Marshal(requirement)
	c.Assert(err, check.IsNil)
	c.Check(string(after), check.Equals, string(before))
}

// TestPreservesDeclarationRecipeIdentity checks interface normalization does
// not discard source selection, plug bindings, or sequential regular SDK order.
func (capabilityRecipeSuite) TestPreservesDeclarationRecipeIdentity(c *check.C) {
	origin := workshop.Project{Path: "/projects/source", ProjectId: "12345678"}
	want, err := capabilityRecipe(capabilityRecipeWithBindings(), origin)
	c.Assert(err, check.IsNil)
	for _, test := range []struct {
		name   string
		change func(*workshop.CapabilityRequirement)
	}{
		{"source", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Source = sdk.StoreSource }},
		{"binding", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Plugs["bound"].Bind.Name = "other" }},
		{"regular SDK order", func(r *workshop.CapabilityRequirement) { r.Sdks[0], r.Sdks[2] = r.Sdks[2], r.Sdks[0] }},
	} {
		requirement := capabilityRecipeWithBindings()
		test.change(&requirement)
		got, err := capabilityRecipe(requirement, origin)
		c.Assert(err, check.IsNil, check.Commentf("%s", test.name))
		c.Check(got, check.Not(check.Equals), want, check.Commentf("%s", test.name))
	}
}
