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
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"

	"github.com/canonical/workshop/internal/workshop"
)

const (
	privateTunnelPrefix = "/run/workshop-cap-"
	privateTunnelSuffix = ".sock"
)

// TunnelSocketPath identifies the private host relay of one directed connection.
// The full digest includes the owner and both fully qualified endpoint refs, so
// providers and consumers independently regenerate the same path after restart.
// Only LXD creates or removes this root-owned socket; the daemon need not be root.
func TunnelSocketPath(user, connection string) string {
	digest := sha256.Sum256([]byte(user + "\x00" + connection))
	return privateTunnelPrefix + base64.RawURLEncoding.EncodeToString(digest[:]) + privateTunnelSuffix
}

func validateTunnelSocket(socket string) error {
	encoded := strings.TrimSuffix(strings.TrimPrefix(socket, privateTunnelPrefix), privateTunnelSuffix)
	digest, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(digest) != sha256.Size ||
		privateTunnelPrefix+base64.RawURLEncoding.EncodeToString(digest)+privateTunnelSuffix != socket {
		return fmt.Errorf("invalid private tunnel socket path %q", socket)
	}
	return nil
}

func validatePrivateTunnel(tunnel workshop.Tunnel) error {
	if err := validateTunnelSocket(tunnel.PrivateSocket); err != nil {
		return err
	}
	switch tunnel.Direction {
	case workshop.HostToWorkshop:
		if tunnel.Listen != (workshop.ProxyTarget{Address: tunnel.PrivateSocket, Protocol: "unix"}) {
			return errors.New("private tunnel provider must listen on its generated host socket")
		}
		if tunnel.Connect.Protocol != "tcp" && tunnel.Connect.Protocol != "unix" {
			return errors.New("private tunnels require stream endpoints")
		}
	case workshop.WorkshopToHost:
		if tunnel.Connect != (workshop.ProxyTarget{Address: tunnel.PrivateSocket, Protocol: "unix"}) {
			return errors.New("private tunnel consumer must connect to its generated host socket")
		}
		switch tunnel.Listen.Protocol {
		case "tcp":
			host, _, err := net.SplitHostPort(tunnel.Listen.Address)
			if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
				return errors.New("private tunnel consumer must listen on a loopback address")
			}
		case "unix":
		default:
			return errors.New("private tunnels require stream endpoints")
		}
	default:
		return errors.New("invalid private tunnel direction")
	}
	return nil
}

// prepareTunnelSockets validates the host namespace without creating, changing,
// or unlinking anything. LXD's root proxy alone owns the socket lifecycle. A
// guessed ordinary host-user proxy cannot traverse the socket's mode 0600.
func prepareTunnelSockets(tunnels []workshop.Tunnel) error {
	checkedRoot := false
	for _, tunnel := range tunnels {
		if tunnel.PrivateSocket == "" {
			continue
		}
		if err := validatePrivateTunnel(tunnel); err != nil {
			return err
		}
		if !checkedRoot {
			info, err := os.Lstat("/run")
			if err != nil {
				return err
			}
			if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0o022 != 0 {
				return errors.New("private tunnel host directory must be root-owned and not writable by other users")
			}
			checkedRoot = true
		}
		if err := checkTunnelSocketFile(tunnel.PrivateSocket); err != nil {
			return err
		}
	}
	return nil
}

func checkTunnelSocketFile(socket string) error {
	info, err := os.Lstat(socket)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if info.Mode()&os.ModeSocket == 0 || stat.Uid != 0 || stat.Gid != 0 || info.Mode().Perm() != 0o600 {
		return fmt.Errorf("private tunnel socket %q has an unsafe type, owner, or mode", socket)
	}
	return nil
}
