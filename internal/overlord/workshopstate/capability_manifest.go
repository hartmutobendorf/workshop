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
	"context"
	"fmt"
	"slices"

	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/sdk/system"
	"github.com/canonical/workshop/internal/workshop"
)

func capabilityManifest(record workshop.CapabilityState) Manifest {
	return Manifest{File: record.File, Format: record.Format, Image: record.Image, Sdks: record.Sdks}
}

func capabilityUser(ctx context.Context) (string, error) {
	user, ok := ctx.Value(workshop.ContextUser).(string)
	if !ok || user == "" {
		return "", fmt.Errorf("context key user not found")
	}
	return user, nil
}

func capabilityConsumers(project workshop.Project, manifests []Manifest) map[string]bool {
	consumers := make(map[string]bool, len(manifests))
	for _, manifest := range manifests {
		consumer := workshop.CapabilityConsumer{ProjectID: project.ProjectId, Workshop: manifest.File.Name}
		consumers[consumer.Key()] = true
	}
	return consumers
}

func checkCapabilityAgreement(record workshop.CapabilityState, user, name, recipe string, replacing map[string]bool) error {
	if record.User != user || record.Name != name {
		return fmt.Errorf("capability %q is not owned by the authenticated user", name)
	}
	if record.Recipe == recipe {
		return nil
	}
	if len(record.Declared) == 1 {
		for consumer := range record.Declared {
			if replacing[consumer] {
				return nil
			}
		}
	}
	return fmt.Errorf("capability %q declaration conflicts with an existing consumer", name)
}

// withCapabilityManifests resolves each shared identity once through the same
// artifact finder as workshops. project remains the source location; only
// runtimeProjectID changes the destination of project-local SDK revisions.
func (a *artifactFinder) withCapabilityManifests(ctx context.Context, manifests []Manifest, refresh bool) ([]Manifest, error) {
	user, err := capabilityUser(ctx)
	if err != nil {
		return nil, err
	}
	records, err := workshop.CapabilityStates(a.state)
	if err != nil {
		return nil, err
	}
	replacing := capabilityConsumers(a.project, manifests)
	requested := make(map[string]workshop.CapabilityRequirement)
	recipes := make(map[string]string)
	for _, manifest := range manifests {
		for _, requirement := range manifest.File.Capabilities {
			key := workshop.CapabilityKey(user, requirement.Name)
			recipe, err := capabilityRecipe(requirement, a.project)
			if err != nil {
				return nil, err
			}
			if existing, ok := recipes[key]; ok && existing != recipe {
				return nil, fmt.Errorf("capability %q declarations conflict in the requested workshops", requirement.Name)
			}
			if err := workshop.CheckCapabilityConflict(a.state, user, requirement.Name, ""); err != nil {
				return nil, err
			}
			if record, ok := records[key]; ok {
				if err := checkCapabilityAgreement(record, user, requirement.Name, recipe, replacing); err != nil {
					return nil, err
				}
			}
			requested[key], recipes[key] = requirement, recipe
		}
	}

	resolved := make(map[string]workshop.CapabilityState, len(requested))
	keys := make([]string, 0, len(requested))
	for key := range requested {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		requirement := requested[key]
		if record, ok := records[key]; ok && !refresh && record.Recipe == recipes[key] {
			resolved[key] = record
			continue
		}
		file := requirement.RuntimeFile()
		var current *Manifest
		if record, ok := records[key]; ok {
			manifest := capabilityManifest(record)
			current = &manifest
		}
		finder := *a
		finder.runtimeProjectID = workshop.CapabilityProject(user).ProjectId
		manifest, err := finder.resolveCapabilityArtifacts(ctx, file, current)
		if err != nil {
			return nil, fmt.Errorf("cannot resolve capability %q: %w", requirement.Name, err)
		}
		a.sdkVolumes = finder.sdkVolumes
		// Store resolution temporarily unlocks state. Agreement and reservations
		// must still hold before any runtime changes are scheduled.
		updated, err := workshop.CapabilityStates(a.state)
		if err != nil {
			return nil, err
		}
		if err := workshop.CheckCapabilityConflict(a.state, user, requirement.Name, ""); err != nil {
			return nil, err
		}
		if record, ok := updated[key]; ok {
			if err := checkCapabilityAgreement(record, user, requirement.Name, recipes[key], replacing); err != nil {
				return nil, err
			}
		}
		resolved[key] = workshop.CapabilityState{
			User: user, Name: requirement.Name, Origin: a.project, Recipe: recipes[key],
			File: manifest.File, Format: manifest.Format, Image: manifest.Image, Sdks: manifest.Sdks,
		}
	}
	for i := range manifests {
		for _, requirement := range manifests[i].File.Capabilities {
			manifests[i].Capabilities = append(manifests[i].Capabilities, resolved[workshop.CapabilityKey(user, requirement.Name)])
		}
	}
	return manifests, nil
}

func (a *artifactFinder) resolveCapabilityArtifacts(ctx context.Context, file *workshop.File, current *Manifest) (manifest Manifest, err error) {
	store := sdk.StoreService(a.state)
	a.state.Unlock()
	defer a.state.Lock()
	image, err := a.backend.GetBase(ctx, file.Base, workshop.RuntimeLXDContainer)
	if err != nil {
		return Manifest{}, err
	}
	setups, err := a.findStoreSdks(store, ctx, file)
	if err != nil {
		return Manifest{}, err
	}
	systemMeta, err := system.SystemSdkMeta()
	if err != nil {
		return Manifest{}, err
	}
	setups = slices.Insert(setups, 0, systemMeta.Setup)

	// Local revisions use the existing import/cache pipeline under its state
	// lock, but never discover a consuming workshop's sketch SDK.
	a.state.Lock()
	a.sdkVolumes = nil
	local, err := a.findLocalSdks(ctx, current, file)
	a.state.Unlock()
	if err != nil {
		return Manifest{}, err
	}
	return Manifest{File: file, Format: a.backend.FormatRevision(), Image: image, Sdks: ordered(sdkInstallOrder(file), setups, local)}, nil
}

func (w *WorkshopManager) appliedCapabilityManifests(ctx context.Context, project workshop.Project, manifests []Manifest) ([]Manifest, error) {
	user, err := capabilityUser(ctx)
	if err != nil {
		return nil, err
	}
	records, err := workshop.CapabilityStates(w.state)
	if err != nil {
		return nil, err
	}
	for i := range manifests {
		consumer := workshop.CapabilityConsumer{ProjectID: project.ProjectId, Workshop: manifests[i].File.Name}
		for _, requirement := range manifests[i].File.Capabilities {
			record, ok := records[workshop.CapabilityKey(user, requirement.Name)]
			if !ok || record.User != user {
				return nil, fmt.Errorf("capability %q applied instance not found", requirement.Name)
			}
			if _, ok := record.Declared[consumer.Key()]; !ok {
				return nil, fmt.Errorf("capability %q is not declared by workshop %q", requirement.Name, consumer.Workshop)
			}
			manifests[i].Capabilities = append(manifests[i].Capabilities, record)
		}
	}
	return manifests, nil
}
