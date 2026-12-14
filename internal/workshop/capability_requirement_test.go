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

package workshop_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/check.v1"
	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

type capabilityRequirementSuite struct{}

var _ = check.Suite(capabilityRequirementSuite{})

func serviceCapabilityDefinition() *workshop.File {
	return &workshop.File{
		Name: "dev",
		Base: "ubuntu@24.04",
		Sdks: []workshop.SdkRecord{{
			Name:    "go",
			Channel: "latest/stable",
			Plugs: map[string]workshop.PlugOrBind{
				"github": {Plug: map[string]any{"interface": "tunnel", "endpoint": "localhost:9080"}},
			},
		}},
		Capabilities: []workshop.CapabilityRequirement{serviceCapabilityRequirement()},
		Connections: []workshop.Connection{{
			PlugRef: workshop.PlugRef{Sdk: "go", Name: "github"},
			SlotRef: workshop.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"},
		}},
	}
}

func serviceCapabilityRequirement() workshop.CapabilityRequirement {
	return workshop.CapabilityRequirement{
		Name: "github-readonly",
		Base: "ubuntu@24.04",
		Sdks: []workshop.SdkRecord{
			{
				Name:  "github-service",
				Plugs: map[string]workshop.PlugOrBind{"token": {Plug: "secret"}},
				Slots: map[string]any{
					"api":    map[string]any{"interface": "tunnel", "endpoint": "localhost:8080"},
					"tunnel": nil,
				},
			},
			{
				Name:   "system",
				Source: sdk.SystemSource,
				Slots: map[string]any{
					"github-token": map[string]any{
						"interface":  "secret",
						"attributes": map[string]any{"service": "workshop-github", "account": "readonly"},
					},
				},
			},
		},
		Connections: []workshop.Connection{{
			PlugRef: workshop.PlugRef{Sdk: "github-service", Name: "token"},
			SlotRef: workshop.SlotRef{Sdk: "system", Name: "github-token"},
		}},
	}
}

// TestCanonicalRecipeDeclarationChanges checks that source, tracking, base,
// endpoints, and secret lookup changes cannot silently reuse an agreed recipe.
func (capabilityRequirementSuite) TestCanonicalRecipeDeclarationChanges(c *check.C) {
	original := serviceCapabilityRequirement()
	want, err := original.CanonicalRecipe(workshop.Project{})
	c.Assert(err, check.IsNil)

	tests := []struct {
		name   string
		change func(*workshop.CapabilityRequirement)
	}{
		{"base", func(r *workshop.CapabilityRequirement) { r.Base = "ubuntu@22.04" }},
		{"source", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Source = sdk.TrySource }},
		{"tracking", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Channel = "latest/edge" }},
		{"endpoint", func(r *workshop.CapabilityRequirement) {
			r.Sdks[0].Slots["api"].(map[string]any)["endpoint"] = "localhost:8081"
		}},
		{"secret attributes", func(r *workshop.CapabilityRequirement) {
			r.Sdks[1].Slots["github-token"].(map[string]any)["attributes"] = map[string]any{"service": "workshop-github", "account": "admin"}
		}},
		{"secret collection", func(r *workshop.CapabilityRequirement) {
			r.Sdks[1].Slots["github-token"].(map[string]any)["collection"] = "work"
		}},
		{"local connection", func(r *workshop.CapabilityRequirement) { r.Connections = nil }},
	}
	for _, test := range tests {
		requirement := serviceCapabilityRequirement()
		test.change(&requirement)
		got, err := requirement.CanonicalRecipe(workshop.Project{})
		c.Assert(err, check.IsNil, check.Commentf("%s", test.name))
		c.Check(got, check.Not(check.Equals), want, check.Commentf("%s", test.name))
	}
}

