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

package lxdbackend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	lxd "github.com/canonical/lxd/client"
	"github.com/canonical/lxd/shared/api"
	"gopkg.in/yaml.v3"

	"github.com/canonical/workshop/internal/fsutil"
	"github.com/canonical/workshop/internal/logger"
	"github.com/canonical/workshop/internal/sdk"
	"github.com/canonical/workshop/internal/workshop"
)

const (
	capabilityOwnerKey = "user.workshop.capability-owner"
	capabilityNameKey  = "user.workshop.capability-name"
)

func capabilityDigest(user, name string) [sha256.Size]byte {
	return sha256.Sum256([]byte(user + "\x00" + name))
}

func validateCapabilityContext(ctx context.Context) error {
	pid, _ := ctx.Value(workshop.ContextProjectId).(string)
	if !sdk.IsCapabilityProjectID(pid) {
		return nil
	}
	user, ok := ctx.Value(workshop.ContextUser).(string)
	if !ok || user == "" {
		return fmt.Errorf("context key %s not found", workshop.ContextUser)
	}
	if pid != sdk.CapabilityProjectID(user) {
		return fmt.Errorf("capability namespace does not belong to user %q", user)
	}
	return nil
}

func checkCapabilityInstance(inst *api.Instance, user, name string) error {
	if inst.Config[capabilityOwnerKey] != user ||
		inst.Config[capabilityNameKey] != name ||
		inst.Config[workshop.ConfigProjectId] != sdk.CapabilityProjectID(user) ||
		inst.Config[workshop.ConfigWorkshopName] != name ||
		inst.Type != string(api.InstanceTypeContainer) {
		return fmt.Errorf("capability %q does not belong to user %q", name, user)
	}
	return nil
}

func capabilityNetworkNames(user, name string) (string, string) {
	digest := capabilityDigest(user, name)
	encoded := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
	// Linux interface names are limited to 15 bytes. Full ownership metadata
	// is checked before reuse, so a truncated-name collision fails closed.
	return "wc" + encoded[:13], "wcap-" + encoded
}

func capabilityNetworkConfig(user, name, acl string) map[string]string {
	return map[string]string{
		capabilityOwnerKey:                     user,
		capabilityNameKey:                      name,
		"ipv4.address":                         "auto",
		"ipv4.dhcp":                            "true",
		"ipv4.firewall":                        "true",
		"ipv4.nat":                             "true",
		"ipv4.routing":                         "true",
		"ipv6.address":                         "none",
		"security.acls":                        acl,
		"security.acls.default.ingress.action": "drop",
		"security.acls.default.egress.action":  "allow",
	}
}

func checkCapabilityNetwork(network *api.Network, user, name, acl string) error {
	if !network.Managed || network.Type != networkType {
		return fmt.Errorf("capability network %q is not a managed bridge", network.Name)
	}
	for key, value := range capabilityNetworkConfig(user, name, acl) {
		if key == "ipv4.address" {
			ip, _, err := net.ParseCIDR(network.Config[key])
			if err != nil || ip.To4() == nil {
				return fmt.Errorf("capability network %q has no IPv4 subnet", network.Name)
			}
			continue
		}
		if network.Config[key] != value {
			return fmt.Errorf("capability network %q has incompatible %q configuration", network.Name, key)
		}
	}
	if network.Config["bridge.external_interfaces"] != "" {
		return fmt.Errorf("capability network %q has external bridge interfaces", network.Name)
	}
	for key := range network.Config {
		if strings.HasPrefix(key, "tunnel.") {
			return fmt.Errorf("capability network %q has a network tunnel", network.Name)
		}
	}
	return nil
}

func checkCapabilityACLOwner(acl *api.NetworkACL, user, name string) error {
	if acl.Config[capabilityOwnerKey] != user || acl.Config[capabilityNameKey] != name {
		return fmt.Errorf("capability ACL %q belongs to another runtime", acl.Name)
	}
	return nil
}

