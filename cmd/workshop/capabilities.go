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
	"cmp"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/canonical/workshop/client"
	"github.com/canonical/workshop/cmd/internal/cmdutil"
)

// CmdCapabilities lists capabilities and their established workshop connections.
type CmdCapabilities struct {
	cmdutil.ColorMixin
	root      *CmdRoot
	global    bool
	noHeaders bool
}

// Command returns the capability listing command.
func (c *CmdCapabilities) Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "capabilities",
		Args:    cobra.ExactArgs(0),
		Short:   "List project capabilities and their connections",
		GroupID: GrpExplore,
		Long: `
This command lists capabilities referenced by the last successfully applied
workshop definitions in the current project, or the project selected with
"--project". Unapplied definition edits do not change this list.

Each connection row shows an actual established service connection between a
capability and a workshop, not merely a declared reference. Workshop names are
included in the plug and slot endpoints. Capabilities without such connections
are shown with dashes; capability-local secret grants are not listed.

The "--global" option lists capabilities across all projects belonging to the
authenticated user, without requiring a current project directory. It includes
capabilities referenced by stopped workshops and capabilities without service
connections, and adds a project column for connected workshops.
`,
		Example: `
List capabilities referenced by applied workshop definitions in this project:
$ workshop capabilities

List capabilities for a different project:
$ workshop --project /path/to/project capabilities

List your capabilities across all projects, including unconnected capabilities:
$ workshop capabilities --global`,
		RunE: c.Run,
	}

	cmd.Flags().BoolVar(&c.global, "global", false, "List capabilities across all projects belonging to the authenticated user.")
	cmd.Flags().BoolVar(&c.noHeaders, "no-headers", false, "Hide table headers.")

	return cmd
}

// Run lists the selected capabilities and their established service connections.
func (c *CmdCapabilities) Run(cmd *cobra.Command, _ []string) error {
	if cmd.Parent().Flag("project").Changed && cmd.Flag("global").Changed {
		return fmt.Errorf(`cannot list capabilities: "--project" incompatible with "--global"`)
	}

	cli, err := c.root.client()
	if err != nil {
		return err
	}

	var opts *client.CapabilityOptions
	if !c.global {
		project, err := cli.Project(c.root.project())
		if err != nil {
			return err
		}
		opts = &client.CapabilityOptions{ProjectId: project.Id}
	}

	capabilities, err := cli.Capabilities(opts)
	if err != nil {
		return err
	}
	if len(capabilities) == 0 {
		return nil
	}

	var rows []capabilityRow
	needProjects := false
	for _, capability := range capabilities {
		if len(capability.Connections) == 0 {
			rows = append(rows, capabilityRow{
				name: capability.Name, project: "-", interfaceName: "-", plug: "-", slot: "-",
			})
			continue
		}
		needProjects = c.global
		for _, connection := range capability.Connections {
			projectID := connection.Plug.ProjectId
			if connection.Plug.Capability != "" {
				projectID = connection.Slot.ProjectId
			}
			rows = append(rows, capabilityRow{
				name:          capability.Name,
				projectID:     projectID,
				project:       projectID,
				interfaceName: connection.Interface,
				plug:          connection.Plug.String(),
				slot:          connection.Slot.String(),
			})
		}
	}

	if needProjects {
		projects, err := cli.Projects()
		if err != nil {
			return err
		}
		paths := make(map[string]string, len(projects))
		for _, project := range projects {
			if path := cmdutil.ContractHome(project.Path); path != "" && path != "-" {
				paths[project.Id] = path
			}
		}
		for i := range rows {
			if path, ok := paths[rows[i].projectID]; ok {
				rows[i].project = path
			}
		}
	}

	slices.SortFunc(rows, compareCapabilityRows)

	w := tabWriter()
	if !c.noHeaders {
		esc := c.GetEscapes()
		if c.global {
			fmt.Fprintf(w, "%sCAPABILITY\tPROJECT\tINTERFACE\tPLUG\tSLOT%s\n", esc.Bold, esc.End)
		} else {
			fmt.Fprintf(w, "%sCAPABILITY\tINTERFACE\tPLUG\tSLOT%s\n", esc.Bold, esc.End)
		}
	}
	for _, row := range rows {
		if c.global {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", row.name, row.project, row.interfaceName, row.plug, row.slot)
		} else {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", row.name, row.interfaceName, row.plug, row.slot)
		}
	}
	return w.Flush()
}

type capabilityRow struct {
	name          string
	projectID     string
	project       string
	interfaceName string
	plug          string
	slot          string
}

func compareCapabilityRows(a, b capabilityRow) int {
	if n := cmp.Compare(a.name, b.name); n != 0 {
		return n
	}
	if n := cmp.Compare(a.project, b.project); n != 0 {
		return n
	}
	if n := cmp.Compare(a.projectID, b.projectID); n != 0 {
		return n
	}
	if n := cmp.Compare(a.interfaceName, b.interfaceName); n != 0 {
		return n
	}
	if n := cmp.Compare(a.plug, b.plug); n != 0 {
		return n
	}
	return cmp.Compare(a.slot, b.slot)
}
