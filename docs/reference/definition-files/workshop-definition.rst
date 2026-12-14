.. _ref_workshop_definition:

.. meta::
   :description: Reference for the workshop.yaml definition file. Covers
                 filename conventions, top-level fields, nested structures,
                 interface attributes, the JSON Schema, and worked examples.

Workshop definition
===================

A *workshop definition* is the YAML file
that |ws_markup| reads to launch and refresh a workshop.
It names the base image, lists the SDKs to install,
declares separately running capabilities and plug/slot connections,
and records reusable shell actions.
The file is authored by the workshop's user.


Filename and location
---------------------

A project may store a single workshop definition at its root,
or several under :file:`.workshop/`.

- A single workshop: :file:`workshop.yaml` or :file:`.workshop.yaml`
  in the project directory.

- Multiple workshops: :file:`.workshop/<NAME>.yaml`, one file per workshop.
  The :samp:`<NAME>` part of the filename
  must equal the workshop's :samp:`name` field.

- A workshop name must start with a lowercase letter
  and may contain lowercase letters, digits, and hyphens between them.
  Up to 40 characters.


Top-level fields
----------------

.. list-table::
   :header-rows: 1
   :width: 95
   :widths: 2 1 6

   * - Key
     - Value
     - Description

   * - :samp:`name` (required)
     - string
     - Workshop identifier. Subject to the naming rules above.
       Must match the filename when the definition is under :file:`.workshop/`.

   * - :samp:`base` (required)
     - string
     - Base operating system image.
       One of :samp:`ubuntu@20.04`, :samp:`ubuntu@22.04`,
       :samp:`ubuntu@24.04`, or :samp:`ubuntu@26.04`.

       SDKs that declare a :samp:`base` must use the same value;
       SDKs without a :samp:`base` are accepted on any workshop.

   * - :samp:`runtime`
     - string
     - Type of sandboxing to use to run the workshop.
       One of :samp:`lxd-container` or :samp:`lxd-vm`.

   * - :samp:`cpus`
     - integer
     - Number of CPUs available to the workshop.
       Virtual machine workshops are given 2 by default;
       containers have no restrictions.

       |ws_markup| may increase this number
       if it determines that more are needed.

   * - :samp:`memory`
     - string
     - Amount of memory available to the workshop.
       Virtual machine workshops are given :samp:`4GiB` by default;
       containers have no restrictions.
       The minimum is :samp:`256MiB` for containers
       and :samp:`512MiB` for virtual machines.

   * - :samp:`disk`
     - string
     - Size of the workshop's root disk.
       Virtual machine workshops are given :samp:`10GiB` by default;
       containers are limited only by the storage pool.
       The minimum is :samp:`2GiB` for containers
       and :samp:`10GiB` for virtual machines.

       For virtual machine workshops,
       the disk is fixed at :samp:`10GiB` during :samp:`setup-base` hooks,
       and expanded once they complete.
       This allows |ws_markup| to snapshot the results of :samp:`setup-base`
       and reuse them when launching a workshop with a smaller disk.

   * - :samp:`sdks`
     - array
     - Ordered list of SDK entries.
       Each entry references an existing SDK and configures it for the workshop.
       The system SDK is installed first implicitly and is not required here.
       See :ref:`ref_workshop_definition_sdk_entry`.

   * - :samp:`capabilities`
     - array
     - Explicitly named, user-owned service containers required by this workshop.
       Their SDKs run separately rather than being installed in this workshop.
       See :ref:`ref_workshop_definition_capability_entry`.

   * - :samp:`connections`
     - array
     - Explicit connections between plugs and slots,
       applied on top of |ws_markup|'s auto-connect logic.
       See :ref:`ref_workshop_definition_connection_entry`.

   * - :samp:`actions`
     - object
     - Named shell scripts available via :command:`workshop run`.
       See :ref:`ref_workshop_definition_action_entry`.


Nested structures
-----------------

.. _ref_workshop_definition_sdk_entry:

SDK entry
~~~~~~~~~

Each item in :samp:`sdks` is an object with these fields:

