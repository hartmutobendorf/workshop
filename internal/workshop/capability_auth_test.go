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

package workshop_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"

	"gopkg.in/check.v1"

	"github.com/canonical/workshop/internal/workshop"
)

type capabilityTokenSuite struct{}

var _ = check.Suite(&capabilityTokenSuite{})

// TestRuntimeTokenIsHeaderSafe checks that issued authentication material is a
// canonical encoding of 256 bits, without whitespace or binary header bytes.
func (capabilityTokenSuite) TestRuntimeTokenIsHeaderSafe(c *check.C) {
	token, err := workshop.NewCapabilityRuntimeToken()
	c.Assert(err, check.IsNil)
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(string(token))
	c.Assert(err, check.IsNil)
	c.Check(len(decoded), check.Equals, 32)
	parsed, err := workshop.ReadCapabilityRuntimeToken(bytes.NewReader(token))
	c.Assert(err, check.IsNil)
	c.Check(parsed, check.DeepEquals, token)
}

// TestRuntimeTokenRejectsMalformed checks that a truncated, noncanonical or
// header-unsafe file cannot authorize a capability or disclose its contents.
func (capabilityTokenSuite) TestRuntimeTokenRejectsMalformed(c *check.C) {
	for _, token := range []string{"", strings.Repeat("A", 42), strings.Repeat("A", 44), strings.Repeat("A", 42) + "B", strings.Repeat("A", 42) + "\n", strings.Repeat("A", 42) + "\r", strings.Repeat("A", 21) + "\n" + strings.Repeat("A", 21)} {
		_, err := workshop.ReadCapabilityRuntimeToken(strings.NewReader(token))
		c.Assert(errors.Is(err, workshop.ErrInvalidCapabilityRuntimeToken), check.Equals, true)
		c.Check(err.Error(), check.Equals, "invalid capability runtime authentication material")
	}
}

// TestRuntimeTokenBoundsServiceFileRead checks that a capability-controlled file
// cannot turn authentication into an unbounded allocation or full-file read.
func (capabilityTokenSuite) TestRuntimeTokenBoundsServiceFileRead(c *check.C) {
	reader := strings.NewReader(strings.Repeat("A", 4096))
	_, err := workshop.ReadCapabilityRuntimeToken(reader)
	c.Check(errors.Is(err, workshop.ErrInvalidCapabilityRuntimeToken), check.Equals, true)
	c.Check(reader.Len(), check.Equals, 4096-44)
}
