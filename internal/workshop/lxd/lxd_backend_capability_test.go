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

package lxdbackend_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	lxd "github.com/canonical/lxd/client"
	"github.com/canonical/lxd/shared/api"
	"gopkg.in/check.v1"
	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/fsutil"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
	lxdbackend "github.com/canonical/workshop/internal/workshop/lxd"
)

type capabilityOperation struct{ lxd.Operation }

func (capabilityOperation) Wait() error                       { return nil }
func (capabilityOperation) WaitContext(context.Context) error { return nil }

type capabilityNativeServer struct {
	lxd.InstanceServer
	project          string
	missingExtension string
	networks         map[string]*api.Network
	acls             map[string]*api.NetworkACL
	instance         *api.Instance
	updates          []api.InstancePut
}

func newCapabilityNativeServer() *capabilityNativeServer {
	return &capabilityNativeServer{
		networks: map[string]*api.Network{
			"workshopbr0": {Name: "workshopbr0", Managed: true, Type: "bridge", Config: map[string]string{
				"ipv4.address": "10.40.50.1/24",
				"ipv6.address": "fd42:1234:5678::1/64",
			}},
		},
		acls: make(map[string]*api.NetworkACL),
	}
}

func (s *capabilityNativeServer) UseProject(project string) lxd.InstanceServer {
	s.project = project
	return s
}

func (s *capabilityNativeServer) CheckExtension(extension string) error {
	if extension == s.missingExtension {
		return fmt.Errorf("missing API extension %q", extension)
	}
	return nil
}

func (s *capabilityNativeServer) GetNetwork(name string) (*api.Network, string, error) {
	if network := s.networks[name]; network != nil {
		return network, "network-etag", nil
	}
	return nil, "", api.StatusErrorf(http.StatusNotFound, "network not found")
}

func (s *capabilityNativeServer) CreateNetwork(req api.NetworksPost) (lxd.Operation, error) {
	config := maps.Clone(req.Config)
	if config["ipv4.address"] == "auto" {
		config["ipv4.address"] = "10.60.70.1/24"
	}
	s.networks[req.Name] = &api.Network{Name: req.Name, Managed: true, Type: req.Type, Config: config}
	s.acls[config["security.acls"]].UsedBy = []string{"/1.0/networks/" + req.Name}
	return capabilityOperation{}, nil
}

func (s *capabilityNativeServer) DeleteNetwork(name string) (lxd.Operation, error) {
	if network := s.networks[name]; network != nil {
		s.acls[network.Config["security.acls"]].UsedBy = nil
	}
	delete(s.networks, name)
	return capabilityOperation{}, nil
}

func (s *capabilityNativeServer) GetNetworkACL(name string) (*api.NetworkACL, string, error) {
	if acl := s.acls[name]; acl != nil {
		return acl, "acl-etag", nil
	}
	return nil, "", api.StatusErrorf(http.StatusNotFound, "ACL not found")
}

func (s *capabilityNativeServer) CreateNetworkACL(req api.NetworkACLsPost) (lxd.Operation, error) {
	s.acls[req.Name] = &api.NetworkACL{Name: req.Name, Config: maps.Clone(req.Config), Ingress: req.Ingress, Egress: req.Egress}
	return capabilityOperation{}, nil
}

func (s *capabilityNativeServer) DeleteNetworkACL(name string) (lxd.Operation, error) {
	delete(s.acls, name)
	return capabilityOperation{}, nil
}

func (s *capabilityNativeServer) GetInstance(name string) (*api.Instance, string, error) {
	if s.instance == nil || name != s.instance.Name {
		return nil, "", api.StatusErrorf(http.StatusNotFound, "instance not found")
	}
	instance := *s.instance
	instance.Config = maps.Clone(s.instance.Config)
	return &instance, "instance-etag", nil
}

func (s *capabilityNativeServer) UpdateInstance(name string, req api.InstancePut, etag string) (lxd.Operation, error) {
	if name != s.instance.Name || etag != "instance-etag" {
		return nil, errors.New("unexpected instance update identity")
	}
	s.updates = append(s.updates, req)
	s.instance.SetWritable(req)
	return capabilityOperation{}, nil
}

func capabilityContext(user string) context.Context {
	ctx := context.WithValue(context.Background(), workshop.ContextUser, user)
	return context.WithValue(ctx, workshop.ContextProjectId, sdk.CapabilityProjectID(user))
}

