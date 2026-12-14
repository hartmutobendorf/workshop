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

package workshop

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/metautil"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/yamlutil"
)

// CapabilityRequirement declares one named, user-owned service container.
// Its SDKs and local connections do not inherit the consumer's configuration.
type CapabilityRequirement struct {
	Name        string       `yaml:"name"`
	Base        string       `yaml:"base"`
	Sdks        []SdkRecord  `yaml:"sdks"`
	Connections []Connection `yaml:"connections,omitempty"`
}

// UnmarshalYAML rejects fields belonging to a consuming workshop or a nested capability.
func (c *CapabilityRequirement) UnmarshalYAML(value *yaml.Node) error {
	type requirement CapabilityRequirement
	err := yamlutil.UnmarshalStrict((*requirement)(c), value)
	context := "workshop definition YAML: capability"
	if c.Name != "" {
		context = fmt.Sprintf("capability %q", c.Name)
	}
	return yamlutil.AttachContext(context, err)
}

// RuntimeFile returns the capability's container definition. The existing
// runtime pipeline supplies the implicit system SDK, without consumer actions,
// resource settings, other SDKs, or recursive requirements.
func (c CapabilityRequirement) RuntimeFile() *File {
	return &File{
		Name:        c.Name,
		Base:        c.Base,
		Runtime:     RuntimeLXDContainer,
		Sdks:        c.Sdks,
		Connections: c.Connections,
	}
}

// CanonicalRecipe describes the agreed declaration, not a resolved SDK revision
// or a secret value. Defaults, map order, system SDK placement, and connection
// order are normalized, but regular SDK setup order remains significant.
// Project-local SDKs retain their absolute originating source location.
// Interface-specific endpoint attributes must first be normalized with the
// runtime's sanitizer before comparing these structural recipes.
func (c CapabilityRequirement) CanonicalRecipe(origin Project) (string, error) {
	if err := c.validate(); err != nil {
		return "", fmt.Errorf("capability %q: %w", c.Name, err)
	}

	type sdkRecipe struct {
		Name    string         `json:"name"`
		Source  sdk.Source     `json:"source"`
		Channel string         `json:"channel,omitempty"`
		Origin  string         `json:"origin,omitempty"`
		Plugs   map[string]any `json:"plugs,omitempty"`
		Slots   map[string]any `json:"slots,omitempty"`
	}
	recipe := struct {
		Base        string      `json:"base"`
		Sdks        []sdkRecipe `json:"sdks"`
		Connections []string    `json:"connections,omitempty"`
	}{Base: c.Base, Sdks: make([]sdkRecipe, 0, len(c.Sdks))}

	for _, record := range c.Sdks {
		r := sdkRecipe{Name: record.Name, Source: record.Source}
		if sdk.IsSystem(record.Name) {
			r.Source = sdk.SystemSource
			if len(record.Plugs) == 0 && len(record.Slots) == 0 {
				continue
			}
		}
		if r.Source == sdk.StoreSource {
			channel := cmp.Or(record.Channel, "latest/stable")
			parsed, err := sdk.ParseChannel(channel)
			if err != nil {
				return "", fmt.Errorf("capability %q: %q SDK: %w", c.Name, record.Name, err)
			}
			r.Channel = parsed.Full().String()
		}
		if r.Source == sdk.ProjectSource {
			if !filepath.IsAbs(origin.Path) {
				return "", fmt.Errorf("capability %q: project-local SDK %q requires an absolute project path", c.Name, record.Name)
			}
			r.Origin = ProjectSdkPath(filepath.Clean(origin.Path), record.Name)
		}

		if len(record.Plugs) > 0 {
			r.Plugs = make(map[string]any, len(record.Plugs))
		}
		for _, name := range slices.Sorted(maps.Keys(record.Plugs)) {
			plug := record.Plugs[name]
			if plug.Bind != nil {
				r.Plugs[name] = map[string]any{"bind": plug.Bind.String()}
				continue
			}
			endpoint, err := canonicalCapabilityEndpoint(name, plug.Plug, false)
			if err != nil {
				return "", fmt.Errorf("capability %q: %q SDK plug %q: %w", c.Name, record.Name, name, err)
			}
			r.Plugs[name] = endpoint
		}
		if len(record.Slots) > 0 {
			r.Slots = make(map[string]any, len(record.Slots))
		}
		for _, name := range slices.Sorted(maps.Keys(record.Slots)) {
			endpoint, err := canonicalCapabilityEndpoint(name, record.Slots[name], true)
			if err != nil {
				return "", fmt.Errorf("capability %q: %q SDK slot %q: %w", c.Name, record.Name, name, err)
			}
			r.Slots[name] = endpoint
		}
		recipe.Sdks = append(recipe.Sdks, r)
	}
	systemIndex := slices.IndexFunc(recipe.Sdks, func(r sdkRecipe) bool { return sdk.IsSystem(r.Name) })
	if systemIndex > 0 {
		system := recipe.Sdks[systemIndex]
		copy(recipe.Sdks[1:systemIndex+1], recipe.Sdks[:systemIndex])
		recipe.Sdks[0] = system
	}

	if len(c.Connections) > 0 {
		recipe.Connections = make([]string, 0, len(c.Connections))
		for _, conn := range c.Connections {
			recipe.Connections = append(recipe.Connections, conn.PlugRef.String()+" "+conn.SlotRef.String())
		}
		slices.Sort(recipe.Connections)
		recipe.Connections = slices.Compact(recipe.Connections)
	}
	encoded, err := json.Marshal(recipe)
	if err != nil {
		return "", fmt.Errorf("cannot describe capability %q recipe: %w", c.Name, err)
	}
	return string(encoded), nil
}

