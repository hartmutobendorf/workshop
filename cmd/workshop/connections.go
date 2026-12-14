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
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/canonical/x-go/i18n"
	"github.com/spf13/cobra"

	"github.com/canonical/workshop/client"
	"github.com/canonical/workshop/cmd/internal/cmdutil"
	"github.com/canonical/workshop/internal/sdk"
)

type CmdConnections struct {
	cmdutil.ColorMixin
	root      *CmdRoot
	all       bool
	noHeaders bool
}

func (c *CmdConnections) Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "connections [<WORKSHOP>|capability/<NAME>]",
		Args:    cobra.MaximumNArgs(1),
		Short:   "List interface connections",
		GroupID: GrpConnect,
		Long: `
This command lists the connections between interface plugs and slots
for the entire project or a single workshop within it.
Each line represents a connection between a plug and a slot via an interface;
additional notes, including specific plug bindings, are provided as needed.


Notes:

- The output lists connections created with "workshop connect" as "manual".

- The "--all" option needn't be used with an argument;
  if a workshop is supplied, disconnected plugs are also listed.

- Use capability/<NAME> to list that user's capability endpoints, including
  disconnected secret plugs that can be authorized with "workshop connect".
`,
		Example: `
List connections for the workshop "nimble" in the current project directory:
$ workshop connections nimble

List connections for all workshops in the current project directory:
$ workshop connections`,
		RunE:              c.Run,
		ValidArgsFunction: c.complete,
	}

	cmd.Flags().BoolVar(&c.all, "all", false, "Include disconnected plugs in the output.")
	cmd.Flags().BoolVar(&c.noHeaders, "no-headers", false, "Hide table headers.")

	return cmd
}

func (c *CmdConnections) complete(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	cli, err := c.root.noRetryClient()
	if err != nil {
		cobra.CompDebugln(err.Error(), false)
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	project, err := cli.Project(c.root.project())
	if err != nil {
		cobra.CompDebugln(err.Error(), false)
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, directive := completeWorkshopNames(cli, project, args, []string{"Ready", "Waiting", "Stopped"})
	connections, err := cli.Connections(&client.ConnectionOptions{ProjectId: project.Id, All: true})
	if err != nil {
		cobra.CompDebugln(err.Error(), false)
		return names, directive
	}
	addCapability := func(name string) {
		if name != "" && !slices.Contains(names, "capability/"+name) {
			names = append(names, "capability/"+name)
		}
	}
	for _, plug := range connections.Plugs {
		addCapability(plug.Capability)
	}
	for _, slot := range connections.Slots {
		addCapability(slot.Capability)
	}
	return names, directive
}

func isDefaultSystemSlot(slot client.Slot) bool {
	return sdk.IsSystem(slot.Sdk) && slot.Interface == slot.Name
}

func endpoint(workshop, sdkName, name string) string {
	return workshop + "/" + sdkName + ":" + name
}

type connection struct {
	slot          string
	plug          string
	interfaceName string
	manual        bool
	bind          string
	bindIdx       int
}

func (cn connection) String() string {
	opts := []string{}
	if cn.manual {
		opts = append(opts, "manual")
	}
	if cn.bind != "" && cn.bindIdx > 0 {
		opts = append(opts, fmt.Sprintf("bind.%d", cn.bindIdx))
	}
	return cmdutil.EmptyDash(strings.Join(opts, ","))
}

type byConnectionData []connection

func (b byConnectionData) Len() int      { return len(b) }
func (b byConnectionData) Swap(i, j int) { b[i], b[j] = b[j], b[i] }
func (b byConnectionData) Less(i, j int) bool {
	iCon, jCon := b[i], b[j]
	if iCon.interfaceName != jCon.interfaceName {
		return iCon.interfaceName < jCon.interfaceName
	}
	if iCon.plug != jCon.plug {
		return iCon.plug < jCon.plug
	}
	return iCon.slot < jCon.slot
}

func maybeBound(plug client.PlugRef, plugs []client.Plug) string {
	var bind string

	// check if this plug is bound to
	idx := slices.IndexFunc(plugs, func(p client.Plug) bool {
		return p.Ref() == plug
	})
	if idx != -1 {
		info := plugs[idx]
		if info.Bind != nil {
			bind = info.Bind.String()
			return bind
		}
	}

	// check if other plugs are bound to this one
	idx = slices.IndexFunc(plugs, func(p client.Plug) bool {
		if p.Bind != nil {
			return *p.Bind == plug
		}
		return false
	})
	if idx != -1 {
		bind = plug.String()
		return bind
	}

	// not bound or bound to
	return ""
}

func (c *CmdConnections) Run(cmd *cobra.Command, av []string) error {
	cli, err := c.root.client()
	if err != nil {
		return err
	}

	opts := &client.ConnectionOptions{All: c.all}
	if len(av) > 0 {
		if c.all {
			return fmt.Errorf("cannot use --all with workshop name")
		}
		opts.All = true
		if name, capability := strings.CutPrefix(av[0], "capability/"); capability {
			if name == "" || strings.Contains(name, "/") {
				return fmt.Errorf("invalid capability reference %q", av[0])
			}
			opts.Capability = name
		} else {
			opts.Workshop = av[0]
		}
	}
	if opts.Capability == "" {
		project, err := cli.Project(c.root.project())
		if err != nil {
			return err
		}
		opts.ProjectId = project.Id
	}
	c.all = opts.All
	connections, err := cli.Connections(opts)
	if err != nil {
		return err
	}

	if len(connections.Plugs) == 0 && len(connections.Slots) == 0 {
		return nil
	}

	annotatedConns := make([]connection, 0, len(connections.Established)+len(connections.Undesired))
	for _, conn := range connections.Established {
		annotatedConns = append(annotatedConns, connection{
			plug:          conn.Plug.String(),
			slot:          conn.Slot.String(),
			manual:        conn.Manual,
			interfaceName: conn.Interface,
			bind:          maybeBound(conn.Plug, connections.Plugs),
		})
	}

	for _, plug := range connections.Plugs {
		if len(plug.Connections) == 0 && c.all {
			bind := maybeBound(plug.Ref(), connections.Plugs)
			annotatedConns = append(annotatedConns, connection{
				plug:          plug.Ref().String(),
				slot:          "-",
				interfaceName: plug.Interface,
				bind:          bind,
			})
		}
	}
	for _, slot := range connections.Slots {
		if isDefaultSystemSlot(slot) {
			// displaying unconnected system snap slots is boring,
			// unless explicitly asked to show them
			continue
		}
		if len(slot.Connections) == 0 && c.all {
			annotatedConns = append(annotatedConns, connection{
				plug:          "-",
				slot:          slot.Ref().String(),
				interfaceName: slot.Interface,
			})
		}
	}

	if len(annotatedConns) == 0 {
		return nil
	}

	sort.Sort(byConnectionData(annotatedConns))

	w := tabWriter()
	if !c.noHeaders {
		esc := c.GetEscapes()
		fmt.Fprintln(w, esc.Bold+i18n.G("INTERFACE\tPLUG\tSLOT\tNOTES")+esc.End)
	}
	for _, note := range annotatedConns {
		// find the plug that the current connection is bound to
		idx := slices.IndexFunc(annotatedConns, func(c connection) bool { return c.plug != "" && note.bind != "" && c.plug == note.bind })
		note.bindIdx = idx + 1
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", note.interfaceName, note.plug, note.slot, note)
	}
	w.Flush()

	return nil
}
