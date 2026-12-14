```{eval-rst}
:orphan:
```

# Workshop capabilities

Status: Implemented on the feature branch; live host-side acceptance pending.

## Summary

A *capability* will be a separately running LXD container,
assembled from existing SDK artifacts and runtime hooks,
that provides a service to consuming workshops through plugs and slots.
The runtime will supply a suitable base and system integration;
an SDK artifact is not itself a bootable LXD container image.

The proposal distinguishes three things:

| Term | Meaning |
| --- | --- |
| SDK artifact | The packaged SDK content, metadata, and hooks used to assemble a runtime environment. |
| Capability instance | One explicitly named, user-owned service container, with its own resolved SDK revision, interfaces, credential context, and persistent service state. |
| Consuming workshop | An existing project workshop whose successfully applied definition declares a requirement for that capability instance. |

The capability's SDK payload, installation, and setup will belong in the capability container.
Referencing a capability must not install its SDK into the consuming workshop
or run its setup hooks there.
A consumer will receive the declared service connection,
not the provider's runtime environment.
An MCP service is an illustrative use case,
not a new MCP-specific interface, protocol, or client-configuration feature.

This document records the behavioral and architecture contract for capabilities.
Focused tests exercise the implementation with isolated backends and interface fixtures;
live LXD and host-keyring acceptance remains required.
The original implementation baseline is recorded separately in
[Fit with the existing architecture](#fit-with-the-existing-architecture).
Capabilities use the existing launch, refresh, start, stop, remove, and connection workflows,
without a separate capability-management command family.
See the [workshop definition reference](../reference/definition-files/workshop-definition.rst)
for the implemented declaration and endpoint syntax.

## Ownership and declaration agreement

A capability instance will have a stable identity consisting of the authenticated host user
and an explicit capability name.
Its identity must not depend on the consuming software project.
Two projects belonging to Alice will be able to deliberately reference the same named instance.
Bob must not be able to reuse, inspect, reconfigure, or connect to Alice's instance
through Workshop APIs,
even if he guesses its name or endpoint identifiers.
The owner must come from the authenticated host identity,
not from a project-supplied claim.

Workshop definitions will declare capability requirements.
Existing launch and refresh operations will reconcile those declarations;
declarative reconciliation will not be a filesystem watcher.
Reuse will be explicit by name,
never automatic deduplication by SDK identity, secret value, or a hash of secret values.
For example, Alice's `github-readonly` and `github-admin` will be different instances
even when both use the same SDK artifact.

A *declared reference* will mean a capability requirement
in the last successfully applied definition of an existing workshop.
Unapplied file edits and never-launched definitions must neither create nor release references.
Stopping a workshop will not release its declared references.
Workshop must persist declared consumers separately from running consumers,
so retaining an idle instance and deciding whether its service should run
will be distinct decisions.
A successful refresh will replace the initiating workshop's applied references;
a failed operation must leave its previous applied references in effect.

Declarations sharing an instance name must agree on the following recipe:

| Declaration component | Required agreement |
| --- | --- |
| SDK source and tracking recipe | The source kind, SDK identity, and tracking choice must agree. Project-local sources must be distinguished by their originating source location, not only a relative SDK name. |
| Base | The capability's base requirement must agree; it will not be implicitly taken from whichever consumer reconciles last. |
| Capability-side endpoint additions | The capability's added plugs and slots, including its local system SDK slots, must agree. |
| Credential selectors | The secret lookup attributes, collection, and provider must agree after normalizing existing defaults. |

Workshop must normalize existing defaults before comparing declarations.
Equivalent omitted and explicit defaults must not create artificial conflicts.
Two projects with the same relative local-source name but different originating source locations
must not be treated as an identical recipe,
even if their current files happen to match.
Credential values and hashes of those values must not participate in this agreement
or in an instance's identity.

Workshop must reject a conflicting declaration before changing the shared instance,
its connections, or its grants.
The most recently reconciled project must not silently override other consumers.
While other references remain,
a deliberately different configuration must use a different capability name.
A sole remaining consumer will be able to reconfigure its declaration through refresh,
subject to the same transactional recovery requirements
and to secret-grant revocation when a selector changes.

A newly resolved revision of the same agreed source and tracking recipe
will be an SDK update, not a declaration conflict.
The shared update rules below will apply to all consumers of that name.

## Lifecycle

The following events will have these required results.
References in this table are applied declarations,
not files that happen to be present in a project directory.

| Event | Required result |
| --- | --- |
| First successful launch that declares a name | Workshop will create its container, record the reference, and start it as a dependency of the consuming workshop. |
| Another project/workshop declares the same compatible name | Workshop will reuse that user's instance and add a reference; it must not duplicate the container or install its SDK into the consumer. |
| Start a stopped consumer | Workshop will start its required capabilities before treating the dependency as available. An unconnected secret must remain unconnected; starting will not be credential authorization. |
| Stop one of several running consumers | Workshop will leave the shared capability running. |
| Stop the last running consumer | Workshop will stop the capability but retain its container and persistent state while any existing workshop declares it. |
| Remove a declaration through successful refresh, or remove a workshop | Workshop will release that consumer's reference and service connections. It will keep the instance while another declaration remains and stop it if no running consumers remain. |
| Release the last declaration | Workshop will disconnect remaining capability endpoints and delete its container and capability-owned state. It must never delete the host keyring item or unrelated SDK artifacts. |
| Failed launch/refresh | Workshop will roll back only that operation's provisional references, instance changes, and connection changes; it must leave pre-existing consumers intact. |
| Daemon deactivation/restart | Workshop will preserve ownership, references, resolved revision, and grants. It must reload endpoint registrations and connections before reconciliation can treat them as missing. Daemon exit must not count as a consumer stop. |

A start operation must not equate container or process start with authorized service readiness.
In particular, starting a dependency must not authorize its secret plugs
or establish that its SDK service received usable credentials.

Idle-state retention will end when the final applied declaration is removed.
That deletion will intentionally destroy capability-local service state,
including service-owned caches and sessions.
Deleting or editing a definition file without a successful reconciliation
must not trigger this deletion.
Runtime reference release must remain separate from SDK artifact cache management.

## Plugs, slots, and isolation

A plug will continue to consume the facility provided by a slot.
The relationship will not reverse merely because one endpoint belongs to a capability.
Supported relationships will include:

| Relationship | Required interpretation |
| --- | --- |
| Workshop service-consumer plug connected to capability service-provider slot | The workshop will consume the capability's declared service. |
| Capability plug connected to workshop slot | The capability will consume the workshop's declared facility only where the interface explicitly supports this direction. |
| Capability secret plug connected to capability-local system secret slot | The capability will receive permission for later host keyring retrieval, but only after explicit manual authorization. |

Capability secret plugs must connect to secret slots in the capability's own system SDK,
not to secret-bearing slots in consuming workshops.
Endpoint identity must explicitly distinguish capability endpoints from workshop endpoints.
A capability must not masquerade as an ordinary project workshop
or as an SDK installed in a consumer.

Workshop must preserve interface validation, compatibility checks, and connection policy.
Cross-container permission will be limited to declared capability relationships
between the same authenticated user's endpoints and compatible interfaces.
It must not generally permit arbitrary workshop-to-workshop
or cross-user connections.
Declarative connection requests will remain subject to interface policy,
including the denial of secret auto-connection.
A declaration of a relationship will not override an interface's direction or authorization rules.

The existing generic `tunnel` interface will be the service-transport extension point,
not a new MCP interface.
Its current transport implements host/container directions only
and accepts container endpoints only,
as detailed in the architecture section.
Capability support will require capability-aware cross-container transport
in addition to coordinated endpoint identity and policy changes.
Removing the existing cross-workshop or regular-SDK restrictions alone
must not be presented as a working transport.
Capabilities will be LXD containers;
this proposal will not promise VM endpoint support.

Transport must avoid global host-port collisions between named instances or consumers.
It must enforce the declared connection boundary:
an unconnected workshop must not reach a credential-backed service
through a broadly listening capability address, a host relay, or another bypass.
Connecting one consumer must not make the service generally available
to other workshops on the same host.
Disconnecting the relationship must remove that consumer's connection access
without broadening access in the opposite direction.
This contract will not prescribe a relay layout or port-allocation scheme.

A capability must not implicitly inherit a consuming project's mount,
the host home directory, the consumer's installed SDK set,
or unrelated host interfaces.
Its runtime must receive only the SDK requirements, system integration,
and explicitly declared facilities permitted for that capability.
A consumer will get the declared service connection,
not access to the capability's filesystem or credential-delivery socket.

This boundary will isolate capability execution and credentials from workshop processes,
not protect against the host owner or root.
It must not be described as proof that the service cannot leak credentials
or misuse its authority.
Sharing an instance will also share its service state, caches, sessions, availability,
and delegated authority.
Sharing an API key alone will not establish that the service is safe for multiple consumers;
service authors and users must account for its own isolation and authorization behavior.

## Secrets and authorization

The proposal will preserve the existing secret-interface contract.
SDK authors will declare secret plugs.
A capability-local system SDK will supply secret slots describing host keyring lookups.
Selectors will contain `attributes`, optional `collection`, and optional `provider`;
these will be references, not credential values.
`keyring` is currently the supported provider.
Omitted provider and collection choices will use the existing defaults
when validating and comparing selectors.

The host user must explicitly authorize each capability secret plug once
through the existing `workshop connect` workflow,
extended by a later implementation to address capability endpoints.
This document does not define that future endpoint grammar.
Neither listing a capability nor declaring a secret connection will authorize it.
A project must not acquire new credential access by editing its definition.
Connecting the plug will permit later retrieval;
it will neither fetch a value immediately nor place one in the consuming workshop.
A valid grant will belong to the capability plug and approved selector,
not be duplicated as a new authorization for every consuming project.

Workshop will fetch values on demand from the owning user's host keyring.
It must not persist raw values in definitions, instance metadata, Workshop state,
task logs, revision keys, or share keys.
It will handle the value transiently while fulfilling a request
and reuse existing systemd credential delivery inside the capability.
A keyring value rotated under an unchanged selector will be returned on the next retrieval.
A long-running service that fetched the previous value
may need a restart to request the new value;
Workshop must not claim to update or erase values already held by processes.

Valid manual grants will survive stop/start, daemon restart, and SDK refresh
only while the existing interface connection-maintenance rules permit them.
Changing a selector must revoke the old grant
and require an explicit reconnect approving the new lookup.
Endpoint removal and restore-related disconnection rules must not be bypassed
by retaining capability metadata.
A conflicting selector from another project must fail declaration agreement;
it must not rebind an already shared instance or transfer its grant.
Recovery must restore only still-valid connections,
never silently authorize a changed selector.

Missing, locked, ambiguous, and unconnected secrets must retain their existing retrieval failures.
Workshop must not fall back to another user, identity, matching item, or credential.
A failed systemd retrieval will retain the existing service behavior:
systemd can start the unit with an empty credential.
The SDK service must handle missing credentials
without exposing functionality that it cannot safely authorize.
Container start, process start, and a connection grant alone
must not be taken as evidence of a usable credential or a ready service.
A service may need its own restart after a grant is established or restored
before it requests a credential again.

The existing secret exposure boundary will apply to the entire capability container,
not just the requesting SDK or service process.
Processes inside that container will be able to request a connected plug's value
under the existing secret-interface semantics,
and processes sharing the service's user may be able to read its systemd credential file.
Consumer workshop processes must not obtain that access
through the capability's credential channel or by borrowing its runtime identity.
They will instead be able to exercise the connected service's exposed operations
without receiving its raw key through Workshop.
Service-side restrictions will still determine the effective authority of those operations.

A service can itself retain, disclose, or write a fetched value;
Workshop's non-persistence requirement must not be represented as control over service-owned data.
Disconnecting a secret plug will stop new retrievals,
and disconnecting a service relationship will remove the consumer's connection access.
Neither action will retract a credential or other data already delivered to a process.

## SDK development, refresh, and recovery

Capability construction will reuse existing SDK artifact resolution,
content identity, import/cache handling, and runtime hooks.
It will not add a second SDK builder or trial area.
The runtime will resolve a suitable base
and install the capability's SDKs and run their hooks inside its container,
not inside the consumers.

For local development, the developer will build and publish a local trial
with the existing [`sdkcraft try` workflow](../reference/cli/sdkcraft-try.rst),
which places the packed SDK in the Workshop try area.
The capability's SDK requirement will select that artifact
through the existing `try-<sdk-name>` source convention.
After publishing a changed build,
the developer will use `workshop refresh` on a consumer to apply it.
The description “try-sdk” refers to this workflow;
it is not a literal `workshop try-sdk` command.
No capability-specific runnable declaration syntax is introduced here.

The capability path will reuse the existing artifact lookup order:
architecture-and-base-specific filenames before architecture-only,
all-architecture-and-base, and generic filenames.
Matching imported SDK content will be reused by digest;
changed content will receive a new local revision.
Reusing an artifact will not grant permission to share a running instance
or any user's credential context.

Refreshing any consumer to a new revision of the agreed recipe
will update the single shared capability for all consumers,
including workshops in other projects.
The update will interrupt the shared service while its container is replaced or restarted.
Users must not expect A's refresh to leave B on an independent revision of the same instance.
Workshop must not restart or rebuild unrelated consumer workshops
merely to replace the service container.

Concurrent launch, refresh, reconfiguration, connection, and reference-release operations
must coordinate by the authenticated user and capability name,
not only by the initiating project or workshop.
Declaration agreement, creation, reference accounting, updates, and final deletion
must be coordinated so that operations cannot double-create an instance,
lose another consumer's reference, or delete an instance still required by another operation.
A failed initial launch must not remove an instance already serving another consumer.

An update must preserve a recoverable previous instance and its service state
until the operation succeeds.
The required transaction outcome will be:

| Outcome | Required shared result |
| --- | --- |
| Success | Workshop will retain capability-owned service state across replacement, publish the new resolved revision consistently to all consumers, and restore connections only as permitted by their maintenance rules. Stopped consumers will use the same new revision on their next start. |
| Failure | Workshop must restore the previous capability instance and revision, its service state, valid connections, declared and running references, and service availability for all prior consumers, respecting their prior running/stopped state. It will report failure to the initiating refresh. |

Rollback must be scoped to the initiating operation's provisional changes.
It must not discard a pre-existing consumer or its still-valid service connection.
Valid manual grants must be preserved where the existing interface rules allow,
but connection restoration must still revoke grants when those rules require it.
Neither success nor recovery may silently authorize a new or changed selector.

These update and recovery requirements will apply equally to Store revisions
and changed `sdkcraft try` builds.
They will be new shared-instance orchestration guarantees,
not assumptions inherited from ordinary per-workshop refresh.
Rollback must not be described as reversing upstream API calls,
service effects outside recoverable local state,
or credentials already disclosed by a service.

## Fit with the existing architecture

The following records the implementation baseline used to design capabilities,
before this feature. It distinguishes facilities that could be reused
from the shared identity, lifecycle, transport, and recovery work required
by the contract above.

### Definitions and artifact resolution

In [`workshop_file.go`](../../internal/workshop/workshop_file.go),
`File` has SDKs and connections but no capabilities field.
`SdkRecord` carries SDK requirements and plug/slot additions.
`ParseSdkName` already recognizes the `try-` and `project-` source prefixes.
`validateConnections` resolves references against SDK endpoints within the workshop,
including its implicit SDKs.
The proposed implementation will need capability declarations and explicit endpoint ownership;
the current definition and connection model must not be described as already supporting them.

In [`manifest.go`](../../internal/overlord/workshopstate/manifest.go),
`Manifest` combines a workshop definition, format, resolved base image, and SDK setups.
`LaunchManifests` resolves launch artifacts,
and `RefreshManifests` obtains the current and latest per-workshop manifests
or reconstructs the current manifest for restore.
`artifactFinder.findLocalSdks` dispatches local SDK sources.
`findTrySdk` uses the existing user try area,
reuses an imported local SDK with matching content digest,
and imports changed content with a new local revision.
`findTrySdkFile` tries architecture/base-specific variants before generic ones;
`readTrySdkMetadata` reads the digest and SDK metadata sidecars.
The capability implementation will reuse this pipeline,
not add another builder, import cache, or trial area.

### Installation and user boundary

[`InstallSdk`](../../internal/workshop/lxd/lxd_backend_sdk.go)
currently adds an SDK mount to the selected instance
using its workshop name and project context.
SDK artifacts are imported as storage volumes,
while the manifest pipeline resolves a separate base image.
Capability SDK installation and hooks must target the capability's container,
not the referencing consumer.

[`daemon.go`](../../internal/daemon/daemon.go)
uses trusted Unix-peer credentials to establish `ContextUser`.
The per-user LXD project naming and software-project registry in
[`lxd_backend_project.go`](../../internal/workshop/lxd/lxd_backend_project.go)
already span that user's software projects.
[`ConnectLxd`](../../internal/workshop/lxd/lxd_backend.go)
selects that LXD project from `ContextUser`.
The proposal will reuse this authenticated user boundary
rather than establish cross-user runtime sharing.
It must not derive authority from a declared owner name or a guessed instance identifier.

### Connection policy and transport

The current [`connection CLI`](../../cmd/workshop/connect.go)
and [`interface policy helpers`](../../internal/interfaces/policy/helpers.go)
reject cross-workshop connections.
The [`tunnel` interface](../../internal/interfaces/builtin/tunnel.go)
also rejects regular-SDK-to-regular-SDK connections
and constructs host-to-workshop or workshop-to-host transport.
Its compatibility checks accept container endpoints only.
Capability relationships will therefore need coordinated CLI endpoint identity,
interface policy, backend identity, and cross-container transport work.
Blanket removal of checks would neither implement that transport
nor establish the required access boundary.

The existing [secret-interface documentation](../explanation/interfaces/secret-interface.rst)
records manual authorization, fresh on-demand keyring lookup,
systemd credential delivery, selector-change revocation,
and whole-container secret exposure after connection.
It also distinguishes container or service start from usable credentials:
systemd can start a unit with an empty credential,
and refresh can start services before preserved connections are restored.
The capability implementation must preserve these semantics,
placing that exposure inside the capability rather than a consuming workshop.

### Persistence and registration before pruning

The [daemon subsystem note](../../.kb/daemon.md)
explains socket activation and the loss of information kept only in memory.
It records that interface connections reload from persistent state on startup,
and that security backends and interfaces must be registered before backend initialization.
Ownership, declaration agreement, declared/running references,
resolved revisions, and valid grants for capabilities must therefore be persistent.
Daemon deactivation must not be interpreted as a consumer stop
or as permission to discard an idle capability.

In [`ifacemgr.go`](../../internal/overlord/ifacestate/ifacemgr.go),
`ensureBackendInit` currently enumerates project workshops,
recreates internal mounts, and registers their SDK interfaces
before calling `reloadConnections`.
`reloadConnections` removes saved connections whose workshop identity
is absent from the enumerated workshop names.
Capability instances and their endpoints must have explicit discovery and registration
before connection reload can prune missing identities.
Saving a capability connection alone will not preserve it across restart.
Only after backend/interface registration, capability endpoint discovery,
and valid connection reload may reconciliation treat an endpoint as missing.

### Authenticated runtime callbacks

In [`manager.go`](../../internal/overlord/workshopstate/manager.go),
`ResolveWorkshopInstanceID` searches project workshops
and matches backend instance identity against the request's user or vsock context.
That discovery is workshop-specific.
A capability must have its own authenticated runtime identity
for hooks and secret requests,
bound to its owning user and actual capability instance.
It must not borrow a consumer's identity
or require being listed as an ordinary project workshop.
Consumer processes must not be able to impersonate the capability
by supplying its name or backend identifier.

### New shared orchestration

The existing artifact pipeline and SDK volume reuse are not runtime ownership accounting.
In particular, `findTrySdk` reusing matching imported content
must not authorize reuse of a running service or another user's credential context.
Shared identity locking, capability manifests and revision publication,
persistent declared/running references, state-preserving replacement,
and multi-consumer rollback will be new orchestration work.
Ordinary per-workshop launch and refresh must not be claimed
to supply those shared guarantees already.
This behavioral contract leaves concrete Go signatures, wire schemas,
and persistence encodings to a later implementation review.

## Acceptance scenarios

These ten named cases define required acceptance proof for the implementation.
Focused tests use isolated backends and interface fixtures;
they do not establish live LXD or host-keyring acceptance.
Unless a row states otherwise,
A and B mean existing workshops in Alice's distinct software projects A and B,
with compatible applied requirements for Alice's `github-readonly` capability.
An observable service outcome will require a usable service,
not merely a running container or systemd unit.

| Case | Concrete inputs | Required observable outcome |
| --- | --- | --- |
| 1. Explicit sharing and SDK placement | Alice successfully launches A and B with compatible `github-readonly` requirements, then launches a consumer of separately named `github-admin` using the same SDK. | Exactly one `github-readonly` capability container will serve A and B. Its SDK payload and setup must be absent from both consumer root filesystems. `github-admin` will have a distinct instance and state, despite using the same SDK. |
| 2. User and local-source boundaries | Bob declares `github-readonly` and attempts to inspect, reconfigure, or connect to Alice's instance using guessed endpoint identifiers. Separately, Alice's other project declares the same capability name using a local source with the same relative SDK name but a different originating source location. | Bob will have a separate instance and credential context, and his access attempts against Alice's instance must be denied. The differing local source locations must not compare as an identical recipe; the conflicting operation must fail before changing Alice's existing shared instance. |
| 3. Manual grant and credential isolation | A declares a selector-backed secret slot for the capability's local system SDK, with no manual grant. Alice then adds a declarative secret connection, and finally explicitly connects the capability plug through the connection workflow. A consumer process attempts retrieval through the capability's credential channel. | Neither the slot declaration nor the declarative connection will make a credential available. After explicit connection, the capability will be able to retrieve the value and, after any SDK-required service restart, provide its service. The consumer's retrieval attempt must be denied; the consumer will receive the service connection, not access to the capability's secret socket or filesystem. |
| 4. Declaration conflict and key rotation | With A using an existing granted instance, B attempts a same-name requirement with a different source/tracking recipe, base, capability-side endpoint addition, or credential selector, varying each conflict independently. Alice also rotates the keyring value without changing the agreed selector. | Each conflicting operation must fail before mutating the existing service, revision, connections, or grants; the newest project must not win. The unchanged selector must return the new value on the next retrieval. A process holding the old value may need a restart to request again. |
| 5. Retrieval failure and selector revocation | Exercise a missing item, a locked keyring, multiple matching items, and a disconnected plug separately. Then leave A as the sole consumer, successfully refresh its selector to a different lookup, and request again before and after explicit reconnect. | Each failure will retain the existing cause and failure behavior, without falling back to another secret or identity. A systemd unit may start with an empty credential but must not expose unauthorized functionality. Raw values must not appear in Workshop persistent state or logs. The selector-changing refresh must drop the old grant; retrieval will require explicit reconnect for the new selector. |
| 6. Running references, idle retention, and final deletion | Write identifiable service state while A and B run. Stop A, stop B, and restart A. Then remove A while B still has its stopped applied declaration, and finally remove B's declaration through successful refresh or remove B itself. Also leave an edited but unapplied definition and a never-launched definition on disk. | Stopping A will leave the service running for B. Stopping B will stop it but retain its container and state; restarting A will reuse that retained instance and state. Removing A will retain the stopped instance for B. Releasing B's final applied declaration will disconnect remaining endpoints and delete the container and capability-owned state, but leave the keyring item and unrelated SDK artifacts intact. Unapplied or never-launched files must not create, release, or retain references. |
| 7. Unchanged and changed try builds | Publish a local trial with `sdkcraft try`, select the existing `try-<sdk-name>` source convention, publish unchanged content, and refresh A. Then publish changed content and refresh A again while B also declares the instance. | The unchanged build will reuse matching imported content. Changed content will receive a new local revision and update the one shared capability for both A and B after the documented service interruption. Stopped consumers will use that same revision on their next start. The capability SDK must not be installed in A or B, and unrelated consumer workshops must not be restarted or rebuilt merely to replace it. |
| 8. Shared rollback and concurrent operations | With A and B using a working revision, valid connections, and identifiable service state, inject a failure during A's shared update. Separately fail a new launch while the instance already serves B. Race compatible launches and refreshes with reference release and final deletion for the same user/name. | The failed update must restore the previous instance/revision, service state, still-valid connections, declared/running references, and service availability for both prior consumers, and report A's refresh failure. Grants must remain subject to maintenance and revocation rules. Failed initial launch must not delete B's instance. Concurrent operations must not double-create, lose another reference, or prematurely delete the instance. Rollback must not claim to reverse external API calls or credentials already disclosed. |
| 9. Daemon restart and socket deactivation | Keep A running and B stopped with applied references and valid manual grants, then restart or socket-deactivate the daemon. Also repeat with both consumers stopped and the retained capability idle. | Ownership, both kinds of references, resolved revision, retained state, and valid grants will survive. Capability identities and endpoints must be discovered and registered before connection reload prunes missing identities, so saved valid connections will not be discarded. The service must not stop merely because the daemon idles; an already idle capability must remain retained rather than deleted. |
| 10. Connection-scoped transport and direction | Connect A's service-consumer plug to the capability slot. From an unconnected workshop, try the capability network address and host relay. For an interface explicitly supporting the reverse direction, connect and disconnect a capability plug and workshop slot; also attempt an unsupported direction, an ordinary unrelated workshop-to-workshop connection, and cross-user access. | Connected A will reach only the intended declared service; the unconnected workshop must not bypass the relationship through its address or relay. Both supported plug/slot directions must honor interface policy, and disconnecting must remove the corresponding connection access. Unsupported directions, unrelated workshop-to-workshop access, and cross-user access must remain denied. Transport must avoid global host-port collisions, without exposing the capability filesystem or credential-delivery channel. |