func canonicalCapabilityEndpoint(name string, value any, slot bool) (map[string]any, error) {
	var endpoint map[string]any
	switch data := value.(type) {
	case nil:
		endpoint = map[string]any{"interface": name}
	case string:
		endpoint = map[string]any{"interface": data}
	case map[string]any:
		normalized, err := metautil.NormalizeValue(data)
		if err != nil {
			return nil, err
		}
		endpoint = normalized.(map[string]any)
		if _, ok := endpoint["interface"]; !ok {
			endpoint["interface"] = name
		}
	default:
		return nil, fmt.Errorf("malformed endpoint definition (found %T)", value)
	}
	for _, key := range slices.Sorted(maps.Keys(endpoint)) {
		if key == "" {
			return nil, fmt.Errorf("empty attribute key")
		}
		if strings.HasPrefix(key, "$") {
			return nil, fmt.Errorf("reserved attribute %q", key)
		}
	}
	if label, ok := endpoint["label"]; ok {
		if _, ok := label.(string); !ok {
			return nil, fmt.Errorf("label is not a string")
		}
	}
	iface, ok := endpoint["interface"].(string)
	if !ok {
		return nil, fmt.Errorf("interface name is not a string")
	}
	if err := sdk.ValidateInterfaceName(iface); err != nil {
		return nil, err
	}
	if endpoint["label"] == "" {
		delete(endpoint, "label")
	}
	if slot && iface == "secret" {
		if _, ok := endpoint["provider"]; !ok {
			endpoint["provider"] = "keyring"
		}
		if _, ok := endpoint["collection"]; !ok {
			endpoint["collection"] = "default"
		}
	}
	return endpoint, nil
}

func validateCapabilities(requirements []CapabilityRequirement) error {
	seen := make(map[string]bool, len(requirements))
	for _, requirement := range requirements {
		if seen[requirement.Name] {
			return fmt.Errorf("capability %q must only be included once", requirement.Name)
		}
		seen[requirement.Name] = true
		if err := requirement.validate(); err != nil {
			return fmt.Errorf("capability %q: %w", requirement.Name, err)
		}
	}
	return nil
}

func validateCapabilityName(name string) error {
	if !workshopName.MatchString(name) {
		return fmt.Errorf("a capability's name must: (1) start with a letter, (2) only include digits, lowercase letters, and hyphens joining them")
	}
	if len(name) > MAX_WORKSHOP_NAME_LENGTH {
		return fmt.Errorf("capability name %q too long", name)
	}
	return nil
}

func (c CapabilityRequirement) validate() error {
	if err := validateCapabilityName(c.Name); err != nil {
		return err
	}
	if c.Base == "" {
		return fmt.Errorf("an explicit base is required")
	}
	if !slices.Contains(SupportedBases, c.Base) {
		return fmt.Errorf("base %q not supported", c.Base)
	}
	if err := validateSdks(c.Sdks); err != nil {
		return err
	}

	regular := false
	for _, record := range c.Sdks {
		if sdk.IsSketch(record.Name) || record.Source == sdk.SketchSource {
			return fmt.Errorf("the sketch SDK is not supported in capabilities")
		}
		if sdk.IsSystem(record.Name) {
			if record.Source != sdk.StoreSource && record.Source != sdk.SystemSource {
				return fmt.Errorf("the system SDK cannot use source %d", record.Source)
			}
		} else {
			regular = true
			if record.Source != sdk.StoreSource && record.Source != sdk.TrySource && record.Source != sdk.ProjectSource {
				return fmt.Errorf("%q SDK has invalid capability source %d", record.Name, record.Source)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(record.Plugs)) {
			if err := sdk.ValidatePlugName(name); err != nil {
				return fmt.Errorf("%q SDK: %w: %q", record.Name, err, name)
			}
			plug := record.Plugs[name]
			if plug.Bind != nil {
				if plug.Plug != nil {
					return fmt.Errorf("plug is bound to %q and must not define other attributes", plug.Bind.String())
				}
				if sdk.IsSketch(plug.Bind.Sdk) {
					return fmt.Errorf("the sketch SDK is not supported in capabilities")
				}
			} else if _, err := canonicalCapabilityEndpoint(name, plug.Plug, false); err != nil {
				return fmt.Errorf("%q SDK plug %q: %w", record.Name, name, err)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(record.Slots)) {
			if err := sdk.ValidateSlotName(name); err != nil {
				return fmt.Errorf("%q SDK: %w: %q", record.Name, err, name)
			}
			if _, err := canonicalCapabilityEndpoint(name, record.Slots[name], true); err != nil {
				return fmt.Errorf("%q SDK slot %q: %w", record.Name, name, err)
			}
		}
	}
	if !regular {
		return fmt.Errorf("at least one regular SDK is required")
	}
	if err := validateBinding(c.Sdks); err != nil {
		return err
	}
	for _, conn := range c.Connections {
		if conn.PlugRef.Capability != "" || conn.SlotRef.Capability != "" {
			return fmt.Errorf("capability-local connections cannot reference a capability")
		}
		if sdk.IsSketch(conn.PlugRef.Sdk) || sdk.IsSketch(conn.SlotRef.Sdk) {
			return fmt.Errorf("the sketch SDK is not supported in capabilities")
		}
		if err := sdk.ValidatePlugName(conn.PlugRef.Name); err != nil {
			return fmt.Errorf("%w: %q", err, conn.PlugRef.Name)
		}
		if err := sdk.ValidateSlotName(conn.SlotRef.Name); err != nil {
			return fmt.Errorf("%w: %q", err, conn.SlotRef.Name)
		}
	}
	return validateConnections(c.RuntimeFile())
}
