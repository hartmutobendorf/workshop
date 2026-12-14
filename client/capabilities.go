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

package client

import "net/url"

// Capability describes a named capability and its established workshop connections.
type Capability struct {
	Name        string       `json:"name"`
	Connections []Connection `json:"connections"`
}

// CapabilityOptions selects capabilities by consuming software project.
// An empty ProjectId selects all capabilities owned by the authenticated user.
type CapabilityOptions struct {
	ProjectId string
}

// Capabilities returns the authenticated user's capabilities and workshop connections.
func (client *Client) Capabilities(opts *CapabilityOptions) ([]Capability, error) {
	var capabilities []Capability
	query := url.Values{}
	if opts != nil && opts.ProjectId != "" {
		query.Set("project-id", opts.ProjectId)
	}
	_, err := client.doSync("GET", "/v1/capabilities", query, nil, nil, &capabilities)
	return capabilities, err
}