func checkCapabilityACL(acl *api.NetworkACL, user, name string, egress []api.NetworkACLRule) error {
	if err := checkCapabilityACLOwner(acl, user, name); err != nil {
		return err
	}
	if len(acl.Ingress) != 0 || len(acl.Egress) != len(egress) {
		return fmt.Errorf("capability ACL %q has unexpected rules", acl.Name)
	}
	for _, rule := range egress {
		if !slices.Contains(acl.Egress, rule) {
			return fmt.Errorf("capability ACL %q does not isolate the current Workshop subnets", acl.Name)
		}
	}
	return nil
}

// capabilityEgressRules denies direct access to every ordinary Workshop subnet,
// including workshops owned by other users. Explicit reverse-direction service
// connections use private native proxies rather than routing between bridges.
func capabilityEgressRules(network *api.Network) ([]api.NetworkACLRule, error) {
	var rules []api.NetworkACLRule
	for _, key := range []string{"ipv4.address", "ipv6.address"} {
		address := network.Config[key]
		if address == "" || address == "none" {
			continue
		}
		ip, subnet, err := net.ParseCIDR(address)
		if err != nil || (ip.To4() != nil) != (key == "ipv4.address") {
			return nil, fmt.Errorf("ordinary Workshop network %q has invalid %s %q", network.Name, key, address)
		}
		rules = append(rules, api.NetworkACLRule{
			Action:      "drop",
			Destination: subnet.String(),
			State:       "enabled",
		})
	}
	return rules, nil
}

// ensureCapabilityNetwork creates the ACL and bridge before attaching the NIC.
// Bridge ACLs do not filter intra-bridge traffic, so each capability has its own
// bridge. LXD accepts established/related replies before ingress drop and the
// explicit Workshop-subnet egress drops; remaining upstream/API egress is allowed.
func ensureCapabilityNetwork(conn lxd.InstanceServer, user, name string) (bool, error) {
	conn = conn.UseProject(api.ProjectDefaultName)
	for _, extension := range []string{"network_acl", "network_bridge_acl"} {
		if err := conn.CheckExtension(extension); err != nil {
			return false, fmt.Errorf("cannot isolate capability %q: %w", name, err)
		}
	}
	ordinary, _, err := conn.GetNetwork(networkName)
	if err != nil {
		return false, fmt.Errorf("cannot isolate capability %q from Workshop networks: %w", name, err)
	}
	egress, err := capabilityEgressRules(ordinary)
	if err != nil {
		return false, err
	}

	networkName, aclName := capabilityNetworkNames(user, name)
	acl, _, err := conn.GetNetworkACL(aclName)
	createdACL := false
	if api.StatusErrorCheck(err, http.StatusNotFound) {
		req := api.NetworkACLsPost{
			NetworkACLPost: api.NetworkACLPost{Name: aclName},
			NetworkACLPut: api.NetworkACLPut{
				Description: "Isolate a Workshop capability from unsolicited network access",
				Egress:      egress,
				Config: map[string]string{
					capabilityOwnerKey: user,
					capabilityNameKey:  name,
				},
			},
		}
		op, err := conn.CreateNetworkACL(req)
		if err == nil {
			err = op.Wait()
		}
		if err != nil {
			return false, err
		}
		createdACL = true
	} else if err != nil {
		return false, err
	} else if err := checkCapabilityACL(acl, user, name, egress); err != nil {
		return false, err
	}

	cleanupACL := func() {
		if !createdACL {
			return
		}
		op, err := conn.DeleteNetworkACL(aclName)
		if err == nil {
			err = op.Wait()
		}
		if err != nil {
			logger.Noticef("cannot clean up capability ACL %q: %v", aclName, err)
		}
	}

	network, _, err := conn.GetNetwork(networkName)
	if api.StatusErrorCheck(err, http.StatusNotFound) {
		req := api.NetworksPost{
			Name: networkName,
			Type: networkType,
			NetworkPut: api.NetworkPut{
				Description: "Private bridge for a Workshop capability",
				Config:      capabilityNetworkConfig(user, name, aclName),
			},
		}
		op, err := conn.CreateNetwork(req)
		if err == nil {
			err = op.Wait()
		}
		if err != nil {
			cleanupACL()
			return false, err
		}
		return true, nil
	}
	if err != nil {
		cleanupACL()
		return false, err
	}
	if err := checkCapabilityNetwork(network, user, name, aclName); err != nil {
		cleanupACL()
		return false, err
	}
	return false, nil
}