// TestCanonicalRecipeDoesNotMutateDeclaration checks that comparing recipes
// does not rewrite a caller's selectors or endpoint shorthand.
func (capabilityRequirementSuite) TestCanonicalRecipeDoesNotMutateDeclaration(c *check.C) {
	requirement := serviceCapabilityRequirement()
	before, err := yaml.Marshal(requirement)
	c.Assert(err, check.IsNil)
	_, err = requirement.CanonicalRecipe(workshop.Project{})
	c.Assert(err, check.IsNil)
	after, err := yaml.Marshal(requirement)
	c.Assert(err, check.IsNil)
	c.Check(string(after), check.Equals, string(before))
}

// TestCanonicalRecipeEquivalentDefaults checks map and connection order,
// endpoint shorthand, channel defaults, ignored local channels, and system placement.
func (capabilityRequirementSuite) TestCanonicalRecipeEquivalentDefaults(c *check.C) {
	first := serviceCapabilityRequirement()
	first.Sdks[0].Channel = "stable"
	first.Sdks[0].Plugs["cache"] = workshop.PlugOrBind{Plug: "tunnel"}
	first.Sdks = append(first.Sdks, workshop.SdkRecord{
		Name: "helper", Source: sdk.TrySource, Channel: "edge", Slots: map[string]any{"cache": "tunnel"},
	})
	first.Connections = append(first.Connections, workshop.Connection{
		PlugRef: workshop.PlugRef{Sdk: "github-service", Name: "cache"},
		SlotRef: workshop.SlotRef{Sdk: "helper", Name: "cache"},
	})

	second := serviceCapabilityRequirement()
	second.Sdks[0].Channel = "latest"
	second.Sdks[0].Plugs["cache"] = workshop.PlugOrBind{Plug: map[string]any{"interface": "tunnel", "label": ""}}
	second.Sdks[0].Slots["tunnel"] = map[string]any{"interface": "tunnel"}
	second.Sdks[1].Source = sdk.StoreSource
	second.Sdks[1].Slots["github-token"] = map[string]any{
		"attributes": map[string]any{"account": "readonly", "service": "workshop-github"},
		"collection": "default",
		"provider":   "keyring",
		"interface":  "secret",
	}
	second.Sdks = append([]workshop.SdkRecord{second.Sdks[1], second.Sdks[0]}, workshop.SdkRecord{
		Name: "helper", Source: sdk.TrySource, Channel: "latest/stable", Slots: map[string]any{"cache": map[string]any{"interface": "tunnel"}},
	})
	second.Connections = append([]workshop.Connection{first.Connections[1]}, second.Connections...)
	second.Connections = append(second.Connections, second.Connections[0])

	one, err := first.CanonicalRecipe(workshop.Project{Path: "/projects/a", ProjectId: "12345678"})
	c.Assert(err, check.IsNil)
	two, err := second.CanonicalRecipe(workshop.Project{Path: "/projects/b", ProjectId: "87654321"})
	c.Assert(err, check.IsNil)
	c.Check(two, check.Equals, one)
}

// TestCanonicalRecipeImplicitSystem checks that a redundant system entry does
// not prevent reuse of a capability whose system SDK is already implicit.
func (capabilityRequirementSuite) TestCanonicalRecipeImplicitSystem(c *check.C) {
	first := workshop.CapabilityRequirement{
		Name: "service", Base: "ubuntu@24.04", Sdks: []workshop.SdkRecord{{Name: "service"}},
	}
	second := workshop.CapabilityRequirement{
		Name: "service", Base: "ubuntu@24.04", Sdks: []workshop.SdkRecord{
			{Name: "system", Source: sdk.SystemSource, Channel: "candidate"}, {Name: "service", Channel: "latest/stable"},
		},
	}
	one, err := first.CanonicalRecipe(workshop.Project{})
	c.Assert(err, check.IsNil)
	two, err := second.CanonicalRecipe(workshop.Project{})
	c.Assert(err, check.IsNil)
	c.Check(two, check.Equals, one)
}

