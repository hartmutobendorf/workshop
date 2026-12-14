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
	"maps"
	"slices"

	"github.com/spf13/cobra"

	"github.com/canonical/workshop/client"
)

type CmdConnect struct {
	waitMixin
	root *CmdRoot
}

func (c *CmdConnect) Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "connect <WORKSHOP>/<SDK>:<PLUG> [<WORKSHOP>/<SDK>][:<SLOT>]",
		Args:    cobra.RangeArgs(1, 2),
		Short:   "Connect a plug to a slot",
		GroupID: GrpConnect,
		Long: `
This command connects a plug to a target slot
that is specified as the second argument or deduced from the context.

- If the second argument is omitted entirely, the target is assumed to be
  <WORKSHOP>/system:<PLUG>; <WORKSHOP> and <PLUG> come from the first argument.

- If the second argument only names the slot itself, the target is
  <WORKSHOP>/system:<SLOT>; <WORKSHOP> comes from the first argument.

- If the second argument omits the <SLOT> name,
  the target slot is the one that uses the same interface as the <PLUG>,
  regardless of the slot's name. However, if there are several slots
  that use the same interface, the command fails.

- If the target slot is compatible with the plug, the command attempts
  to connect them and returns the result.

- Capability endpoints use capability/<NAME>/<SDK>:<PLUG OR SLOT>.
  An omitted target or a :<SLOT> target stays inside that capability.
  Cross-container service connections require a declared capability relationship.


  Notes:

- To be compatible, the plug and the slot must use the same interface.

- Multiple plugs can be connected to the same slot, but not vice versa.

- The "workshop connections" output will list the connection as "manual".
`,
		Example: `
Connect the "mod-cache" mount interface plug of the "go" SDK
under the "nimble" workshop in the current project directory:
$ workshop connect nimble/go:mod-cache :mount

A full version of the command that also lists the target SDK ("system"):
$ workshop connect nimble/go:mod-cache nimble/system:mount`,
		RunE:              c.Run,
		ValidArgsFunction: c.complete,
	}

	cmd.PersistentFlags().BoolVar(&c.NoWait, "no-wait",
		false,
		"Return the change ID, don't wait for the operation to finish.")

	return cmd
}

func (c *CmdConnect) Run(cmd *cobra.Command, av []string) error {
	cli, err := c.root.client()
	if err != nil {
		return err
	}

	plugRef, slotRef, err := connectionEndpoints(cli, c.root, av, true)
	if err != nil {
		return err
	}
	if plugRef.Capability == "" && slotRef.Capability == "" &&
		(plugRef.ProjectId != slotRef.ProjectId || plugRef.Workshop != slotRef.Workshop) {
		return fmt.Errorf("cannot connect plugs and slots across different workshops")
	}

	changeId, err := cli.Connect(*plugRef, *slotRef)
	if err != nil {
		return err
	}

	if _, err := c.wait(cli, changeId); err != nil {
		if err == errNoWait {
			return nil
		}
		return err
	}

	return nil
}

func (c *CmdConnect) complete(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	cli, err := c.root.noRetryClient()
	if err != nil {
		cobra.CompDebugln(err.Error(), false)
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	opts, err := connectionCompletionScope(cli, c.root, args, toComplete)
	if err != nil {
		cobra.CompDebugln(err.Error(), false)
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	connections, err := cli.Connections(opts)
	if err != nil {
		cobra.CompDebugln(err.Error(), false)
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// Create map of endpoint string and associated plugs
	disconnectedPlugs := make(map[string]client.Plug)
	for _, plug := range connections.Plugs {
		if len(plug.Connections) == 0 {
			plugString := plug.Ref().String()
			disconnectedPlugs[plugString] = plug
		}
	}

	var completions []string
	switch len(args) {
	case 0:
		// No arguments, show list of plugs
		completions = slices.Collect(maps.Keys(disconnectedPlugs))
	case 1:
		plug, ok := disconnectedPlugs[args[0]]
		if !ok {
			break
		}
		for _, slot := range connections.Slots {
			if plug.Interface == slot.Interface && compatibleEndpointScope(plug, slot) {
				completions = append(completions, slot.Ref().String())
			}
		}
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}
