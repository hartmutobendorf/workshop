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
	"crypto/subtle"
	"errors"
	"os"

	"github.com/canonical/workshop/internal/fsutil"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

type capabilityRuntimeAuthContextKey struct{}

// WithCapabilityRuntimeAuth carries untrusted runtime authentication material
// for validation. Possession alone is insufficient: resolution also checks the
// authenticated peer's owner and the capability's actual current instance ID.
func WithCapabilityRuntimeAuth(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, capabilityRuntimeAuthContextKey{}, token)
}

func readCapabilityRuntimeToken(fs fsutil.Fs) ([]byte, error) {
	defer fs.Close()
	file, err := fs.Open(workshop.CapabilityRuntimeTokenGuestPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return workshop.ReadCapabilityRuntimeToken(file)
}

func (w *WorkshopManager) resolveCapabilityInstanceID(ctx context.Context, user, instanceID string) (*WorkshopIdentity, bool, error) {
	token, _ := ctx.Value(capabilityRuntimeAuthContextKey{}).(string)
	if token == "" {
		return nil, false, nil
	}
	if len(token) != 43 || user == "" {
		return nil, true, nil
	}
	// Capabilities have container runtimes, not VMs.
	if _, vm := ctx.Value(workshop.ContextVsockCID).(uint32); vm {
		return nil, true, nil
	}
	w.state.Lock()
	records, err := workshop.CapabilityStates(w.state)
	w.state.Unlock()
	if err != nil {
		return nil, true, err
	}
	project := workshop.CapabilityProject(user)
	lookupCtx := context.WithValue(ctx, workshop.ContextUser, user)
	lookupCtx = context.WithValue(lookupCtx, workshop.ContextProjectId, project.ProjectId)
	for key, record := range records {
		if record.User != user || key != workshop.CapabilityKey(user, record.Name) {
			continue
		}
		runtime, err := w.backend.Workshop(lookupCtx, record.Name)
		if errors.Is(err, workshop.ErrWorkshopNotLaunched) {
			continue
		}
		if err != nil {
			return nil, true, err
		}
		if runtime.User != user || runtime.Name != record.Name || runtime.Project.ProjectId != sdk.CapabilityProjectID(user) || runtime.InstanceID != instanceID {
			continue
		}
		fs, err := w.backend.WorkshopFs(lookupCtx, record.Name)
		if err != nil {
			return nil, true, err
		}
		expected, err := readCapabilityRuntimeToken(fs)
		if os.IsNotExist(err) || errors.Is(err, workshop.ErrInvalidCapabilityRuntimeToken) {
			return nil, true, nil
		}
		if err != nil {
			return nil, true, err
		}
		if subtle.ConstantTimeCompare([]byte(token), expected) != 1 {
			return nil, true, nil
		}
		// Replacement can occur while filesystem I/O is in flight. Never
		// approve an old instance ID against a replacement's token.
		current, err := w.backend.Workshop(lookupCtx, record.Name)
		if errors.Is(err, workshop.ErrWorkshopNotLaunched) {
			return nil, true, nil
		}
		if err != nil {
			return nil, true, err
		}
		if current.User != user || current.Name != record.Name || current.Project.ProjectId != project.ProjectId || current.InstanceID != instanceID {
			return nil, true, nil
		}
		return &WorkshopIdentity{User: user, Project: project, Workshop: record.Name}, true, nil
	}
	return nil, true, nil
}