.. list-table::
   :header-rows: 1
   :width: 95
   :widths: 2 1 6

   * - Key
     - Value
     - Description

   * - :samp:`name` (required)
     - string
     - SDK identifier. The underlying name must contain
       at least one lowercase letter and may consist of
       lowercase letters, digits, and hyphens between them.
       :samp:`agent` is reserved.

       Use a prefix to select the source:

       - no prefix: an SDK from the SDK Store (default).
       - :samp:`try-<NAME>`:
         a locally tried SDK in the :ref:`try area <ref_sdkcraft_try>`.

       - :samp:`project-<NAME>`:
         an in-project SDK defined under :file:`.workshop/<NAME>/`.

       - :samp:`system`:
         the built-in system SDK; listing it explicitly is rarely needed.

       The fully prefixed name is at most 40 characters without a prefix,
       44 with :samp:`try-`, and 48 with :samp:`project-`.

   * - :samp:`channel`
     - string
     - Store channel from which to retrieve the SDK
       at :ref:`launch <ref_workshop_launch>`
       and :ref:`refresh <ref_workshop_refresh>`.
       Uses the `snap channel format <https://snapcraft.io/docs/channels/>`__:
       :samp:`<TRACK>/<RISK>/<BRANCH>`,
       with all three parts optional except that at least one must be present.

       Default: :samp:`latest/stable`.
       Has no effect for :samp:`try-`, :samp:`project-`, and :samp:`system` SDKs,
       but must still be well formed.

       .. note::

          Quote channel values in YAML when they look numeric
          (for example, :samp:`channel: "1.27"`)
          to avoid type coercion.

   * - :samp:`plugs`
     - object
     - Plug bindings or additional plug definitions grafted onto the SDK
       by this workshop.
       See :ref:`ref_workshop_definition_plug_slot`
       and :ref:`ref_workshop_definition_interfaces`.

   * - :samp:`slots`
     - object
     - Additional slot definitions grafted onto the SDK by this workshop.
       Each entry specifies the :samp:`interface`
       and any interface-specific attributes.
       See :ref:`ref_workshop_definition_interfaces`.


.. _ref_workshop_definition_capability_entry:

Capability entry
~~~~~~~~~~~~~~~~

Each item in :samp:`capabilities` declares one LXD container:

.. list-table::
   :header-rows: 1
   :width: 95
   :widths: 2 1 6

   * - Key
     - Value
     - Description

   * - :samp:`name` (required)
     - string
     - Explicit instance name, using the workshop naming rules.
       Names must be unique within the definition.
       The same host user's projects share this instance only when they
       declare the same name and an agreeing recipe.
       A different name creates a separate instance, even with identical SDKs.
       Other host users have separate instances and credential contexts.

   * - :samp:`base` (required)
     - string
     - Capability base image, using the supported workshop base values.
       This must be explicit; it is not inherited from the consumer.

   * - :samp:`sdks` (required)
     - array
     - Capability-local SDK entries, using the ordinary source prefixes,
       channels, plugs, slots, and local bindings described above.
       At least one regular SDK is required. The system SDK is implicit;
       list it to add local secret selectors or other endpoints.
       The sketch SDK is not supported.

   * - :samp:`connections`
     - array
     - Connections within the capability, using :samp:`<SDK>:<ENDPOINT>`.
       Capability-qualified references are not permitted here.
       Interface policy still applies: declaring a secret connection does
       not authorize it.

Capabilities do not accept :samp:`runtime`, resource settings,
:samp:`actions`, or nested :samp:`capabilities`.
They always use containers and do not inherit the consuming project's mount,
home directory, SDK set, or interfaces.
Bindings remain local to one runtime; use a connection, not a binding,
to connect a consumer to a capability.

Declarations sharing a name must agree on base, SDK source and channel,
capability-side endpoint additions, local connections, and credential selectors.
Equivalent channel, interface attribute, and secret-selector defaults are
normalized before comparison. For example, tunnel endpoints written as
:samp:`8080`, :samp:`localhost:8080`, and :samp:`127.0.0.1:8080/tcp` agree.
The relative order of regular SDKs is significant because their setup hooks
run sequentially; moving the implicit system SDK entry does not change it.
Project-local SDKs include their absolute source location in this comparison;
two projects' :samp:`project-service` entries are not automatically the same source.
A conflicting launch or refresh fails without changing the existing shared service.
Use another capability name for a deliberately different recipe while other
workshops still declare the original one.


.. _ref_workshop_definition_plug_slot:

Plug or slot entry (under an SDK)
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

Each plug under an SDK is either an inline plug definition
or a binding to another plug.
Slots under an SDK are always inline slot definitions;
slots cannot be bound.

.. list-table::
   :header-rows: 1
   :width: 95
   :widths: 2 1 6

   * - Key
     - Value
     - Description

   * - :samp:`interface`
     - string
     - Required for an inline plug definition; identifies the interface
       (for example, :samp:`mount`, :samp:`tunnel`).
       See :ref:`ref_workshop_definition_interfaces`
       for the attributes each interface accepts.

   * - :samp:`bind`
     - string
     - Reference to a target plug, in the form :samp:`<SDK>:<PLUG>`.
       The :samp:`<SDK>` part must name a non-system SDK,
       since bound plugs cannot target the system SDK.

       A bound plug must not carry any other attributes,
       cannot belong to the system SDK, cannot chain
       (bind to a plug that is itself bound),
       and cannot also appear in :samp:`connections`.

   * - any interface attribute
     - varies
     - Inline plug definitions accept the attributes
       documented under :ref:`ref_workshop_definition_interfaces`.


