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

package builtin_test

import (
	"fmt"
	"path/filepath"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/interfaces"
	"github.com/canonical/workshop/internal/interfaces/builtin"
	"github.com/canonical/workshop/internal/interfaces/lxd_device"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

func (s *tunnelSuite) capabilityTunnelEndpoints(c *check.C, plugProject, plugWorkshop, slotProject, slotWorkshop, listen, connect string) (*interfaces.ConnectedPlug, *interfaces.ConnectedSlot) {
	plug := builtin.MockPlug(c, fmt.Sprintf(`name: client
base: ubuntu@22.04
plugs:
  service:
    interface: tunnel
    endpoint: %q
`, listen), plugProject, plugWorkshop, "client", "service")
	slot := builtin.MockSlot(c, fmt.Sprintf(`name: service
base: ubuntu@22.04
slots:
  service:
    interface: tunnel
    endpoint: %q
`, connect), slotProject, slotWorkshop, "service", "service")
	c.Assert(interfaces.BeforePreparePlug(s.iface, plug), check.IsNil)
	c.Assert(interfaces.BeforePrepareSlot(s.iface, slot), check.IsNil)
	return interfaces.NewConnectedPlug(plug, nil, nil), interfaces.NewConnectedSlot(slot, nil, nil)
}

// Both plug/slot directions must agree on one private relay without opening a
// host TCP listener or changing which endpoint consumes the service.
func (s *tunnelSuite) TestCapabilityTunnelNativePairBothDirections(c *check.C) {
	capabilityProject := sdk.CapabilityProjectID(testuser.Username)
	for _, reverse := range []bool{false, true} {
		plugProject, plugWorkshop := s.projectId, "consumer"
		slotProject, slotWorkshop := capabilityProject, "github-readonly"
		if reverse {
			plugProject, plugWorkshop, slotProject, slotWorkshop = slotProject, slotWorkshop, plugProject, plugWorkshop
		}
		plug, slot := s.capabilityTunnelEndpoints(c, plugProject, plugWorkshop, slotProject, slotWorkshop,
			"127.0.0.1:38080/tcp", "0.0.0.0:8080/tcp")
		consumer, err := lxd_device.NewSpecification(testuser.Username, "client")
		c.Assert(err, check.IsNil)
		provider, err := lxd_device.NewSpecification(testuser.Username, "service")
		c.Assert(err, check.IsNil)
		c.Assert(consumer.AddConnectedPlug(s.iface, plug, slot), check.IsNil)
		c.Assert(provider.AddConnectedSlot(s.iface, plug, slot), check.IsNil)
		c.Assert(consumer.Profile.Tunnels, check.HasLen, 1)
		c.Assert(provider.Profile.Tunnels, check.HasLen, 1)

		client, service := consumer.Profile.Tunnels[0], provider.Profile.Tunnels[0]
		c.Check(client.Listen, check.DeepEquals, workshop.ProxyTarget{Address: "127.0.0.1:38080", Protocol: "tcp"})
		c.Check(client.Direction, check.Equals, workshop.WorkshopToHost)
		c.Check(service.Connect, check.DeepEquals, workshop.ProxyTarget{Address: "127.0.0.1:8080", Protocol: "tcp"})
		c.Check(service.Direction, check.Equals, workshop.HostToWorkshop)
		c.Check(service.Listen, check.DeepEquals, client.Connect)
		c.Check(service.Listen.Protocol, check.Equals, "unix")
		c.Check(client.PrivateSocket, check.Matches, `/run/workshop-cap-[A-Za-z0-9_-]{43}\.sock`)
		c.Check(service.PrivateSocket, check.Equals, client.PrivateSocket)
		c.Check(service.Name, check.Equals, client.Name)
	}
}

// Endpoint paths belong to their runtime, even when the host user has a
// different home or runtime directory. TCP and Unix stream peers can be mixed.
func (s *tunnelSuite) TestCapabilityTunnelRuntimeUnixPaths(c *check.C) {
	plug, slot := s.capabilityTunnelEndpoints(c, s.projectId, "consumer", sdk.CapabilityProjectID(testuser.Username),
		"github-readonly", "$XDG_RUNTIME_DIR/client.sock", "$HOME/service.sock")
	consumer, err := lxd_device.NewSpecification(testuser.Username, "client")
	c.Assert(err, check.IsNil)
	provider, err := lxd_device.NewSpecification(testuser.Username, "service")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.AddConnectedPlug(s.iface, plug, slot), check.IsNil)
	c.Assert(provider.AddConnectedSlot(s.iface, plug, slot), check.IsNil)
	c.Check(consumer.Profile.Tunnels[0].Listen, check.DeepEquals, workshop.ProxyTarget{
		Address: filepath.Join("/run/user", workshop.User.Uid, "client.sock"), Protocol: "unix",
	})
	c.Check(provider.Profile.Tunnels[0].Connect, check.DeepEquals, workshop.ProxyTarget{
		Address: filepath.Join(workshop.User.HomeDir, "service.sock"), Protocol: "unix",
	})

	plug, slot = s.capabilityTunnelEndpoints(c, s.projectId, "consumer", sdk.CapabilityProjectID(testuser.Username),
		"github-readonly", "127.0.0.1:38080/tcp", "/run/service.sock")
	consumer, err = lxd_device.NewSpecification(testuser.Username, "client")
	c.Assert(err, check.IsNil)
	provider, err = lxd_device.NewSpecification(testuser.Username, "service")
	c.Assert(err, check.IsNil)
	c.Assert(consumer.AddConnectedPlug(s.iface, plug, slot), check.IsNil)
	c.Assert(provider.AddConnectedSlot(s.iface, plug, slot), check.IsNil)
	c.Check(consumer.Profile.Tunnels[0].Listen.Protocol, check.Equals, "tcp")
	c.Check(provider.Profile.Tunnels[0].Connect, check.DeepEquals, workshop.ProxyTarget{Address: "/run/service.sock", Protocol: "unix"})
}