// Native deny rules must cover ordinary workshops in both address families,
// while upstream/API destinations outside those subnets remain available.
func (s *LxdBeTests) TestCapabilityNativeBridgeIsolation(c *check.C) {
	server := newCapabilityNativeServer()
	created, err := lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
	c.Assert(err, check.IsNil)
	c.Check(created, check.Equals, true)
	bridge, aclName := lxdbackend.CapabilityNetworkNames("alice", "github-readonly")
	c.Check(len(bridge), check.Equals, 15)
	c.Check(len(aclName) <= 63, check.Equals, true)
	c.Check(server.project, check.Equals, api.ProjectDefaultName)
	config := server.networks[bridge].Config
	c.Check(config["security.acls"], check.Equals, aclName)
	c.Check(config["security.acls.default.ingress.action"], check.Equals, "drop")
	c.Check(config["security.acls.default.egress.action"], check.Equals, "allow")
	c.Check(config["ipv4.nat"], check.Equals, "true")
	c.Check(config["ipv4.routing"], check.Equals, "true")
	c.Check(config["ipv4.firewall"], check.Equals, "true")
	c.Check(config["ipv6.address"], check.Equals, "none")
	c.Check(server.acls[aclName].Ingress, check.HasLen, 0)
	c.Check(server.acls[aclName].Egress, check.DeepEquals, []api.NetworkACLRule{
		{Action: "drop", Destination: "10.40.50.0/24", State: "enabled"},
		{Action: "drop", Destination: "fd42:1234:5678::/64", State: "enabled"},
	})

	otherUser, _ := lxdbackend.CapabilityNetworkNames("bob", "github-readonly")
	otherName, _ := lxdbackend.CapabilityNetworkNames("alice", "github-admin")
	c.Check(otherUser, check.Not(check.Equals), bridge)
	c.Check(otherName, check.Not(check.Equals), bridge)
}

// A changed ordinary subnet must not silently reuse stale capability egress
// authorization. Nor may missing native ACL support produce a shared bridge.
func (s *LxdBeTests) TestCapabilityNativeBridgeFailsClosed(c *check.C) {
	server := newCapabilityNativeServer()
	server.missingExtension = "network_bridge_acl"
	_, err := lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
	c.Check(err, check.ErrorMatches, `cannot isolate capability "github-readonly": missing API extension "network_bridge_acl"`)
	c.Check(server.networks, check.HasLen, 1)
	c.Check(server.acls, check.HasLen, 0)

	server.missingExtension = ""
	_, err = lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
	c.Assert(err, check.IsNil)
	bridge, aclName := lxdbackend.CapabilityNetworkNames("alice", "github-readonly")
	before := maps.Clone(server.networks[bridge].Config)
	server.networks["workshopbr0"].Config["ipv4.address"] = "10.80.90.1/24"
	_, err = lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
	c.Check(err, check.ErrorMatches, "capability ACL .* does not isolate the current Workshop subnets")
	c.Check(server.networks[bridge].Config, check.DeepEquals, before)
	c.Check(server.acls[aclName].Egress[0].Destination, check.Equals, "10.40.50.0/24")
}

func (s *LxdBeTests) TestCapabilityNativeBridgeRejectsAlteredResources(c *check.C) {
	for _, tamper := range []string{"owner", "ingress", "egress", "ipv6", "external"} {
		server := newCapabilityNativeServer()
		_, err := lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
		c.Assert(err, check.IsNil)
		bridge, aclName := lxdbackend.CapabilityNetworkNames("alice", "github-readonly")
		message := ""
		switch tamper {
		case "owner":
			server.acls[aclName].Config["user.workshop.capability-owner"] = "bob"
			message = "capability ACL .* belongs to another runtime"
		case "ingress":
			server.acls[aclName].Ingress = []api.NetworkACLRule{{Action: "allow", State: "enabled"}}
			message = "capability ACL .* has unexpected rules"
		case "egress":
			server.acls[aclName].Egress[0].Action = "allow"
			message = "capability ACL .* does not isolate the current Workshop subnets"
		case "ipv6":
			server.networks[bridge].Config["ipv6.address"] = "auto"
			message = `capability network .* has incompatible "ipv6.address" configuration`
		case "external":
			server.networks[bridge].Config["bridge.external_interfaces"] = "eth0"
			message = "capability network .* has external bridge interfaces"
		}
		_, err = lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
		c.Check(err, check.ErrorMatches, message, check.Commentf("tamper=%s", tamper))
	}
}