.. _ref_workshop_definition_connection_entry:

Connection entry
~~~~~~~~~~~~~~~~

Each item in :samp:`connections` links a plug to a slot of the same interface:

.. list-table::
   :header-rows: 1
   :width: 95
   :widths: 2 1 6

   * - Key
     - Value
     - Description

   * - :samp:`plug` (required)
     - string
     - Plug reference, in the form :samp:`<SDK>:<PLUG>`.
       The :samp:`<SDK>` part may be empty (for example, :samp:`:ssh-agent`)
       to refer to the system SDK.
       The referenced SDK must appear in :samp:`sdks` or be implicit
       (:samp:`system`, :samp:`sketch`).

   * - :samp:`slot` (required)
     - string
     - Slot reference, in the form :samp:`<SDK>:<SLOT>`.
       Same rules as :samp:`plug`.


A plug that has a :samp:`bind` set under its SDK entry
cannot also be listed in :samp:`connections`.

A consumer can select a declared capability endpoint with
:samp:`capability/<NAME>/<SDK>:<ENDPOINT>` in either :samp:`plug` or :samp:`slot`.
Use the SDK's unprefixed name even when its source is :samp:`try-` or :samp:`project-`.
The other endpoint must belong to this consuming workshop, and the interface
must support that direction. Capability-local connections belong inside
the capability entry. Capability-to-capability connections and arbitrary
workshop-to-workshop connections are not enabled.

Capability service connections use the :samp:`tunnel` interface between LXD
containers, with TCP or Unix-socket endpoints. UDP and VM endpoints are not
supported for these connections. A consumer's TCP listener must use a loopback
address, so connecting it does not expose the shared service to other workshops.
The transport uses native LXD proxy devices and does not allocate a host TCP port.



.. _ref_workshop_definition_action_entry:

Action entry
~~~~~~~~~~~~

Each entry in :samp:`actions` maps an action name to a shell script body:

.. list-table::
   :header-rows: 1
   :width: 95
   :widths: 2 1 6

   * - Key
     - Value
     - Description

   * - action name
     - string
     - Must start with a lowercase letter and may contain lowercase letters,
       digits, and hyphens between them.

   * - action body
     - string
     - A :program:`bash` script.
       |ws_markup| sets :samp:`errexit` and :samp:`pipefail` before running it.
       Arguments passed after :command:`workshop run <WORKSHOP>` are available
       as the standard positional parameters :samp:`"$@"`, :samp:`"$1"`,
       and so on.


Actions are interpreted lazily:
edits to :samp:`actions` are available immediately,
without :command:`workshop refresh`.


.. _ref_workshop_definition_interfaces:

Interfaces
----------

The attributes accepted by inline plug and slot definitions
depend on the interface.
These same attributes appear in SDK definitions
(:ref:`ref_sdk_definition` and :ref:`ref_sdkcraft_definition`);
a workshop may graft additional plugs and slots that follow them.

.. include:: _interfaces/camera.rst

.. include:: _interfaces/custom-device.rst

.. include:: _interfaces/desktop.rst

.. include:: _interfaces/gpu.rst

.. include:: _interfaces/mount.rst

.. include:: _interfaces/secret.rst

.. include:: _interfaces/ssh-agent.rst

.. include:: _interfaces/tunnel.rst


JSON Schema
-----------

The following JSON Schema describes the structure above:

.. dropdown:: Workshop definition schema

   .. literalinclude:: schema.json
      :language: json


Examples
--------

Minimal workshop with one Store SDK and two actions:

.. literalinclude:: ../../examples/workshop-golang.yaml
   :language: yaml
   :caption: .workshop/golang.yaml


Workshop with an in-project SDK and a plug binding between SDKs:

.. literalinclude:: ../../examples/workshop-go-dev.yaml
   :language: yaml
   :caption: .workshop/go-dev.yaml


Workshop that grafts a slot and three plugs onto its SDKs
and adds explicit connections;
besides using the :samp:`ollama`, :samp:`uv` and :samp:`jupyter` SDKs,
it defines an additional tunnel slot under the :samp:`uv` SDK,
three tunnel plugs under the :samp:`system` SDK,
and three connections:

- One that connects the :samp:`jupyter:venv` plug
  to the :samp:`uv:venv` slot, both provided by the SDKs themselves.
  Without it, :samp:`jupyter:venv` falls back to :samp:`system:mount`
  and Jupyter gets a private virtual environment on the host.

