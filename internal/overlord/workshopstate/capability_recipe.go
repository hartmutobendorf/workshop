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
	"fmt"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/interfaces/builtin"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

// capabilityRecipe applies the runtime's existing interface normalization to
// declared additions before comparing recipes. Resolved artifact endpoints and
// revisions are deliberately absent: an SDK update is not a recipe conflict.
func capabilityRecipe(requirement workshop.CapabilityRequirement, origin workshop.Project) (string, error) {
	normalized := requirement
	normalized.Sdks = slices.Clone(requirement.Sdks)
	for i, record := range requirement.Sdks {
		plugs := make(map[string]any, len(record.Plugs))
		for name, plug := range record.Plugs {
			if plug.Bind == nil {
				plugs[name] = plug.Plug
			}
		}
		if len(plugs) == 0 && len(record.Slots) == 0 {
			continue
		}

		metadata := struct {
			Name string   `yaml:"name"`
			Type sdk.Type `yaml:"type"`
		}{Name: record.Name, Type: sdk.Regular}
		if sdk.IsSystem(record.Name) {
			metadata.Type = sdk.System
		}
		data, err := yaml.Marshal(metadata)
		if err != nil {
			return "", fmt.Errorf("cannot normalize capability %q SDK %q additions: %w", requirement.Name, record.Name, err)
		}
		info, err := sdk.ReadSdkInfo(data, origin.ProjectId, requirement.Name,
			[]sdk.Additions{{Plugs: plugs, Slots: record.Slots}},
			func(info *sdk.Info) error { return builtin.Sanitize(info, workshop.RuntimeLXDContainer) })
		if err != nil {
			return "", fmt.Errorf("cannot normalize capability %q SDK %q additions: %w", requirement.Name, record.Name, err)
		}

		// Preserve bindings and any runtime-incompatible additions pruned by
		// Sanitize, rather than silently deleting parts of the declaration.
		normalized.Sdks[i].Plugs = maps.Clone(record.Plugs)
		for name, plug := range info.Plugs {
			normalized.Sdks[i].Plugs[name] = workshop.PlugOrBind{
				Plug: capabilityRecipeEndpoint(plug.Interface, plug.Label, plug.Attrs),
			}
		}
		normalized.Sdks[i].Slots = maps.Clone(record.Slots)
		for name, slot := range info.Slots {
			normalized.Sdks[i].Slots[name] = capabilityRecipeEndpoint(slot.Interface, slot.Label, slot.Attrs)
		}
	}
	return normalized.CanonicalRecipe(origin)
}

func capabilityRecipeEndpoint(iface, label string, attrs map[string]any) map[string]any {
	if attrs == nil {
		attrs = make(map[string]any, 1)
	}
	attrs["interface"] = iface
	if label != "" {
		attrs["label"] = label
	}
	return attrs
}