func (s *LxdBeTests) TestCapabilityNativeBridgeRetainsRecoveryStash(c *check.C) {
	server := newCapabilityNativeServer()
	_, err := lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
	c.Assert(err, check.IsNil)
	bridge, aclName := lxdbackend.CapabilityNetworkNames("alice", "github-readonly")
	server.networks[bridge].UsedBy = []string{"/1.0/instances/capability-recovery-stash"}
	c.Assert(lxdbackend.RemoveCapabilityNetwork(server, "alice", "github-readonly"), check.IsNil)
	c.Check(server.networks[bridge], check.NotNil)
	c.Check(server.acls[aclName], check.NotNil)

	server.networks[bridge].UsedBy = nil
	// Cleanup must still be possible after the ordinary network is reconfigured.
	server.networks["workshopbr0"].Config["ipv4.address"] = "10.80.90.1/24"
	c.Assert(lxdbackend.RemoveCapabilityNetwork(server, "alice", "github-readonly"), check.IsNil)
	c.Check(server.networks[bridge], check.IsNil)
	c.Check(server.acls[aclName], check.IsNil)
	c.Check(server.networks["workshopbr0"], check.NotNil)
}

func (s *LxdBeTests) TestCapabilityDefaultDevicesKeepCallbackOwner(c *check.C) {
	user := &user.User{Username: "alice", Uid: "1001", Gid: "1002"}
	file := &workshop.File{Name: "github-readonly", Base: "ubuntu@26.04", Runtime: workshop.RuntimeLXDContainer}
	devices, err := lxdbackend.DefaultDevices(user, sdk.CapabilityProjectID(user.Username), file)
	c.Assert(err, check.IsNil)
	bridge, _ := lxdbackend.CapabilityNetworkNames(user.Username, file.Name)
	c.Check(devices["workshop.network"]["network"], check.Equals, bridge)
	c.Check(devices["workshop.network"]["security.mac_filtering"], check.Equals, "true")
	c.Check(devices["workshop.network"]["security.ipv4_filtering"], check.Equals, "true")
	c.Check(devices["workshop.network"]["security.ipv6_filtering"], check.Equals, "true")
	c.Check(devices["workshop.network"]["ipv6.address"], check.Equals, "none")
	c.Check(devices["workshop.socket"]["security.uid"], check.Equals, "1001")
	c.Check(devices["workshop.socket"]["security.gid"], check.Equals, "1002")
}

func (s *LxdBeTests) TestCapabilityNamespaceCannotBorrowAnotherOwner(c *check.C) {
	ctx := context.WithValue(capabilityContext("alice"), workshop.ContextUser, "bob")
	c.Check(lxdbackend.ValidateCapabilityContext(ctx), check.ErrorMatches, `capability namespace does not belong to user "bob"`)
}

func newCapabilityRuntimeServer(c *check.C) (*capabilityNativeServer, *workshop.File) {
	server := newCapabilityNativeServer()
	file := &workshop.File{
		Name: "github-readonly", Base: "ubuntu@26.04", Runtime: workshop.RuntimeLXDContainer,
		Sdks: []workshop.SdkRecord{{Name: "service"}},
	}
	data, err := yaml.Marshal(file)
	c.Assert(err, check.IsNil)
	server.instance = &api.Instance{
		Name: lxdbackend.InstanceName(file.Name, sdk.CapabilityProjectID("alice")),
		Type: string(api.InstanceTypeContainer), Status: "Running", StatusCode: api.Running,
		Config: map[string]string{
			"user.workshop.capability-owner":       "alice",
			"user.workshop.capability-name":        file.Name,
			workshop.ConfigProjectId:               sdk.CapabilityProjectID("alice"),
			workshop.ConfigWorkshopName:            file.Name,
			workshop.ConfigWorkshopFile:            string(data),
			workshop.ConfigWorkshopBaseFingerprint: "actual-old-base",
			"user.workshop.snapshot-0":             "old-cache-reference",
		},
		Devices:  map[string]map[string]string{"root": {"type": "disk", "path": "/", "pool": "workshop"}},
		Profiles: []string{"service-profile"},
	}
	return server, file
}