// A shared provider must retain separate listeners for identically named client
// endpoints in different projects, including after profile reconstruction.
func (s *tunnelSuite) TestCapabilityTunnelSeparatesSharedConsumers(c *check.C) {
	capabilityProject := sdk.CapabilityProjectID(testuser.Username)
	provider, err := lxd_device.NewSpecification(testuser.Username, "service")
	c.Assert(err, check.IsNil)
	var sockets, names []string
	for _, project := range []string{"project-a", "project-b"} {
		plug, slot := s.capabilityTunnelEndpoints(c, project, "consumer", capabilityProject, "github-readonly",
			"127.0.0.1:38080/tcp", "127.0.0.1:8080/tcp")
		consumer, err := lxd_device.NewSpecification(testuser.Username, "client")
		c.Assert(err, check.IsNil)
		c.Assert(consumer.AddConnectedPlug(s.iface, plug, slot), check.IsNil)
		c.Assert(provider.AddConnectedSlot(s.iface, plug, slot), check.IsNil)
		sockets = append(sockets, consumer.Profile.Tunnels[0].PrivateSocket)
		names = append(names, consumer.Profile.Tunnels[0].Name)
	}
	c.Check(sockets[0], check.Not(check.Equals), sockets[1])
	c.Check(names[0], check.Not(check.Equals), names[1])
	c.Check(provider.Profile.Tunnels[0].PrivateSocket, check.Equals, sockets[0])
	c.Check(provider.Profile.Tunnels[1].PrivateSocket, check.Equals, sockets[1])

	plug, slot := s.capabilityTunnelEndpoints(c, "project-a", "consumer", capabilityProject, "github-readonly",
		"127.0.0.1:38080/tcp", "127.0.0.1:8080/tcp")
	reloaded, err := lxd_device.NewSpecification(testuser.Username, "client")
	c.Assert(err, check.IsNil)
	c.Assert(reloaded.AddConnectedPlug(s.iface, plug, slot), check.IsNil)
	c.Check(reloaded.Profile.Tunnels[0].PrivateSocket, check.Equals, sockets[0])
}

func (s *tunnelSuite) TestCapabilityTunnelRejectsBroadenedAccess(c *check.C) {
	capabilityProject := sdk.CapabilityProjectID(testuser.Username)
	for _, tc := range []struct {
		plugProject, slotProject string
		listen, connect, message string
	}{
		{"project-a", "project-b", "127.0.0.1:38080/tcp", "127.0.0.1:8080/tcp", "cross-container tunnels require one capability and one workshop"},
		{capabilityProject, capabilityProject, "127.0.0.1:38080/tcp", "127.0.0.1:8080/tcp", "cross-container tunnels require one capability and one workshop"},
		{"project-a", sdk.CapabilityProjectID("another-user"), "127.0.0.1:38080/tcp", "127.0.0.1:8080/tcp", `capability namespace does not belong to user "testuser"`},
		{"project-a", capabilityProject, "127.0.0.1:38080/udp", "127.0.0.1:8080/udp", "capability tunnels do not support datagram endpoints"},
		{"project-a", capabilityProject, "0.0.0.0:38080/tcp", "127.0.0.1:8080/tcp", "capability tunnel listeners must use a loopback address"},
		{"project-a", capabilityProject, "10.20.30.40:38080/tcp", "127.0.0.1:8080/tcp", "capability tunnel listeners must use a loopback address"},
		{"project-a", capabilityProject, "127.0.0.1:38080/tcp", "127.0.0.1:0/tcp", "capability tunnel provider must specify a nonzero port"},
	} {
		plug, slot := s.capabilityTunnelEndpoints(c, tc.plugProject, "consumer", tc.slotProject, "github-readonly", tc.listen, tc.connect)
		consumer, err := lxd_device.NewSpecification(testuser.Username, "client")
		c.Assert(err, check.IsNil)
		err = consumer.AddConnectedPlug(s.iface, plug, slot)
		c.Check(err, check.ErrorMatches, tc.message)
	}
}
