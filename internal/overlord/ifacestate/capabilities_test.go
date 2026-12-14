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

package ifacestate_test

import (
	"context"
	"crypto/sha3"
	"encoding/hex"

	"gopkg.in/check.v1"
	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/interfaces"
	"github.com/canonical/workshop/internal/overlord/ifacestate"
	"github.com/canonical/workshop/internal/overlord/ifacestate/schema"
	"github.com/canonical/workshop/internal/overlord/state"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/syscheck"
	"github.com/canonical/workshop/internal/workshop"
)

const capabilityConsumerYAML = `name: go
base: ubuntu@24.04
plugs:
  github:
    interface: tunnel
    endpoint: 127.0.0.1:8000/tcp
`

const capabilityProviderYAML = `name: github-service
base: ubuntu@24.04
plugs:
  token:
    interface: secret
slots:
  api:
    interface: tunnel
    endpoint: 127.0.0.1:8080/tcp
`

const capabilitySystemYAML = `name: system
base: ubuntu@24.04
type: system
slots:
  github-token:
    interface: secret
    provider: keyring
    attributes:
      service: github
`

func capabilityMeta(name, text string) sdk.Meta {
	digest := sha3.Sum384([]byte(text))
	source := sdk.StoreSource
	if sdk.IsSystem(name) {
		source = sdk.SystemSource
	}
	return sdk.Meta{Setup: sdk.Setup{
		Name: name, PackageID: sdk.FakePackageID(name), Source: source, Channel: "latest/stable",
		Revision: sdk.R(1), Sha3_384: hex.EncodeToString(digest[:]),
	}, SdkYAML: text}
}

func (s *interfaceHandlersSuite) launchCapability(c *check.C) *workshop.Workshop {
	project := workshop.CapabilityProject(s.user.Username)
	file := &workshop.File{
		Name: "github-readonly", Base: "ubuntu@24.04", Runtime: workshop.RuntimeLXDContainer,
		Sdks: []workshop.SdkRecord{{Name: "system", Source: sdk.SystemSource}, {Name: "github-service", Source: sdk.StoreSource}},
	}
	ctx := context.WithValue(s.ctx, workshop.ContextProjectId, project.ProjectId)
	snapshot := workshop.BaseOnly(sdk.R(1), file.Base, file.Runtime, "fakeimage123")
	c.Assert(s.wsbackend.LaunchOrRebuildWorkshop(ctx, file, snapshot), check.IsNil)
	for _, meta := range []sdk.Meta{capabilityMeta("system", capabilitySystemYAML), capabilityMeta("github-service", capabilityProviderYAML)} {
		s.mockSdk(c, meta)
		c.Assert(s.wsbackend.InstallSdk(ctx, file.Name, meta.Setup), check.IsNil)
		c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, meta.SdkYAML, project.ProjectId, file.Name)), check.IsNil)
	}
	runtime, err := s.wsbackend.Workshop(ctx, file.Name)
	c.Assert(err, check.IsNil)
	return runtime
}

func capabilityRequirement() workshop.CapabilityRequirement {
	return workshop.CapabilityRequirement{Name: "github-readonly", Base: "ubuntu@24.04", Sdks: []workshop.SdkRecord{{Name: "github-service", Source: sdk.StoreSource}}}
}

func capabilityServiceConnection() workshop.Connection {
	return workshop.Connection{PlugRef: workshop.PlugRef{Sdk: "go", Name: "github"}, SlotRef: workshop.SlotRef{Capability: "github-readonly", Sdk: "github-service", Name: "api"}}
}

func (s *interfaceHandlersSuite) persistCapability(runtime *workshop.Workshop, consumers ...*workshop.Workshop) {
	declared := make(map[string]workshop.CapabilityConsumer, len(consumers))
	for _, consumer := range consumers {
		identity := workshop.CapabilityConsumer{ProjectID: consumer.Project.ProjectId, Workshop: consumer.Name}
		declared[identity.Key()] = identity
	}
	workshop.SetCapabilityStates(s.state, map[string]workshop.CapabilityState{
		workshop.CapabilityKey(s.user.Username, runtime.Name): {User: s.user.Username, Name: runtime.Name, File: runtime.File, Declared: declared},
	})
}

func (s *interfaceHandlersSuite) capabilityAutoconnectChange(runtime *workshop.Workshop) *state.Change {
	change := s.state.NewChange("sample", "Reconcile shared capability interfaces")
	resolve := s.state.NewTask("resolve-interfaces", "Resolve capability interfaces")
	connect := s.state.NewTask("auto-connect", "Connect capability services")
	connect.Set("sdk", "github-service")
	connect.WaitFor(resolve)
	setWorkshopProject(runtime.Name, runtime.Project, resolve, connect)
	for _, task := range []*state.Task{resolve, connect} {
		task.Set("capability-keys", []string{workshop.CapabilityKey(s.user.Username, "github-readonly")})
		change.AddTask(task)
	}
	change.Set("user", s.user.Username)
	return change
}