// TestCanonicalRecipeLocalOrigin checks that identical relative project SDK
// names do not merge sources from different absolute project locations.
func (capabilityRequirementSuite) TestCanonicalRecipeLocalOrigin(c *check.C) {
	requirement := serviceCapabilityRequirement()
	requirement.Sdks[0].Source = sdk.ProjectSource
	root := c.MkDir()
	one, err := requirement.CanonicalRecipe(workshop.Project{Path: filepath.Join(root, "a"), ProjectId: "12345678"})
	c.Assert(err, check.IsNil)
	equivalent, err := requirement.CanonicalRecipe(workshop.Project{Path: root + "/a/../a", ProjectId: "87654321"})
	c.Assert(err, check.IsNil)
	other, err := requirement.CanonicalRecipe(workshop.Project{Path: filepath.Join(root, "b"), ProjectId: "12345678"})
	c.Assert(err, check.IsNil)
	c.Check(equivalent, check.Equals, one)
	c.Check(other, check.Not(check.Equals), one)
}

// TestCanonicalRecipePreservesSdkOrder checks that sequential SDK setup order
// remains part of the shared recipe rather than depending on the first creator.
func (capabilityRequirementSuite) TestCanonicalRecipePreservesSdkOrder(c *check.C) {
	first := serviceCapabilityRequirement()
	first.Sdks = append(first.Sdks, workshop.SdkRecord{Name: "helper", Source: sdk.TrySource})
	second := serviceCapabilityRequirement()
	second.Sdks = append([]workshop.SdkRecord{{Name: "helper", Source: sdk.TrySource}}, second.Sdks...)
	one, err := first.CanonicalRecipe(workshop.Project{})
	c.Assert(err, check.IsNil)
	two, err := second.CanonicalRecipe(workshop.Project{})
	c.Assert(err, check.IsNil)
	c.Check(two, check.Not(check.Equals), one)
}

// TestCanonicalRecipeRejectsRelativeLocalOrigin checks that a daemon's current
// directory cannot accidentally become the identity of a project-local source.
func (capabilityRequirementSuite) TestCanonicalRecipeRejectsRelativeLocalOrigin(c *check.C) {
	requirement := serviceCapabilityRequirement()
	requirement.Sdks[0].Source = sdk.ProjectSource
	for _, path := range []string{"", "relative/project"} {
		_, err := requirement.CanonicalRecipe(workshop.Project{Path: path, ProjectId: "12345678"})
		c.Check(err, check.ErrorMatches, `capability "github-readonly": project-local SDK "github-service" requires an absolute project path`)
	}
}

// TestConnectionsCapabilityIdentity checks both supported reference directions
// and prevents a same-named local SDK's bound plug from shadowing a capability plug.
func (capabilityRequirementSuite) TestConnectionsCapabilityIdentity(c *check.C) {
	file := serviceCapabilityDefinition()
	c.Check(workshop.ValidateFile(file), check.IsNil)
	file.Sdks = append(file.Sdks, workshop.SdkRecord{
		Name: "github-service",
		Plugs: map[string]workshop.PlugOrBind{
			"client": {Bind: &workshop.PlugRef{Sdk: "go", Name: "github"}},
		},
	})
	file.Sdks[0].Slots = map[string]any{"api": map[string]any{"interface": "tunnel", "endpoint": "localhost:8082"}}
	file.Capabilities[0].Sdks[0].Plugs["client"] = workshop.PlugOrBind{Plug: map[string]any{"interface": "tunnel", "endpoint": "localhost:9082"}}
	file.Connections = []workshop.Connection{{
		PlugRef: workshop.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "client"},
		SlotRef: workshop.SlotRef{Sdk: "go", Name: "api"},
	}}
	c.Check(workshop.ValidateFile(file), check.IsNil)
}

