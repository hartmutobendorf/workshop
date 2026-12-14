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

package sdk

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// CapabilityProjectID identifies a user's capability runtime namespace. It is
// deliberately not a software project ID. The namespace distinguishes endpoint
// identities; callers must separately authenticate its owner.
func CapabilityProjectID(user string) string {
	digest := sha256.Sum256([]byte(user))
	return "cap" + hex.EncodeToString(digest[:8])
}

// IsCapabilityProjectID reports whether id belongs to the reserved capability
// namespace. Recognizing the namespace does not authenticate its owner.
func IsCapabilityProjectID(id string) bool {
	if len(id) != len("cap")+16 || !strings.HasPrefix(id, "cap") {
		return false
	}
	for _, c := range id[len("cap"):] {
		if !('0' <= c && c <= '9') && !('a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}
