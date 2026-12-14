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

package main

import (
	"strings"

	"github.com/canonical/workshop/client"
)

func connectionEndpoints(cli *client.Client, root *CmdRoot, args []string, defaultSlot bool) (*client.PlugRef, *client.SlotRef, error) {
	plug, err := client.ParseShortPlugRef(args[0])
	if err != nil {
		return nil, nil, err
	}
	slot := &client.SlotRef{}
	if len(args) > 1 {
		if strings.HasPrefix(args[1], ":") {
			slot = &client.SlotRef{Workshop: plug.Workshop, Capability: plug.Capability, Sdk: "system", Name: args[1][1:]}
		} else {
			slot, err = client.ParseShortSlotRef(args[1])
			if err != nil {
				slot, err = client.ParseSlotSdkRef(args[1])
			}
			if err != nil {
				return nil, nil, err
			}
		}
	} else if defaultSlot {
		slot = &client.SlotRef{Workshop: plug.Workshop, Capability: plug.Capability, Sdk: "system", Name: plug.Name}
	}

	if plug.Capability == "" || (slot.Capability == "" && slot.Workshop != "") {
		project, err := cli.Project(root.project())
		if err != nil {
			return nil, nil, err
		}
		if plug.Capability == "" {
			plug.ProjectId = project.Id
		}
		if slot.Capability == "" && slot.Workshop != "" {
			slot.ProjectId = project.Id
		}
	}
	return plug, slot, nil
}

func compatibleEndpointScope(plug client.Plug, slot client.Slot) bool {
	if plug.Capability != "" || slot.Capability != "" {
		if plug.Capability == slot.Capability {
			return plug.Capability != ""
		}
		return (plug.Capability == "" || slot.Capability == "") && plug.Interface == "tunnel"
	}
	return plug.ProjectId == slot.ProjectId && plug.Workshop == slot.Workshop
}

func connectionCompletionScope(cli *client.Client, root *CmdRoot, args []string, toComplete string) (*client.ConnectionOptions, error) {
	endpoint := toComplete
	if len(args) > 0 {
		endpoint = args[0]
	}
	parts := strings.SplitN(endpoint, "/", 3)
	if len(parts) == 3 && parts[0] == "capability" && parts[1] != "" {
		return &client.ConnectionOptions{Capability: parts[1], All: true}, nil
	}
	project, err := cli.Project(root.project())
	if err != nil {
		return nil, err
	}
	return &client.ConnectionOptions{ProjectId: project.Id, All: true}, nil
}