// TestConnectionsRejectForeignEndpoints checks that endpoint qualification
// does not authorize undeclared capabilities, SDKs, sketches, or cap-to-cap links.
func (capabilityRequirementSuite) TestConnectionsRejectForeignEndpoints(c *check.C) {
	tests := []struct {
		name string
		conn workshop.Connection
		err  string
	}{
		{"undeclared", workshop.Connection{
			PlugRef: workshop.PlugRef{Sdk: "go", Name: "github"},
			SlotRef: workshop.SlotRef{Capability: "other", Sdk: "github-service", Name: "api"},
		}, `cannot connect plug "go:github" to slot "capability/other/github-service:api": workshop "dev" has no capability named "other"`},
		{"unknown SDK", workshop.Connection{
			PlugRef: workshop.PlugRef{Sdk: "go", Name: "github"},
			SlotRef: workshop.SlotRef{Capability: "github-readonly", Sdk: "other", Name: "api"},
		}, `cannot connect plug "go:github" to slot "capability/github-readonly/other:api": capability "github-readonly" has no SDK named "other"`},
		{"implicit sketch", workshop.Connection{
			PlugRef: workshop.PlugRef{Sdk: "go", Name: "github"},
			SlotRef: workshop.SlotRef{Capability: "github-readonly", Sdk: "sketch", Name: "api"},
		}, `cannot connect plug "go:github" to slot "capability/github-readonly/sketch:api": capability "github-readonly" has no SDK named "sketch"`},
		{"capability only", workshop.Connection{
			PlugRef: workshop.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "token"},
			SlotRef: workshop.SlotRef{Capability: "github-readonly", Sdk: "system", Name: "github-token"},
		}, `cannot connect plug "capability/github-readonly/github-service:token" to slot "capability/github-readonly/system:github-token": capability connections must include the consuming workshop`},
	}
	for _, test := range tests {
		file := serviceCapabilityDefinition()
		file.Connections = []workshop.Connection{test.conn}
		c.Check(workshop.ValidateFile(file), check.ErrorMatches, regexp.QuoteMeta(test.err), check.Commentf("%s", test.name))
	}
}

// TestConnectionsRejectsBoundCapabilityPlug checks that bound plugs remain
// unconnectable when addressed through a capability-qualified endpoint.
func (capabilityRequirementSuite) TestConnectionsRejectsBoundCapabilityPlug(c *check.C) {
	file := serviceCapabilityDefinition()
	file.Capabilities[0].Sdks[0].Plugs["client"] = workshop.PlugOrBind{Bind: &workshop.PlugRef{Sdk: "helper", Name: "client"}}
	file.Capabilities[0].Sdks = append(file.Capabilities[0].Sdks, workshop.SdkRecord{
		Name: "helper", Plugs: map[string]workshop.PlugOrBind{"client": {Plug: "tunnel"}},
	})
	file.Sdks[0].Slots = map[string]any{"api": "tunnel"}
	file.Connections = []workshop.Connection{{
		PlugRef: workshop.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "client"},
		SlotRef: workshop.SlotRef{Sdk: "go", Name: "api"},
	}}
	c.Check(workshop.ValidateFile(file), check.ErrorMatches, `cannot connect plug "capability/github-readonly/github-service:client" to slot "go:api": plug is bound`)
}

// TestDeclarationBindingsStayLocal checks both consumer and capability bind
// declarations cannot turn a cross-container connection into a plug binding.
func (capabilityRequirementSuite) TestDeclarationBindingsStayLocal(c *check.C) {
	consumer := serviceCapabilityDefinition()
	consumer.Sdks[0].Plugs["github"] = workshop.PlugOrBind{
		Bind: &workshop.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "client"},
	}
	c.Check(workshop.ValidateFile(consumer), check.ErrorMatches, `cannot bind plug "capability/github-readonly/github-service:client" across capability runtimes`)

	capability := serviceCapabilityDefinition()
	capability.Capabilities[0].Sdks[0].Plugs["token"] = workshop.PlugOrBind{
		Bind: &workshop.PlugRef{Capability: "other", Sdk: "service", Name: "token"},
	}
	c.Check(workshop.ValidateFile(capability), check.ErrorMatches, `capability "github-readonly": cannot bind plug "capability/other/service:token" across capability runtimes`)
}