// TestDeclaredCapabilityServiceUsesProvisionalRequirement exercises real
// resolve/connect/profile tasks for regular go:github -> regular service:api
// before the consumer's declaration has been committed to backend or references.
func (s *interfaceHandlersSuite) TestDeclaredCapabilityServiceUsesProvisionalRequirement(c *check.C) {
	capability := s.launchCapability(c)
	consumer := s.launchWorkshop(c, "ws", []sdk.Meta{capabilityMeta("go", capabilityConsumerYAML)})
	consumer.File.Connections = []workshop.Connection{capabilityServiceConnection()}
	c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, capabilityConsumerYAML, s.prj.ProjectId, "ws")), check.IsNil)

	s.state.Lock()
	s.persistCapability(capability)
	change := s.newAutoconnectChange("go")
	identity := workshop.CapabilityConsumer{ProjectID: s.prj.ProjectId, Workshop: "ws"}
	for _, task := range change.Tasks() {
		task.Set("capability-consumer", identity)
		task.Set("capability-requirements", []workshop.CapabilityRequirement{capabilityRequirement()})
		task.Set("capability-keys", []string{workshop.CapabilityKey(s.user.Username, capability.Name)})
	}
	s.state.Unlock()
	s.settle(c)

	s.state.Lock()
	defer s.state.Unlock()
	c.Assert(change.Err(), check.IsNil)
	ref := &interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: "ws", Sdk: "go", Name: "github"},
		SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "api"},
	}
	_, err := s.mgr.Repository().Connection(ref)
	c.Assert(err, check.IsNil)
	conns, err := ifacestate.GetConns(s.state)
	c.Assert(err, check.IsNil)
	c.Assert(conns[ref.ID()], check.NotNil)
	c.Check(conns[ref.ID()].Auto, check.Equals, true)
	seen := make(map[sdk.Ref]bool)
	for _, setup := range s.secBackend.SetupCalls {
		seen[setup.SdkRef] = true
	}
	c.Check(seen[ref.PlugRef.SdkRef()], check.Equals, true)
	c.Check(seen[ref.SlotRef.SdkRef()], check.Equals, true)
	records, err := workshop.CapabilityStates(s.state)
	c.Assert(err, check.IsNil)
	c.Check(records[workshop.CapabilityKey(s.user.Username, capability.Name)].Declared, check.HasLen, 0)
	c.Check(consumer.File.Capabilities, check.HasLen, 0)
}

// TestSharedProviderReconnectsAllDeclaredConsumers checks that replacing only
// the provider discovers both consumers' applied explicit connections, instead
// of looking only for service declarations in the capability's own file.
func (s *interfaceHandlersSuite) TestSharedProviderReconnectsAllDeclaredConsumers(c *check.C) {
	capability := s.launchCapability(c)
	var consumers []*workshop.Workshop
	for _, name := range []string{"ws", "other"} {
		consumer := s.launchWorkshop(c, name, []sdk.Meta{capabilityMeta("go", capabilityConsumerYAML)})
		consumer.File.Capabilities = []workshop.CapabilityRequirement{capabilityRequirement()}
		consumer.File.Connections = []workshop.Connection{capabilityServiceConnection()}
		c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, capabilityConsumerYAML, s.prj.ProjectId, name)), check.IsNil)
		consumers = append(consumers, consumer)
	}
	s.state.Lock()
	s.persistCapability(capability, consumers...)
	change := s.capabilityAutoconnectChange(capability)
	s.state.Unlock()
	s.settle(c)
	s.state.Lock()
	defer s.state.Unlock()
	c.Assert(change.Err(), check.IsNil)
	for _, consumer := range consumers {
		ref := &interfaces.ConnRef{
			PlugRef: sdk.PlugRef{ProjectId: consumer.Project.ProjectId, Workshop: consumer.Name, Sdk: "go", Name: "github"},
			SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "api"},
		}
		_, err := s.mgr.Repository().Connection(ref)
		c.Check(err, check.IsNil)
	}
}