// SDK publication must not pretend to replace the operating system by changing
// a fingerprint. Same-base metadata updates retain native devices and profiles.
func (s *LxdBeTests) TestCapabilityRuntimeMetadataPinsActualBase(c *check.C) {
	server, file := newCapabilityRuntimeServer(c)
	file.Sdks = append(file.Sdks, workshop.SdkRecord{Name: "new-service-sdk"})
	format := (&lxdbackend.Backend{}).FormatRevision()
	image := workshop.BaseImage{Name: file.Base, Runtime: file.Runtime, Fingerprint: "actual-old-base"}
	c.Assert(lxdbackend.UpdateCapabilityRuntime(server, capabilityContext("alice"), file.Name, file, format, image), check.IsNil)
	c.Assert(server.updates, check.HasLen, 1)
	c.Check(server.instance.StatusCode, check.Equals, api.Running)
	c.Check(server.instance.Config[workshop.ConfigWorkshopBaseFingerprint], check.Equals, "actual-old-base")
	c.Check(server.instance.Config[workshop.ConfigWorkshopSnapshotFormat], check.Equals, format.String())
	c.Check(server.instance.Config["user.workshop.snapshot-0"], check.Equals, "")
	c.Check(server.instance.Profiles, check.DeepEquals, []string{"service-profile"})
	c.Check(server.instance.Devices["root"], check.DeepEquals, map[string]string{"type": "disk", "path": "/", "pool": "workshop"})
	var applied workshop.File
	c.Assert(yaml.Unmarshal([]byte(server.instance.Config[workshop.ConfigWorkshopFile]), &applied), check.IsNil)
	c.Check(applied.Sdks, check.DeepEquals, file.Sdks)

	server, file = newCapabilityRuntimeServer(c)
	before := maps.Clone(server.instance.Config)
	image.Fingerprint = "genuinely-different-base"
	c.Check(lxdbackend.UpdateCapabilityRuntime(server, capabilityContext("alice"), file.Name, file, format, image),
		check.ErrorMatches, `capability "github-readonly" base change requires an image rebuild`)
	c.Check(server.instance.Config, check.DeepEquals, before)
	c.Check(server.updates, check.HasLen, 0)
}

func (s *LxdBeTests) TestWorkshopDefinitionMetadataPreservesRuntime(c *check.C) {
	server, file := newCapabilityRuntimeServer(c)
	devices, profiles := server.instance.Devices, server.instance.Profiles
	file.Sdks = append(file.Sdks, workshop.SdkRecord{Name: "additional-sdk-record"})
	c.Assert(lxdbackend.UpdateWorkshopFile(server, capabilityContext("alice"), file.Name, file), check.IsNil)
	c.Check(server.instance.Devices, check.DeepEquals, devices)
	c.Check(server.instance.Profiles, check.DeepEquals, profiles)
	c.Check(server.instance.StatusCode, check.Equals, api.Running)
	c.Check(server.instance.Config[workshop.ConfigWorkshopBaseFingerprint], check.Equals, "actual-old-base")
	var applied workshop.File
	c.Assert(yaml.Unmarshal([]byte(server.instance.Config[workshop.ConfigWorkshopFile]), &applied), check.IsNil)
	c.Check(applied.Sdks, check.DeepEquals, file.Sdks)
}

// Capability-private state and credentials must never enter generic SDK cache
// snapshots, even if a future caller accidentally schedules that cache task.
func (s *LxdBeTests) TestCapabilityRuntimeCannotBecomeSharedSdkSnapshot(c *check.C) {
	snapshot := workshop.Snapshot{Sdks: make([]sdk.ContentID, 1)}
	err := (&lxdbackend.Backend{}).TakeSnapshot(capabilityContext("alice"), "github-readonly", snapshot)
	c.Check(err, check.ErrorMatches, "capability runtimes cannot be used as SDK snapshots")
}

