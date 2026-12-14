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

package workshop

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

// CapabilityRuntimeTokenGuestPath is readable only within the capability's
// filesystem, never through a consuming workshop's service connection.
const CapabilityRuntimeTokenGuestPath = "/var/lib/workshop/capability-auth"

// CapabilityRuntimeAuthHeader authenticates capability callbacks over the
// existing socket-activated, owner-scoped untrusted transport.
const CapabilityRuntimeAuthHeader = "capability-runtime-auth"

// ErrInvalidCapabilityRuntimeToken indicates malformed authentication material
// without including its contents in the error.
var ErrInvalidCapabilityRuntimeToken = errors.New("invalid capability runtime authentication material")

// NewCapabilityRuntimeToken returns header-safe random authentication material
// for a capability's private root filesystem. It is not a host keyring value,
// SDK artifact or definition/state field.
func NewCapabilityRuntimeToken() ([]byte, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, fmt.Errorf("cannot create capability runtime authentication material: %w", err)
	}
	token := make([]byte, base64.RawURLEncoding.EncodedLen(len(random)))
	base64.RawURLEncoding.Encode(token, random[:])
	return token, nil
}

// ReadCapabilityRuntimeToken reads only the fixed-size encoding plus one byte,
// rejecting missing, malformed or oversized material without disclosing it.
func ReadCapabilityRuntimeToken(reader io.Reader) ([]byte, error) {
	var token [44]byte
	n, err := io.ReadFull(reader, token[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("cannot read capability runtime authentication material: %w", err)
	}
	if n != 43 {
		return nil, ErrInvalidCapabilityRuntimeToken
	}
	var decoded [32]byte
	if n, err := base64.RawURLEncoding.Strict().Decode(decoded[:], token[:n]); err != nil || n != len(decoded) {
		return nil, ErrInvalidCapabilityRuntimeToken
	}
	return token[:n], nil
}
