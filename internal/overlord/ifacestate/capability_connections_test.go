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
	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/interfaces"
	"github.com/canonical/workshop/internal/overlord/ifacestate"
	"github.com/canonical/workshop/internal/overlord/ifacestate/schema"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

func (s *interfaceHandlersSuite) assertCapabilityServiceReconcile(c *check.C, rollback bool) {
	capability := s.launchCapability(c)
	consumerYAML := capabilityConsumerYAML + `  replacement:
    interface: tunnel
    endpoint: 127.0.0.1:8001/tcp
  manual:
    interface: tunnel
    endpoint: 127.0.0.1:8002/tcp
  retained:
    interface: tunnel
    endpoint: 127.0.0.1:8003/tcp
  blocked:
    interface: tunnel
    endpoint: 127.0.0.1:8004/tcp
  token:
    interface: secret
  local:
    interface: mock-network
`
	consumer := s.launchWorkshop(c, "ws", []sdk.Meta{capabilityMeta("go", consumerYAML)})
	other := s.launchWorkshop(c, "other", []sdk.Meta{capabilityMeta("go", consumerYAML)})
	for _, runtime := range []*workshop.Workshop{consumer, other} {
		runtime.File.Capabilities = []workshop.CapabilityRequirement{capabilityRequirement()}
		c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, consumerYAML, s.prj.ProjectId, runtime.Name)), check.IsNil)
	}
	c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, `name: system
base: ubuntu@24.04
type: system
slots:
  local:
    interface: mock-network
`, s.prj.ProjectId, consumer.Name)), check.IsNil)
	service := func(runtime, plug string) *interfaces.ConnRef {
		return &interfaces.ConnRef{
			PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: runtime, Sdk: "go", Name: plug},
			SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "api"},
		}
	}
	removed := service(consumer.Name, "github")
	manual := service(consumer.Name, "manual")
	retained := service(consumer.Name, "retained")
	otherLink := service(other.Name, "github")
	grant := &interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "token"},
		SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "system", Name: "github-token"},
	}
	conns := make(map[string]*schema.ConnState)
	for _, ref := range []*interfaces.ConnRef{removed, manual, retained, otherLink, grant} {
		conn, err := s.mgr.Repository().Connect(ref, nil, nil, nil, nil, nil)
		c.Assert(err, check.IsNil)
		ifacestate.UpdateConnectionInConnState(conns, conn, ref != manual && ref != grant, false)
	}
	blocked := service(consumer.Name, "blocked")
	conns[blocked.ID()] = &schema.ConnState{Interface: "tunnel", Auto: true, Undesired: true}
	declared := func(plug string) workshop.Connection {
		connection := capabilityServiceConnection()
		connection.PlugRef.Name = plug
		return connection
	}
	previous, desired := *consumer.File, *consumer.File
	previous.Connections = []workshop.Connection{declared("github"), declared("manual"), declared("retained")}
	desired.Connections = []workshop.Connection{declared("replacement"), declared("retained"), declared("blocked"), {
		PlugRef: workshop.PlugRef{Sdk: "go", Name: "token"},
		SlotRef: workshop.SlotRef{Capability: capability.Name, Sdk: "system", Name: "github-token"},
	}}
	consumer.File = &desired
	instanceID, running := consumer.InstanceID, consumer.Running
	s.state.Lock()
	s.persistCapability(capability, consumer, other)
	ifacestate.SetConns(s.state, conns)
	tasks, err := ifacestate.ReconcileCapabilityConnections(s.state, consumer, &previous, &desired)
	c.Assert(err, check.IsNil)
	change := s.state.NewChange("sample", "Apply changed service declarations")
	change.Set("user", s.user.Username)
	for _, task := range tasks.Tasks() {
		task.Set("capability-consumer", workshop.CapabilityConsumer{ProjectID: s.prj.ProjectId, Workshop: consumer.Name})
		task.Set("capability-requirements", desired.Capabilities)
	}
	change.AddAll(tasks)
	if rollback {
		failure := s.state.NewTask("error-trigger", "Fail after service connection update")
		failure.WaitAll(tasks)
		change.AddTask(failure)
	}
	s.state.Unlock()
	s.settle(c)
	s.state.Lock()
	defer s.state.Unlock()
	if rollback {
		c.Assert(change.Err(), check.ErrorMatches, "(?s).*error-trigger task.*")
	} else {
		c.Assert(change.Err(), check.IsNil)
	}
	actual, err := ifacestate.GetConns(s.state)
	c.Assert(err, check.IsNil)
	for _, ref := range []*interfaces.ConnRef{manual, retained, otherLink, grant} {
		_, err := s.mgr.Repository().Connection(ref)
		c.Check(err, check.IsNil)
		c.Check(actual[ref.ID()], check.DeepEquals, conns[ref.ID()])
	}
	replacement := service(consumer.Name, "replacement")
	for _, test := range []struct {
		ref       *interfaces.ConnRef
		connected bool
	}{{removed, rollback}, {replacement, !rollback}} {
		_, err := s.mgr.Repository().Connection(test.ref)
		if test.connected {
			c.Check(err, check.IsNil)
			c.Check(actual[test.ref.ID()], check.NotNil)
		} else {
			c.Check(err, check.NotNil)
			c.Check(actual[test.ref.ID()], check.IsNil)
		}
	}
	c.Assert(actual[blocked.ID()], check.NotNil)
	c.Check(actual[blocked.ID()].Undesired, check.Equals, true)
	c.Check(actual[blocked.ID()].Auto, check.Equals, true)
	c.Check(actual[blocked.ID()].Interface, check.Equals, "tunnel")
	_, err = s.mgr.Repository().Connection(blocked)
	c.Check(err, check.NotNil)
	for _, ref := range []*interfaces.ConnRef{
		{PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: consumer.Name, Sdk: "go", Name: "token"}, SlotRef: grant.SlotRef},
		{PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: consumer.Name, Sdk: "go", Name: "local"}, SlotRef: sdk.SlotRef{ProjectId: s.prj.ProjectId, Workshop: consumer.Name, Sdk: "system", Name: "local"}},
	} {
		_, err := s.mgr.Repository().Connection(ref)
		c.Check(err, check.NotNil)
		c.Check(actual[ref.ID()], check.IsNil)
	}
	c.Check(consumer.InstanceID, check.Equals, instanceID)
	c.Check(consumer.Running, check.Equals, running)
}

