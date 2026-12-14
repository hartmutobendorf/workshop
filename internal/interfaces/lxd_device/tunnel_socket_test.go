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

package lxd_device

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/check.v1"

	"github.com/canonical/lxd/shared/api"
	"github.com/canonical/workshop/internal/workshop"
	lxdbackend "github.com/canonical/workshop/internal/workshop/lxd"
)

func privateTestTunnel(provider bool) workshop.Tunnel {
	socket := TunnelSocketPath("testuser", "consumer/client:service capability/service:service")
	tunnel := workshop.Tunnel{
		ProxyEntry: workshop.ProxyEntry{
			Name:      "service-pair",
			Listen:    workshop.ProxyTarget{Address: "127.0.0.1:38080", Protocol: "tcp"},
			Connect:   workshop.ProxyTarget{Address: socket, Protocol: "unix"},
			Direction: workshop.WorkshopToHost,
		},
		PrivateSocket: socket,
	}
	if provider {
		tunnel.Listen = tunnel.Connect
		tunnel.Connect = workshop.ProxyTarget{Address: "127.0.0.1:8080", Protocol: "tcp"}
		tunnel.Direction = workshop.HostToWorkshop
	}
	return tunnel
}

func newTunnelSpecification(c *check.C) *Specification {
	restore := MockLxdServerInfo(func(context.Context) (*api.Resources, error) {
		return &api.Resources{}, nil
	})
	defer restore()
	spec, err := NewSpecification("testuser", "test-sdk")
	c.Assert(err, check.IsNil)
	return spec
}

// Only the generated connection pair may retain host-root proxy privileges.
// Its provider listens on a root-private Unix socket, never a host TCP port.
func (s *lxdSpecSuite) TestPrivateNativeTunnelPairPermissions(c *check.C) {
	for _, provider := range []bool{false, true} {
		spec := newTunnelSpecification(c)
		tunnel := privateTestTunnel(provider)
		c.Assert(spec.AddTunnelEntry(tunnel), check.IsNil)
		device := spec.devices["test-sdk_service-pair"]
		c.Check(device["security.uid"], check.Equals, "0")
		c.Check(device["security.gid"], check.Equals, "0")
		if provider {
			c.Check(device["bind"], check.Equals, "host")
			c.Check(device["listen"], check.Equals, "unix:"+tunnel.PrivateSocket)
			c.Check(device["connect"], check.Equals, "tcp:127.0.0.1:8080")
			c.Check(device["uid"], check.Equals, "0")
			c.Check(device["gid"], check.Equals, "0")
			c.Check(device["mode"], check.Equals, "0600")
		} else {
			c.Check(device["bind"], check.Equals, "instance")
			c.Check(device["listen"], check.Equals, "tcp:127.0.0.1:38080")
			c.Check(device["connect"], check.Equals, "unix:"+tunnel.PrivateSocket)
		}
	}
}

// An unrelated ordinary tunnel pointing at a guessed relay must retain its
// host-user privilege drop rather than inheriting the pair's root exception.
func (s *lxdSpecSuite) TestOrdinaryTunnelCannotInheritPrivateRelayPrivileges(c *check.C) {
	spec := newTunnelSpecification(c)
	tunnel := privateTestTunnel(false)
	tunnel.PrivateSocket = ""
	c.Assert(spec.AddTunnelEntry(tunnel), check.IsNil)
	device := spec.devices["test-sdk_service-pair"]
	c.Check(device["security.uid"], check.Equals, "1000")
	c.Check(device["security.gid"], check.Equals, "1000")
	c.Check(device["connect"], check.Equals, "unix:"+privateTestTunnel(false).PrivateSocket)
}

// Persisted pair identity must survive daemon reload while native local device
// changes remain authoritative, rather than being replaced by stale JSON.
func (s *lxdSpecSuite) TestPrivateTunnelProfileReload(c *check.C) {
	spec := newTunnelSpecification(c)
	tunnel := privateTestTunnel(false)
	c.Assert(spec.AddTunnelEntry(tunnel), check.IsNil)
	spec.devices["test-sdk_service-pair"]["listen"] = "tcp:127.0.0.1:38081"
	profile, err := lxdbackend.LxdToSdkProfile("test-sdk", spec.devices, spec.config)
	c.Assert(err, check.IsNil)
	c.Assert(profile.Tunnels, check.HasLen, 1)
	c.Check(profile.Tunnels[0].PrivateSocket, check.Equals, tunnel.PrivateSocket)
	c.Check(profile.Tunnels[0].Listen, check.DeepEquals, workshop.ProxyTarget{Address: "127.0.0.1:38081", Protocol: "tcp"})

	reloaded := newTunnelSpecification(c)
	c.Assert(reloaded.AddTunnelEntry(profile.Tunnels[0]), check.IsNil)
	c.Check(reloaded.devices["test-sdk_service-pair"]["security.uid"], check.Equals, "0")
	c.Check(reloaded.devices["test-sdk_service-pair"]["listen"], check.Equals, "tcp:127.0.0.1:38081")
}