// TestCapabilitySecretDeclarationDoesNotGrantAccess checks the same real
// declarative path leaves a capability-local secret unconnected despite an
// explicit connection request in its runtime definition.
func (s *interfaceHandlersSuite) TestCapabilitySecretDeclarationDoesNotGrantAccess(c *check.C) {
	capability := s.launchCapability(c)
	capability.File.Connections = []workshop.Connection{{PlugRef: workshop.PlugRef{Sdk: "github-service", Name: "token"}, SlotRef: workshop.SlotRef{Sdk: "system", Name: "github-token"}}}
	s.state.Lock()
	s.persistCapability(capability)
	change := s.capabilityAutoconnectChange(capability)
	s.state.Unlock()
	s.settle(c)
	s.state.Lock()
	defer s.state.Unlock()
	c.Assert(change.Err(), check.IsNil)
	ref := &interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "token"},
		SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "system", Name: "github-token"},
	}
	_, err := s.mgr.Repository().Connection(ref)
	c.Check(err, check.NotNil)
	conns, err := ifacestate.GetConns(s.state)
	c.Assert(err, check.IsNil)
	c.Check(conns[ref.ID()], check.IsNil)
}

// TestCapabilityReloadRetainsGrantAndRevokesChangedSelector checks stopped
// runtime discovery precedes pruning, then applies the existing secret selector
// maintenance rule rather than silently rebinding a saved manual grant.
func (s *interfaceHandlersSuite) TestCapabilityReloadRetainsGrantAndRevokesChangedSelector(c *check.C) {
	defer syscheck.MockChecks()()
	capability := s.launchCapability(c)
	// Selectors belong to the runtime's system additions, not its SDK payload.
	// Adding a second slot over an artifact-defined slot is an invalid SDK
	// definition and defers startup instead of exercising grant maintenance.
	system := capabilityMeta("system", "name: system\nbase: ubuntu@24.04\ntype: system\n")
	system.Revision = sdk.R(2)
	s.mockSdk(c, system)
	ctx := context.WithValue(s.ctx, workshop.ContextProjectId, capability.Project.ProjectId)
	c.Assert(s.wsbackend.UninstallSdk(ctx, capability.Name, "system"), check.IsNil)
	c.Assert(s.wsbackend.InstallSdk(ctx, capability.Name, system.Setup), check.IsNil)
	capability.File.Sdks[0].Slots = map[string]any{
		"github-token": map[string]any{"interface": "secret", "provider": "keyring", "attributes": map[string]any{"service": "github"}},
	}
	consumer := s.launchWorkshop(c, "ws", []sdk.Meta{capabilityMeta("go", capabilityConsumerYAML)})
	consumer.File.Capabilities = []workshop.CapabilityRequirement{capabilityRequirement()}
	capability.Running, consumer.Running = false, false
	repo := s.mgr.Repository()
	ref := &interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "token"},
		SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "system", Name: "github-token"},
	}
	conn, err := repo.Connect(ref, nil, nil, nil, nil, nil)
	c.Assert(err, check.IsNil)
	s.state.Lock()
	s.persistCapability(capability, consumer)
	conns := make(map[string]*schema.ConnState)
	ifacestate.UpdateConnectionInConnState(conns, conn, false, false)
	ifacestate.SetConns(s.state, conns)
	s.state.Unlock()
	restarted := ifacestate.New(s.state, state.NewTaskRunner(s.state))
	c.Assert(restarted.StartUp(), check.IsNil)
	_, err = restarted.Repository().Connection(ref)
	c.Assert(err, check.IsNil)
	c.Check(capability.Running, check.Equals, false)

	c.Assert(yaml.Unmarshal([]byte(`name: system
slots:
  github-token:
    interface: secret
    provider: keyring
    attributes:
      service: github-admin
`), &capability.File.Sdks[0]), check.IsNil)
	restarted = ifacestate.New(s.state, state.NewTaskRunner(s.state))
	c.Assert(restarted.StartUp(), check.IsNil)
	slot := restarted.Repository().Slot(ref.SlotRef.ProjectId, ref.SlotRef.Workshop, ref.SlotRef.Sdk, ref.SlotRef.Name)
	c.Assert(slot, check.NotNil)
	c.Check(slot.Attrs["attributes"], check.DeepEquals, map[string]any{"service": "github-admin"})
	_, err = restarted.Repository().Connection(ref)
	c.Check(err, check.NotNil)
	s.state.Lock()
	defer s.state.Unlock()
	conns, err = ifacestate.GetConns(s.state)
	c.Assert(err, check.IsNil)
	c.Check(conns[ref.ID()], check.IsNil)
}