// TestCapabilityServiceDeclarationReconcilesWithoutRebuild checks a changed
// declaration replaces only stale automatic service access, keeps other users
// of the shared service and manual grants, and grants no unrelated facilities.
func (s *interfaceHandlersSuite) TestCapabilityServiceDeclarationReconcilesWithoutRebuild(c *check.C) {
	s.assertCapabilityServiceReconcile(c, false)
}

// TestCapabilityServiceDeclarationRollbackRestoresPriorAccess checks failures
// after the live connection changes restore prior service access and grants.
func (s *interfaceHandlersSuite) TestCapabilityServiceDeclarationRollbackRestoresPriorAccess(c *check.C) {
	s.assertCapabilityServiceReconcile(c, true)
}

// TestCapabilityDuplicateDeclarationDoesNotHideNewService checks connections
// use set semantics: replacing [A,A] with [A,B] must establish B while keeping A.
func (s *interfaceHandlersSuite) TestCapabilityDuplicateDeclarationDoesNotHideNewService(c *check.C) {
	capability := s.launchCapability(c)
	consumerYAML := capabilityConsumerYAML + `  replacement:
    interface: tunnel
    endpoint: 127.0.0.1:8001/tcp
`
	consumer := s.launchWorkshop(c, "ws", []sdk.Meta{capabilityMeta("go", consumerYAML)})
	consumer.File.Capabilities = []workshop.CapabilityRequirement{capabilityRequirement()}
	c.Assert(s.mgr.Repository().AddSdk(sdk.MockInfo(c, consumerYAML, s.prj.ProjectId, consumer.Name)), check.IsNil)
	first := &interfaces.ConnRef{
		PlugRef: sdk.PlugRef{ProjectId: s.prj.ProjectId, Workshop: consumer.Name, Sdk: "go", Name: "github"},
		SlotRef: sdk.SlotRef{ProjectId: capability.Project.ProjectId, Workshop: capability.Name, Sdk: "github-service", Name: "api"},
	}
	conn, err := s.mgr.Repository().Connect(first, nil, nil, nil, nil, nil)
	c.Assert(err, check.IsNil)
	declaration := capabilityServiceConnection()
	secondDeclaration := declaration
	secondDeclaration.PlugRef.Name = "replacement"
	previous, desired := *consumer.File, *consumer.File
	previous.Connections = []workshop.Connection{declaration, declaration}
	desired.Connections = []workshop.Connection{declaration, secondDeclaration}
	consumer.File = &desired
	s.state.Lock()
	s.persistCapability(capability, consumer)
	conns := make(map[string]*schema.ConnState)
	ifacestate.UpdateConnectionInConnState(conns, conn, true, false)
	ifacestate.SetConns(s.state, conns)
	tasks, err := ifacestate.ReconcileCapabilityConnections(s.state, consumer, &previous, &desired)
	c.Assert(err, check.IsNil)
	change := s.state.NewChange("sample", "Extend duplicate service declarations")
	change.Set("user", s.user.Username)
	change.AddAll(tasks)
	s.state.Unlock()
	s.settle(c)
	s.state.Lock()
	defer s.state.Unlock()
	c.Assert(change.Err(), check.IsNil)
	second := *first
	second.PlugRef.Name = "replacement"
	conns, err = ifacestate.GetConns(s.state)
	c.Assert(err, check.IsNil)
	for _, ref := range []*interfaces.ConnRef{first, &second} {
		_, err := s.mgr.Repository().Connection(ref)
		c.Check(err, check.IsNil)
		c.Assert(conns[ref.ID()], check.NotNil)
		c.Check(conns[ref.ID()].Auto, check.Equals, true)
	}
}
