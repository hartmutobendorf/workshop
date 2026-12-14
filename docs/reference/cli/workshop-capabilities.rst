.. _ref_workshop_capabilities:


.. meta::
   :description: Reference documentation for the 'workshop capabilities' command

workshop capabilities
---------------------

List project capabilities and their connections.

.. rubric:: Usage

.. code-block:: console

   $ workshop capabilities [flags]

.. rubric:: Description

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

.. rubric:: Examples

List capabilities referenced by applied workshop definitions in this project:

.. code-block:: console

   $ workshop capabilities

List capabilities for a different project:

.. code-block:: console

   $ workshop --project /path/to/project capabilities

List your capabilities across all projects, including unconnected capabilities:

.. code-block:: console

   $ workshop capabilities --global


.. rubric:: Flags

--global

   List capabilities across all projects belonging to the authenticated user.

--no-headers

   Hide table headers.