// TestDeclarationDuplicateNames checks that one applied definition cannot
// count the same user-wide capability more than once, even with a new recipe.
func (capabilityRequirementSuite) TestDeclarationDuplicateNames(c *check.C) {
	file := serviceCapabilityDefinition()
	other := serviceCapabilityRequirement()
	other.Base = "ubuntu@22.04"
	file.Capabilities = append(file.Capabilities, other)
	c.Check(workshop.ValidateFile(file), check.ErrorMatches, `capability "github-readonly" must only be included once`)
}

// TestDeclarationInvalid checks invalid capability identities, bases, SDK
// sources, tracking choices, and endpoint declarations are rejected.
func (capabilityRequirementSuite) TestDeclarationInvalid(c *check.C) {
	tests := []struct {
		name   string
		change func(*workshop.CapabilityRequirement)
		err    string
	}{
		{"blank name", func(r *workshop.CapabilityRequirement) { r.Name = "" }, `capability "": a capability's name must: (1) start with a letter, (2) only include digits, lowercase letters, and hyphens joining them`},
		{"uppercase name", func(r *workshop.CapabilityRequirement) { r.Name = "GitHub" }, `capability "GitHub": a capability's name must: (1) start with a letter, (2) only include digits, lowercase letters, and hyphens joining them`},
		{"long name", func(r *workshop.CapabilityRequirement) { r.Name = strings.Repeat("a", 41) }, fmt.Sprintf(`capability %q: capability name %q too long`, strings.Repeat("a", 41), strings.Repeat("a", 41))},
		{"missing base", func(r *workshop.CapabilityRequirement) { r.Base = "" }, `capability "github-readonly": an explicit base is required`},
		{"invalid base", func(r *workshop.CapabilityRequirement) { r.Base = "debian@12" }, `capability "github-readonly": base "debian@12" not supported`},
		{"no SDK", func(r *workshop.CapabilityRequirement) { r.Sdks = nil }, `capability "github-readonly": at least one regular SDK is required`},
		{"system only", func(r *workshop.CapabilityRequirement) { r.Sdks = r.Sdks[1:] }, `capability "github-readonly": at least one regular SDK is required`},
		{"sketch", func(r *workshop.CapabilityRequirement) {
			r.Sdks[0] = workshop.SdkRecord{Name: "sketch", Source: sdk.SketchSource}
		}, `capability "github-readonly": the sketch SDK is not supported in capabilities`},
		{"duplicate SDK", func(r *workshop.CapabilityRequirement) { r.Sdks = append(r.Sdks, r.Sdks[0]) }, `capability "github-readonly": "github-service" SDK must only be included once`},
		{"reserved SDK", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Name = "agent" }, `capability "github-readonly": "agent" is a reserved SDK name`},
		{"invalid SDK", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Name = "invalid/name" }, `capability "github-readonly": invalid SDK name "invalid/name"`},
		{"invalid source", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Source = sdk.SystemSource }, `capability "github-readonly": "github-service" SDK has invalid capability source 1`},
		{"invalid channel", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Channel = "latest/unknown" }, `capability "github-readonly": "github-service" SDK: invalid risk "unknown" in channel "latest/unknown"`},
		{"invalid plug", func(r *workshop.CapabilityRequirement) {
			r.Sdks[0].Plugs["Invalid"] = workshop.PlugOrBind{Plug: "tunnel"}
		}, `capability "github-readonly": "github-service" SDK: invalid plug name: "Invalid"`},
		{"malformed slot", func(r *workshop.CapabilityRequirement) { r.Sdks[0].Slots["api"] = true }, `capability "github-readonly": "github-service" SDK slot "api": malformed endpoint definition (found bool)`},
	}
	for _, test := range tests {
		file := serviceCapabilityDefinition()
		test.change(&file.Capabilities[0])
		c.Check(workshop.ValidateFile(file), check.ErrorMatches, regexp.QuoteMeta(test.err), check.Commentf("%s", test.name))
	}
}