func (s *lxdSpecSuite) TestPrivateTunnelRejectsArbitraryPrivilegedHostTargets(c *check.C) {
	for _, provider := range []bool{false, true} {
		spec := newTunnelSpecification(c)
		tunnel := privateTestTunnel(provider)
		if provider {
			tunnel.Listen.Address = "/run/an-unrelated-root-service.sock"
			c.Check(spec.AddTunnelEntry(tunnel), check.ErrorMatches, "private tunnel provider must listen on its generated host socket")
		} else {
			tunnel.Connect.Address = "/run/an-unrelated-root-service.sock"
			c.Check(spec.AddTunnelEntry(tunnel), check.ErrorMatches, "private tunnel consumer must connect to its generated host socket")
		}
	}
	spec := newTunnelSpecification(c)
	tunnel := privateTestTunnel(false)
	tunnel.Listen.Address = "0.0.0.0:38080"
	c.Check(spec.AddTunnelEntry(tunnel), check.ErrorMatches, "private tunnel consumer must listen on a loopback address")
	tunnel = privateTestTunnel(false)
	tunnel.PrivateSocket = "/tmp/workshop-cap-forged.sock"
	c.Check(spec.AddTunnelEntry(tunnel), check.ErrorMatches, "invalid private tunnel socket path.*")
}

// The full directed identity remains collision-resistant while host socket
// length is bounded even when project paths and endpoint names are long.
func (s *lxdSpecSuite) TestPrivateTunnelSocketIdentityAndBounds(c *check.C) {
	connection := strings.Repeat("long-project-and-endpoint-name", 100)
	socket := TunnelSocketPath("alice", connection)
	c.Check(socket, check.Matches, `/run/workshop-cap-[A-Za-z0-9_-]{43}\.sock`)
	c.Check(len(socket) <= 107, check.Equals, true)
	c.Check(TunnelSocketPath("bob", connection), check.Not(check.Equals), socket)
	c.Check(TunnelSocketPath("alice", "reverse:"+connection), check.Not(check.Equals), socket)
	c.Check(validateTunnelSocket("/tmp/"+filepath.Base(socket)), check.ErrorMatches, "invalid private tunnel socket path.*")
	c.Check(validateTunnelSocket(socket+"/../other.sock"), check.ErrorMatches, "invalid private tunnel socket path.*")
}

// Preflight never follows or replaces a pre-existing symlink, including one
// leading to a regular root-sensitive file. LXD owns actual socket creation.
func (s *lxdSpecSuite) TestPrivateTunnelSocketRejectsSymlinkWithoutChangingTarget(c *check.C) {
	dir := c.MkDir()
	target := filepath.Join(dir, "target")
	c.Assert(os.WriteFile(target, []byte("leave intact"), 0o640), check.IsNil)
	link := filepath.Join(dir, "relay.sock")
	c.Assert(os.Symlink(target, link), check.IsNil)
	c.Check(checkTunnelSocketFile(link), check.ErrorMatches, "private tunnel socket .* has an unsafe type, owner, or mode")
	data, err := os.ReadFile(target)
	c.Assert(err, check.IsNil)
	c.Check(string(data), check.Equals, "leave intact")
	info, err := os.Stat(target)
	c.Assert(err, check.IsNil)
	c.Check(info.Mode().Perm(), check.Equals, os.FileMode(0o640))
}

func (s *lxdSpecSuite) TestPrivateTunnelSocketRejectsUnsafeSocketPermissions(c *check.C) {
	path := filepath.Join(c.MkDir(), "relay.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	c.Assert(err, check.IsNil)
	defer listener.Close()
	c.Assert(os.Chmod(path, 0o666), check.IsNil)
	c.Check(checkTunnelSocketFile(path), check.ErrorMatches, "private tunnel socket .* has an unsafe type, owner, or mode")
	c.Assert(os.Chmod(path, 0o600), check.IsNil)
	if os.Geteuid() != 0 {
		c.Check(checkTunnelSocketFile(path), check.ErrorMatches, "private tunnel socket .* has an unsafe type, owner, or mode")
	}
	info, err := os.Stat(path)
	c.Assert(err, check.IsNil)
	c.Check(info.Mode().Perm(), check.Equals, os.FileMode(0o600))
}