func (s *LxdBeTests) TestCapabilityRuntimeTokenPersistsOnlyInPrivateFilesystem(c *check.C) {
	fs := fsutil.NewBasePathFs(c.MkDir())
	defer fs.Close()
	c.Assert(lxdbackend.EnsureCapabilityRuntimeToken(fs), check.IsNil)
	before, err := fs.ReadFile(workshop.CapabilityRuntimeTokenGuestPath)
	c.Assert(err, check.IsNil)
	c.Check(before, check.HasLen, 43)
	info, err := fs.Stat(workshop.CapabilityRuntimeTokenGuestPath)
	c.Assert(err, check.IsNil)
	c.Check(info.Mode().Perm(), check.Equals, os.FileMode(0o444))
	c.Assert(lxdbackend.EnsureCapabilityRuntimeToken(fs), check.IsNil)
	after, err := fs.ReadFile(workshop.CapabilityRuntimeTokenGuestPath)
	c.Assert(err, check.IsNil)
	c.Check(after, check.DeepEquals, before)

	c.Assert(fs.Remove(workshop.CapabilityRuntimeTokenGuestPath), check.IsNil)
	invalid := []byte(strings.Repeat("!", 43))
	c.Assert(fs.WriteFile(workshop.CapabilityRuntimeTokenGuestPath, invalid, 0o444), check.IsNil)
	err = lxdbackend.EnsureCapabilityRuntimeToken(fs)
	c.Check(errors.Is(err, workshop.ErrInvalidCapabilityRuntimeToken), check.Equals, true)
	after, err = fs.ReadFile(workshop.CapabilityRuntimeTokenGuestPath)
	c.Assert(err, check.IsNil)
	c.Check(after, check.DeepEquals, invalid)
}

func (s *LxdBeTests) TestCapabilityRuntimeTokenRejectsSymlinkPaths(c *check.C) {
	for _, kind := range []string{"file", "parent"} {
		root := c.MkDir()
		fs := fsutil.NewBasePathFs(root)
		outside := c.MkDir()
		target := filepath.Join(outside, "capability-auth")
		c.Assert(os.WriteFile(target, []byte("do not replace"), 0o640), check.IsNil)
		link := filepath.Join(root, strings.TrimPrefix(workshop.CapabilityRuntimeTokenGuestPath, "/"))
		linkTarget := target
		message := "capability authentication file is not a regular file"
		if kind == "parent" {
			link = filepath.Dir(link)
			linkTarget = outside
			message = "capability authentication parent .* is not a directory"
		}
		c.Assert(os.MkdirAll(filepath.Dir(link), 0o755), check.IsNil)
		c.Assert(os.Symlink(linkTarget, link), check.IsNil)
		c.Check(lxdbackend.EnsureCapabilityRuntimeToken(fs), check.ErrorMatches, message)
		data, err := os.ReadFile(target)
		c.Assert(err, check.IsNil)
		c.Check(string(data), check.Equals, "do not replace")
		info, err := os.Stat(target)
		c.Assert(err, check.IsNil)
		c.Check(info.Mode().Perm(), check.Equals, os.FileMode(0o640))
		c.Assert(fs.Close(), check.IsNil)
	}
}

// Volume usage is an artifact-retention fact, not an ordinary project listing.
// The reserved namespace must survive extraction for capability-only SDK use.
func (s *LxdBeTests) TestSdkVolumeRetainsCapabilityUsage(c *check.C) {
	capabilityProject := sdk.CapabilityProjectID("alice")
	volume := &api.StorageVolume{
		Config: map[string]string{
			"user.sdk.name": "service", "user.sdk.revision": "1",
		},
		UsedBy: []string{
			"/1.0/instances/" + lxdbackend.InstanceName("github-readonly", capabilityProject) + "?project=workshop.alice",
			"/1.0/instances/" + lxdbackend.InstanceName("consumer", "42424242") + "?project=workshop.alice",
			"/1.0/instances/" + lxdbackend.InstanceName("github-readonly", sdk.CapabilityProjectID("bob")) + "?project=workshop.bob",
		},
	}
	installed, err := lxdbackend.SdkVolume(volume, "workshop.alice", 0)
	c.Assert(err, check.IsNil)
	c.Check(installed.Workshops, check.DeepEquals, map[string][]string{
		capabilityProject: {"github-readonly"},
		"42424242":        {"consumer"},
	})
}

func (s *LxdBeTests) TestCapabilityBridgeRejectsUnresolvedOrdinarySubnet(c *check.C) {
	server := newCapabilityNativeServer()
	server.networks["workshopbr0"].Config["ipv4.address"] = "auto"
	_, err := lxdbackend.EnsureCapabilityNetwork(server, "alice", "github-readonly")
	c.Check(err, check.ErrorMatches, `ordinary Workshop network "workshopbr0" has invalid ipv4.address "auto"`)
	c.Check(server.acls, check.HasLen, 0)
	c.Check(server.networks, check.HasLen, 1)
}