// TestDeclarationRejectsRecursiveConnections checks local capability
// connections cannot refer back to themselves or select another capability.
func (capabilityRequirementSuite) TestDeclarationRejectsRecursiveConnections(c *check.C) {
	for _, name := range []string{"github-readonly", "other"} {
		file := serviceCapabilityDefinition()
		file.Capabilities[0].Connections[0].PlugRef.Capability = name
		c.Check(workshop.ValidateFile(file), check.ErrorMatches, `capability "github-readonly": capability-local connections cannot reference a capability`)
	}
}

// TestDeclarationRejectsWorkshopFields checks capabilities cannot inherit
// workshop runtime, resources, actions, or recursively nested requirements.
func (capabilityRequirementSuite) TestDeclarationRejectsWorkshopFields(c *check.C) {
	for _, field := range []struct{ name, value string }{
		{"runtime", "lxd-vm"}, {"cpus", "2"}, {"actions", "{}"}, {"capabilities", "[]"},
	} {
		text := "name: dev\nbase: ubuntu@24.04\ncapabilities:\n  - name: github-readonly\n    base: ubuntu@24.04\n    sdks:\n      - name: github-service\n    " + field.name + ": " + field.value + "\n"
		var file workshop.File
		err := yaml.Unmarshal([]byte(text), &file)
		want := fmt.Sprintf(`capability "github-readonly" contains unknown fields: %q at line 8, column %d`, field.name, len(field.name)+7)
		c.Check(err, check.ErrorMatches, regexp.QuoteMeta(want), check.Commentf("%s", field.name))
	}
}

// TestDefinitionExample checks the documented capability configuration is
// accepted and resolves the service SDK only inside the independent requirement.
func (capabilityRequirementSuite) TestDefinitionExample(c *check.C) {
	text, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "workshop-capability.yaml"))
	c.Assert(err, check.IsNil)
	var file workshop.File
	c.Assert(yaml.Unmarshal(text, &file), check.IsNil)
	c.Assert(workshop.ValidateFile(&file), check.IsNil)
	c.Assert(file.Capabilities, check.HasLen, 1)
	c.Assert(file.Sdks, check.HasLen, 1)
	c.Assert(file.Capabilities[0].Sdks, check.HasLen, 2)
	c.Assert(file.Connections, check.HasLen, 1)
	c.Check(file.Sdks[0].Name, check.Equals, "go")
	c.Check(file.Capabilities[0].Sdks[0].Name, check.Equals, "github-service")
	c.Check(file.Capabilities[0].Sdks[0].Source, check.Equals, sdk.TrySource)
	c.Check(file.Connections[0].SlotRef, check.DeepEquals, workshop.SlotRef{
		Capability: "github-readonly", Sdk: "github-service", Name: "api",
	})
}