// TestDisconnectCapabilityConsumerRetainsOtherConsumerAndGrant checks releasing
// one applied relationship removes only its service access, not another
// consumer's tunnel or the shared capability's manually authorized secret.
func (s *interfaceHandlersSuite) TestDisconnectCapabilityConsumerRetainsOtherConsumerAndGrant(c *check.C) {
	capability := s.launchCapability(c)
	var consumers []*workshop.Workshop
	for _, name := range []string{"ws", "other"} {
		consumer := s.launchWorkshop(c, name, []sdk.Meta{capabilityMeta("go", capabilityConsumerYAML)})
		consumer.File.Capabilities = []workshop.CapabilityRequirement{capabilityRequirement()}
		c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, capabilityConsumerYAML, s.prj.ProjectId, name)), check.IsNil)
		consumers = append(consumers, consumer)
	}
	repo := s.mgr.Repository()
	refs := []*interfaces.ConnRef{
		{PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: "ws", Sdk: "go", Name: "github"}, SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "api"}},
		{PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: "other", Sdk: "go", Name: "github"}, SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "api"}},
		{PlugRef: sdk.PlugRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "token"}, SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "system", Name: "github-token"}},
	}
	conns := make(map[string]*schema.ConnState)
	for i, ref := range refs {
		conn, err := repo.Connect(ref, nil, nil, nil, nil, nil)
		c.Assert(err, check.IsNil)
		ifacestate.UpdateConnectionInConnState(conns, conn, i < 2, false)
	}
	s.state.Lock()
	s.persistCapability(capability, consumers...)
	ifacestate.SetConns(s.state, conns)
	tasks, err := ifacestate.DisconnectCapabilityConsumer(s.state, consumers[0], capability.Name)
	c.Assert(err, check.IsNil)
	change := s.state.NewChange("sample", "Release first capability consumer")
	change.Set("user", s.user.Username)
	change.AddAll(tasks)
	s.state.Unlock()
	s.settle(c)
	s.state.Lock()
	defer s.state.Unlock()
	c.Assert(change.Err(), check.IsNil)
	conns, err = ifacestate.GetConns(s.state)
	c.Assert(err, check.IsNil)
	c.Check(conns[refs[0].ID()], check.IsNil)
	_, err = repo.Connection(refs[0])
	c.Check(err, check.NotNil)
	for _, ref := range refs[1:] {
		_, err := repo.Connection(ref)
		c.Check(err, check.IsNil)
		c.Check(conns[ref.ID()], check.NotNil)
	}
	c.Check(conns[refs[2].ID()].Auto, check.Equals, false)
}

// TestCapabilityReloadUsesProvisionalRequirement checks a daemon restart during
// launch can recover a service connection before declared references commit.
// Completed operation metadata alone must not keep an unapplied relationship.
func (s *interfaceHandlersSuite) TestCapabilityReloadUsesProvisionalRequirement(c *check.C) {
	defer syscheck.MockChecks()()
	capability := s.launchCapability(c)
	consumer := s.launchWorkshop(c, "ws", []sdk.Meta{capabilityMeta("go", capabilityConsumerYAML)})
	c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, capabilityConsumerYAML, s.prj.ProjectId, consumer.Name)), check.IsNil)
	ref := &interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: consumer.Name, Sdk: "go", Name: "github"},
		SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "api"},
	}
	conn, err := s.mgr.Repository().Connect(ref, nil, map[string]any{"auto-explicit": "true"}, nil, nil, nil)
	c.Assert(err, check.IsNil)
	s.state.Lock()
	s.persistCapability(capability)
	conns := make(map[string]*schema.ConnState)
	ifacestate.UpdateConnectionInConnState(conns, conn, true, false)
	ifacestate.SetConns(s.state, conns)
	change := s.state.NewChange("sample", "Pending capability launch")
	change.Set("user", s.user.Username)
	pending := s.state.NewTask("connect", "Pending provisional relationship")
	pending.Set("capability-keys", []string{workshop.CapabilityKey(s.user.Username, capability.Name)})
	pending.Set("capability-consumer", workshop.CapabilityConsumer{ProjectID: s.prj.ProjectId, Workshop: consumer.Name})
	pending.Set("capability-requirements", []workshop.CapabilityRequirement{capabilityRequirement()})
	change.AddTask(pending)
	s.state.Unlock()
	restarted := ifacestate.New(s.state, state.NewTaskRunner(s.state))
	c.Assert(restarted.StartUp(), check.IsNil)
	_, err = restarted.Repository().Connection(ref)
	c.Assert(err, check.IsNil)
	s.state.Lock()
	pending.SetStatus(state.DoneStatus)
	change.SetStatus(state.DoneStatus)
	s.state.Unlock()
	restarted = ifacestate.New(s.state, state.NewTaskRunner(s.state))
	c.Assert(restarted.StartUp(), check.IsNil)
	_, err = restarted.Repository().Connection(ref)
	c.Check(err, check.NotNil)
}