- One that connects the newly defined :samp:`system:app` plug
  to the newly defined :samp:`uv:api` slot.

- One that connects the newly defined :samp:`system:inference` plug
  to the preexisting :samp:`ollama:ollama-server` slot.


The last two connections are required because the names differ:
a tunnel plug under the :samp:`system` SDK auto-connects
only to a slot that carries the same name.
The :samp:`system:jupyter` plug needs no entry for that reason,
pairing with the :samp:`jupyter:jupyter` slot on its own.

.. literalinclude:: ../../examples/workshop-notebook.yaml
   :language: yaml
   :caption: .workshop/notebook.yaml


Workshop that pulls an SDK from the try area:

.. literalinclude:: ../../examples/workshop-try-go.yaml
   :language: yaml
   :caption: .workshop/try-go.yaml


.. _ref_workshop_definition_capability_workflow:

Using a shared capability
-------------------------

The example below assumes that you have published a local trial SDK named
:samp:`github-service` using :command:`sdkcraft try`.
Its service listens on :samp:`127.0.0.1:8080` and declares a secret plug
named :samp:`token`.
The definition adds its service-provider tunnel slot and a capability-local
system secret slot. The consumer receives a tunnel, not the SDK payload
or its credential-delivery socket.

.. literalinclude:: ../../examples/workshop-capability.yaml
   :language: yaml
   :caption: .workshop/dev.yaml

Run :command:`workshop launch dev` as usual.
The capability starts as a dependency, but its secret plug remains unauthorized.
As the owning host user, explicitly grant the lookup with:

.. code-block:: text

   workshop connect capability/github-readonly/github-service:token capability/github-readonly/system:github-token

A grant belongs to the capability plug and approved selector, not to each
consumer. Listing the capability or adding a declarative connection never
grants credential access. Valid unchanged grants survive stop/start, daemon
restart, and SDK refresh only while the interface's connection-maintenance
rules permit them.

The SDK service may need a restart before it requests the new credential.
A started container or systemd unit is not proof of usable credentials;
the service must handle missing credentials without exposing unauthorized operations.
Selectors contain keyring references, never the credential value.
An unchanged selector retrieves a rotated key on the next request;
changing a selector revokes its old grant and requires an explicit reconnect.
See :ref:`exp_secret_interface` for the whole-container secret exposure boundary.

To share the service from another project, declare the same
:samp:`github-readonly` entry there and add that consumer's service connection.
Sharing also shares service state, caches, sessions, availability, and authority;
it is appropriate only when the service itself is safe for those consumers.
Service operations may exercise a key's authority without revealing its raw value.
The boundary does not protect against the host owner or root, or prevent a
misbehaving service from leaking a key it has already fetched.
Disconnecting stops new access but cannot retract data already delivered.

After another :command:`sdkcraft try`, run :command:`workshop refresh dev`
on any consumer. Matching content is reused; changed content updates the one
shared capability for every consumer, including other projects.
Expect a shared service interruption while the capability is replaced.
Unrelated consumer workshops are not rebuilt merely to update this service.
A failed operation restores the previous instance, retained service state,
applied references, and still-valid connections; it cannot reverse external
API calls or credentials already disclosed by the service.

Capability reconciliation is always transactional.
With :samp:`--wait-on-error`, operations touching capabilities warn and roll
back on failure instead of leaving a shared service paused.
Same-base SDK updates retain the capability filesystem.
When changing the base, the SDK's :samp:`save-state` and :samp:`restore-state`
hooks are responsible for transferring service data to the replacement.

Stopping one consumer leaves the service running for other running consumers.
Stopping the last running consumer stops the service but retains its container
and state while an existing workshop still declares it.
Starting a consumer reuses that retained instance.
Removing a declaration through a successful refresh, or removing its workshop,
releases that consumer's reference and service connections.
Removing the final applied declaration deletes the capability container and
its service-owned state, caches, and sessions. This deletion is destructive;
it does not delete the host keyring item or unrelated SDK artifacts.
Unapplied file edits do not change references, and daemon restart or socket
deactivation does not count as stopping a consumer.
There is no separate capability-management command family.


See also
--------

Explanation:

- :ref:`exp_base`
- :ref:`exp_in_project_sdk`
- :ref:`exp_sdks`
- :ref:`exp_system_sdk`
- :ref:`exp_test_try_sdk`
- :ref:`exp_workshop_definition`

Reference:

- :ref:`ref_sdk_definition`
- :ref:`ref_sdkcraft_definition`
- :ref:`ref_workshop_info`