// TestEndpointReferenceSyntax checks the explicit capability grammar,
// round-tripping, and legacy local system shorthand without stale identity.
func (capabilityRequirementSuite) TestEndpointReferenceSyntax(c *check.C) {
	for _, test := range []struct {
		text string
		want workshop.PlugRef
	}{
		{"capability/github-readonly/github-service:api", workshop.PlugRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"}},
		{"capability/github-readonly/system:github-token", workshop.PlugRef{Capability: "github-readonly", Sdk: "system", Name: "github-token"}},
		{"go:github", workshop.PlugRef{Sdk: "go", Name: "github"}},
		{":mount", workshop.PlugRef{Sdk: "system", Name: "mount"}},
	} {
		ref := workshop.PlugRef{Capability: "stale", Sdk: "stale", Name: "stale"}
		c.Assert(yaml.Unmarshal([]byte(test.text), &ref), check.IsNil)
		c.Check(ref, check.DeepEquals, test.want)
		encoded, err := yaml.Marshal(ref)
		c.Assert(err, check.IsNil)
		var decoded workshop.PlugRef
		c.Assert(yaml.Unmarshal(encoded, &decoded), check.IsNil)
		c.Check(decoded, check.DeepEquals, test.want)
		canonical := test.text
		if test.text == ":mount" {
			canonical = "system:mount"
		}
		c.Check(ref.String(), check.Equals, canonical)
	}
}

// TestEndpointReferenceSyntaxInvalid checks malformed capability identities do
// not fall back to ordinary workshop references, preserving the old local error.
func (capabilityRequirementSuite) TestEndpointReferenceSyntaxInvalid(c *check.C) {
	for _, test := range []struct{ text, err string }{
		{"go", `"go" is not a valid plug or slot reference (use <sdk>:<plug or slot>)`},
		{"capability/shared/:api", `"capability/shared/:api" is not a valid plug or slot reference (use capability/<name>/<sdk>:<plug or slot>)`},
		{"capability/shared/service/extra:api", `"capability/shared/service/extra:api" is not a valid plug or slot reference (use capability/<name>/<sdk>:<plug or slot>)`},
		{"capability/Shared/service:api", `"capability/Shared/service:api" is not a valid plug or slot reference: a capability's name must: (1) start with a letter, (2) only include digits, lowercase letters, and hyphens joining them`},
		{"capability/shared/service:", `"capability/shared/service:" is not a valid plug or slot reference: invalid endpoint name ""`},
		{"capability/shared/try-service:api", `"capability/shared/try-service:api" is not a valid plug or slot reference: "try-service" is a reserved SDK name`},
		{"other/shared/service:api", `"other/shared/service:api" is not a valid plug or slot reference: invalid SDK name "other/shared/service"`},
	} {
		encoded, err := yaml.Marshal(test.text)
		c.Assert(err, check.IsNil)
		var ref workshop.PlugRef
		c.Check(yaml.Unmarshal(encoded, &ref), check.ErrorMatches, regexp.QuoteMeta(test.err), check.Commentf("%s", test.text))
	}
}

// TestImplicitSystemWithoutConsumerSdks checks a capability connection can use
// the consumer's implicit system SDK when no explicit consumer SDKs are installed.
func (capabilityRequirementSuite) TestImplicitSystemWithoutConsumerSdks(c *check.C) {
	file := serviceCapabilityDefinition()
	file.Sdks = nil
	file.Connections[0].PlugRef = workshop.PlugRef{Sdk: "system", Name: "github"}
	c.Check(workshop.ValidateFile(file), check.IsNil)
}

// TestRuntimeFileIsolation checks a capability keeps its own configuration
// instead of inheriting a VM consumer's SDKs, actions, resources, or requirements.
func (capabilityRequirementSuite) TestRuntimeFileIsolation(c *check.C) {
	consumer := serviceCapabilityDefinition()
	consumer.Runtime = workshop.RuntimeLXDVM
	consumer.CPUs, consumer.Memory, consumer.Disk = 8, "16GiB", "40GiB"
	consumer.Actions = map[string]workshop.Action{"test": "go test\n"}
	runtime := consumer.Capabilities[0].RuntimeFile()
	c.Assert(workshop.ValidateFile(runtime), check.IsNil)
	c.Check(runtime.Name, check.Equals, "github-readonly")
	c.Check(runtime.Base, check.Equals, "ubuntu@24.04")
	c.Check(runtime.Runtime, check.Equals, workshop.RuntimeLXDContainer)
	c.Check(runtime.CPUs, check.Equals, 0)
	c.Check(runtime.Memory, check.Equals, "")
	c.Check(runtime.Disk, check.Equals, "")
	c.Check(runtime.Actions, check.HasLen, 0)
	c.Check(runtime.Capabilities, check.HasLen, 0)
	c.Check(slices.ContainsFunc(runtime.Sdks, func(r workshop.SdkRecord) bool { return r.Name == "go" }), check.Equals, false)
	c.Check(runtime.Connections, check.DeepEquals, consumer.Capabilities[0].Connections)
}