func removeCapabilityNetwork(conn lxd.InstanceServer, user, name string) error {
	conn = conn.UseProject(api.ProjectDefaultName)
	networkName, aclName := capabilityNetworkNames(user, name)
	network, _, err := conn.GetNetwork(networkName)
	if err == nil {
		if err := checkCapabilityNetwork(network, user, name, aclName); err != nil {
			return err
		}
		// A recoverable stash or the live instance still owns this network.
		if len(network.UsedBy) != 0 {
			return nil
		}
		op, err := conn.DeleteNetwork(networkName)
		if err == nil {
			err = op.Wait()
		}
		if err != nil {
			return err
		}
	} else if !api.StatusErrorCheck(err, http.StatusNotFound) {
		return err
	}

	acl, _, err := conn.GetNetworkACL(aclName)
	if api.StatusErrorCheck(err, http.StatusNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkCapabilityACLOwner(acl, user, name); err != nil {
		return err
	}
	if len(acl.UsedBy) != 0 {
		return nil
	}
	op, err := conn.DeleteNetworkACL(aclName)
	if err == nil {
		err = op.Wait()
	}
	return err
}

func (s *Backend) installCapabilityRuntimeToken(conn lxd.InstanceServer, instance string) error {
	fs, err := s.instanceFs(conn, instance)
	if err != nil {
		return err
	}
	defer fs.Close()
	return ensureCapabilityRuntimeToken(fs)
}

func ensureCapabilityRuntimeToken(fs fsutil.Fs) error {
	// This runs before starting the container, so capability processes cannot
	// swap ancestors between validation and atomic creation through LXD's FS.
	for dir := filepath.Dir(workshop.CapabilityRuntimeTokenGuestPath); dir != "/"; dir = filepath.Dir(dir) {
		info, err := fs.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("capability authentication parent %q is not a directory", dir)
		}
	}
	info, err := fs.Lstat(workshop.CapabilityRuntimeTokenGuestPath)
	if err == nil && !info.Mode().IsRegular() {
		return errors.New("capability authentication file is not a regular file")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := fs.Open(workshop.CapabilityRuntimeTokenGuestPath)
	if err == nil {
		token, err := workshop.ReadCapabilityRuntimeToken(file)
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		// Atomic replacement retains the token but restores LXD's root file
		// ownership and the read-only, whole-capability delivery permissions.
		return writeCapabilityRuntimeToken(fs, token)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	token, err := workshop.NewCapabilityRuntimeToken()
	if err != nil {
		return err
	}
	return writeCapabilityRuntimeToken(fs, token)
}

func writeCapabilityRuntimeToken(fs fsutil.Fs, token []byte) error {
	if err := fs.MkdirAll(filepath.Dir(workshop.CapabilityRuntimeTokenGuestPath), 0o755); err != nil {
		return err
	}
	return fs.AtomicWriteTo(bytes.NewReader(token), workshop.CapabilityRuntimeTokenGuestPath, 0o444)
}

// UpdateWorkshopFile updates only the last applied definition. In particular,
// changing a consumer's capabilities does not rebuild or restart that consumer.
func (s *Backend) UpdateWorkshopFile(ctx context.Context, name string, file *workshop.File) error {
	conn, err := s.LxdClient(ctx)
	if err != nil {
		return err
	}
	defer conn.Disconnect()
	return updateWorkshopFile(conn, ctx, name, file)
}

func updateWorkshopFile(conn lxd.InstanceServer, ctx context.Context, name string, file *workshop.File) error {
	pid, ok := ctx.Value(workshop.ContextProjectId).(string)
	if !ok {
		return fmt.Errorf("context key project-id not found")
	}
	if err := validateCapabilityContext(ctx); err != nil {
		return err
	}
	if file.Name != name {
		return fmt.Errorf("definition name %q does not match workshop %q", file.Name, name)
	}
	inst, etag, err := conn.GetInstance(InstanceName(name, pid))
	if err != nil {
		return err
	}
	if sdk.IsCapabilityProjectID(pid) {
		user, _ := ctx.Value(workshop.ContextUser).(string)
		if err := checkCapabilityInstance(inst, user, name); err != nil {
			return err
		}
	}
	data, err := yaml.Marshal(file)
	if err != nil {
		return err
	}
	if inst.Config[workshop.ConfigWorkshopFile] == string(data) {
		return nil
	}
	inst.Config[workshop.ConfigWorkshopFile] = string(data)
	op, err := conn.UpdateInstance(inst.Name, inst.Writable(), etag)
	if err == nil {
		err = op.WaitContext(ctx)
	}
	return err
}

// UpdateCapabilityRuntime publishes metadata after an in-place SDK update. It
// cannot change the actual base image; base migration requires a genuine image
// rebuild and the SDK save/restore hooks, with a full previous-instance stash.
func (s *Backend) UpdateCapabilityRuntime(ctx context.Context, name string, file *workshop.File, format sdk.Revision, image workshop.BaseImage) error {
	conn, err := s.LxdClient(ctx)
	if err != nil {
		return err
	}
	defer conn.Disconnect()
	return updateCapabilityRuntime(conn, ctx, name, file, format, image)
}

func updateCapabilityRuntime(conn lxd.InstanceServer, ctx context.Context, name string, file *workshop.File, format sdk.Revision, image workshop.BaseImage) error {
	if err := validateCapabilityContext(ctx); err != nil {
		return err
	}
	pid, _ := ctx.Value(workshop.ContextProjectId).(string)
	if !sdk.IsCapabilityProjectID(pid) {
		return fmt.Errorf("runtime metadata update requires a capability namespace")
	}
	user, _ := ctx.Value(workshop.ContextUser).(string)
	inst, etag, err := conn.GetInstance(InstanceName(name, pid))
	if err != nil {
		return err
	}
	if err := checkCapabilityInstance(inst, user, name); err != nil {
		return err
	}
	previous, err := workshopFile(inst.Config)
	if err != nil {
		return err
	}
	if file.Name != name {
		return fmt.Errorf("definition name %q does not match workshop %q", file.Name, name)
	}
	if file.Runtime != workshop.RuntimeLXDContainer || image.Runtime != workshop.RuntimeLXDContainer ||
		file.Base != previous.Base || image.Name != previous.Base ||
		image.Fingerprint != inst.Config[workshop.ConfigWorkshopBaseFingerprint] {
		return fmt.Errorf("capability %q base change requires an image rebuild", name)
	}
	data, err := yaml.Marshal(file)
	if err != nil {
		return err
	}
	inst.Config[workshop.ConfigWorkshopFile] = string(data)
	inst.Config[workshop.ConfigWorkshopSnapshotFormat] = format.String()
	// An in-place service runtime must not claim to be a reusable SDK snapshot.
	for key := range inst.Config {
		if strings.HasPrefix(key, "user.workshop.snapshot-") {
			delete(inst.Config, key)
		}
	}
	op, err := conn.UpdateInstance(inst.Name, inst.Writable(), etag)
	if err == nil {
		err = op.WaitContext(ctx)
	}
	return err
}
