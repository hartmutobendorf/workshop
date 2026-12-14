# Specify Workshop capabilities

## Context

Add a reviewable specification for capabilities: SDK-built services running in separate LXD containers, connected to workshops through plugs and slots rather than installed into the consuming workshop. The user selected **spec-first delivery**: create a feature branch and commit the specification locally; feature implementation requires a separate review and later implementation plan. The specification must capture user-wide sharing, credential isolation, declarative lifecycle, shared refresh/rollback, and reuse of the existing `sdkcraft try` workflow.

## Approach

### 1. Establish the spec-only branch

Work from `/project`. Follow `/project/AGENTS.md`, `.kb/daemon.md`, `docs/coding-style-guide.md`, and the workflow in `docs/contributing/development.rst` and `docs/contributing/documentation.rst`. The documented contribution flow uses `feat/` branches and asks maintainers to agree larger changes in an issue before implementation; it does not prescribe a feature-spec template.

Create `feat/capabilities` from the currently checked-out HEAD using `git switch -c feat/capabilities`. Preserve existing staged and unstaged work: do not stash, reset, restore, clean, fetch, or rebase. If already on that branch, keep it. If the branch exists elsewhere or at another commit, leave it untouched and create `feat/capabilities-spec`; if that also exists, use the first free `feat/capabilities-spec-N`, starting with `N=2`. If Git cannot switch without overwriting existing work or an operation is in progress, stop branch creation and report the concrete conflict rather than altering that work.

This change creates **only `docs/specs/capabilities.md`**. Do not modify Go sources, tests, production schemas, generated CLI documentation, navigation, or `.kb/`. The latter contains notes about how Workshop actually works, not proposed features (`.kb/README.md`). Do not push or create a remote issue or PR.

### 2. Write the behavioral and architecture specification

Create `docs/specs/` if needed and write `docs/specs/capabilities.md`, titled **Workshop capabilities**. Start with the same orphan metadata form already used by `docs/coding-style-guide.md`:

````markdown
```{eval-rst}
:orphan:
```

# Workshop capabilities

Status: Proposed — not implemented.
````

Use the exact section structure and content requirements below. Write normative proposed behavior as “will” or “must”; describe current implementation in the architecture section separately. This is a behavioral/architecture specification, not a finalized API grammar: use named scenarios and tables, not invented runnable capability commands, new REST fields, or proposed YAML presented as supported syntax. The document must be self-contained and contain no unresolved questions or TODOs. There is no discovered feature-spec template to copy; use the repository's existing Markdown/MyST format.

#### Summary

Define a capability as a separately running LXD container assembled using existing SDK artifacts and runtime hooks. Distinguish the SDK artifact, the named capability instance, and the consuming workshop. The SDK's payload/setup belongs in the capability container, never in the consuming workshop merely because the latter references the capability. SDK artifacts are not themselves bootable LXD container images: the runtime still supplies a suitable base and system integration. MCP is an illustrative service, not an MCP-specific protocol or client-configuration feature.

#### Ownership and declaration agreement

Specify all of these rules:

- A capability instance has a stable identity consisting of the authenticated **host user and explicit capability name**, independent of the consuming software project. Two projects belonging to that user can deliberately reference the same instance. A different host user cannot reuse, inspect, reconfigure, or connect to it through Workshop APIs.
- Workshop definitions declare capability requirements. Existing launch and refresh operations reconcile them; there is no separate capability-management command family in this proposal. Refer to the intent of these declarations without defining their serialization syntax.
- Reuse is explicit by name, never automatic deduplication by SDK, secret value, or a hash of secret values. For example, `github-readonly` and `github-admin` are different instances even when built from the same SDK.
- A reference means the declaration in the **last successfully applied definition of an existing workshop**. Unapplied file edits and never-launched definitions do not create or release references. Store declared consumers separately from running consumers; a stopped workshop still holds a reference.
- Definitions that share a name must agree on the source/tracking recipe, base, capability-side endpoint additions, and credential selectors. Normalize existing defaults before comparison. Project-local sources must be distinguished by their originating source location, not only a relative SDK name. Reject conflicting declarations before changing a shared instance; do not let the newest project silently win. Use a different name for a deliberately different configuration while other references exist.
- A newly resolved revision of the same agreed recipe is an SDK update, not a declaration conflict. A sole remaining consumer may reconfigure its declaration through refresh, subject to secret-grant revocation below.

#### Lifecycle

Include a two-column event/result table with these exact semantics:

| Event | Required result |
| --- | --- |
| First successful launch that declares a name | Create its container, record the reference, and start it as a dependency of the consuming workshop. |
| Another project/workshop declares the same compatible name | Reuse that user's instance and add a reference; do not duplicate the container or install its SDK into the consumer. |
| Start a stopped consumer | Start its required capabilities before treating the dependency as available. An unconnected secret remains unconnected; starting is not credential authorization. |
| Stop one of several running consumers | Leave the shared capability running. |
| Stop the last running consumer | Stop the capability but retain its container and persistent state while any existing workshop declares it. |
| Remove a declaration through successful refresh, or remove a workshop | Release that consumer's reference and service connections. Keep the instance while another declaration remains; stop it if no running consumers remain. |
| Release the last declaration | Disconnect remaining capability endpoints and delete its container and capability-owned state. Never delete the host keyring item or unrelated SDK artifacts. |
| Failed launch/refresh | Roll back only that operation's provisional references, instance changes, and connection changes; leave pre-existing consumers intact. |
| Daemon deactivation/restart | Preserve ownership, references, resolved revision, and grants; reload endpoint registrations and connections before reconciliation can treat them as missing. Daemon exit is not a consumer stop. |

Clarify that declarative reconciliation is not a filesystem watcher. Shared idle-state retention ends when the final applied declaration is removed; this deletion is intentionally destructive to capability-local service state.

#### Plugs, slots, and isolation

Specify that plug/slot direction keeps its existing meaning: a plug consumes a slot's facility. Cover a workshop service-consumer plug connected to a capability service-provider slot, and a capability plug connected to a workshop slot where that interface explicitly supports this direction. Capability secret plugs connect to capability-local system secret slots, not to secret-bearing slots in consuming workshops.

Require explicit identification of capability versus workshop endpoints; a capability is not an ordinary project workshop or an SDK installed in a consumer. Keep existing interface validation and connection policy. Cross-container permission must be limited to declared capability relationships and compatible interfaces; it must not generally enable arbitrary workshop-to-workshop or cross-user connections. Declarative connection requests remain subject to interface policy, especially the denial of secret auto-connection.

Use the existing generic `tunnel` interface as the service-transport extension point, rather than inventing an MCP interface. State that current tunnel support is host/container only and needs capability-aware cross-container transport; do not claim that deleting the current restrictions provides a working transport. Transport must avoid global host-port collisions and must not expose a credential-backed service to unconnected workshops through a broadly listening address. Do not promise VM support: capabilities are LXD containers, and the current tunnel interface accepts container endpoints only.

Capabilities must not implicitly inherit a consuming project's mount, host home directory, installed SDK set, or unrelated host interfaces. The consumer gets the declared service connection, not the capability's filesystem or credential-delivery socket. This isolates capability execution and credentials from workshop processes; it is not protection against the host owner/root, nor an assertion that the service cannot leak credentials or misuse its authority. Sharing also shares service state, caches, sessions, availability, and delegated authority; sharing an API key alone does not establish that a service is safe for multiple consumers.

#### Secrets and authorization

Preserve the existing secret-interface contract:

- SDK authors declare secret plugs; a capability-local system SDK supplies slots describing host keyring lookups. Selectors contain `attributes`, optional `collection`, and optional `provider`; `keyring` is currently the supported provider. They contain references, not credential values.
- A host user explicitly authorizes each secret plug once through the existing `workshop connect` workflow, extended in a later implementation to address capability endpoints. Do not invent that endpoint grammar in this spec. Neither listing the capability nor declaring a connection auto-authorizes a secret. Projects cannot grant new credential access by editing their definition.
- Secret values are fetched on demand from the owning user's keyring and are not persisted by Workshop in definitions, instance metadata, state, task logs, or revision/share keys. Existing systemd credential delivery is reused inside the capability. A service can itself retain a fetched value; do not claim Workshop can erase it remotely.
- Valid manual grants survive stop/start, daemon restart, and SDK refresh only while the existing interface connection-maintenance rules permit it. Changing a selector revokes the old grant and requires an explicit reconnect. A conflicting selector from another project must not rebind an already shared instance.
- Missing, locked, or ambiguous keyring items and unconnected plugs fail credential retrieval without falling back to another identity or secret. Existing service semantics allow an empty systemd credential, so container start alone does not prove service readiness; the SDK service must handle missing credentials without exposing functionality it cannot safely authorize.
- Connected workshops can exercise the service's exposed operations without receiving its raw key. Service-side restrictions still determine the effective authority. Disconnecting stops new retrieval/connection access but cannot retract data already delivered to processes.

#### SDK development, refresh, and recovery

Specify reuse of existing SDK artifact resolution, content identity, import/cache handling, and hooks. Include the confirmed developer workflow in prose: build/publish a local trial with **`sdkcraft try`**, select it through the existing **`try-<sdk-name>`** source convention in the capability's SDK requirement, and use **`workshop refresh`** on a consumer to apply a changed build. `try-sdk` is the user's description of this workflow; do not invent a literal `workshop try-sdk` command. The concrete artifact lookup already tries architecture/base-specific filenames before generic ones, reuses matching digests, and assigns a new local revision to changed content.

Refreshing any consumer to a new revision of the agreed recipe updates the **single shared capability for all consumers**, including other projects. Explicitly document service interruption. Coordinate concurrent operations by shared capability identity, not only by initiating project/workshop. Do not restart or rebuild unrelated consumer workshops just to replace the service container.

An update must preserve a recoverable previous instance/state until success. On failure restore the previous capability instance, valid connections, declared/running references, and service availability for all prior consumers, and report the initiating refresh failure. On success retain capability-owned service state across replacement and make the new revision visible consistently to all consumers, including stopped consumers on their next start. Apply the same rules to store updates and new try builds. Connection restoration must still revoke grants when the established secret-maintenance rules require it; it must not silently authorize changed selectors. Do not claim rollback can reverse upstream API calls or credentials already disclosed by a service.

#### Fit with the existing architecture

Use repository-relative Markdown links from `docs/specs/capabilities.md` to the following observed sources and describe only these grounded facts:

- `../../internal/workshop/workshop_file.go`: `File`, `SdkRecord`, `ParseSdkName`, and `validateConnections`; current declarations have no capabilities field, SDK source prefixes already select try/project sources, and connections currently resolve SDK endpoints within a workshop.
- `../../internal/overlord/workshopstate/manifest.go`: `Manifest`, `LaunchManifests`, `RefreshManifests`, `artifactFinder.findLocalSdks`, `findTrySdk`, `findTrySdkFile`, and `readTrySdkMetadata`; reuse the artifact pipeline, not a second SDK builder or trial area.
- `../../internal/workshop/lxd/lxd_backend_sdk.go`: `InstallSdk` currently mounts an SDK in an instance; capability SDK installation must target the capability instead of the consumer.
- `../../internal/daemon/daemon.go` and `../../internal/workshop/lxd/lxd_backend_project.go`: trusted host identity is established from the Unix peer; `ContextUser` scopes the per-user LXD project, already spanning the user's software projects. Reuse this boundary rather than creating cross-user sharing.
- `../../cmd/workshop/connect.go`, `../../internal/interfaces/policy/helpers.go`, and `../../internal/interfaces/builtin/tunnel.go`: current CLI and policy reject cross-workshop connections; tunnel also rejects regular-SDK to regular-SDK connections and currently implements host/container directions. Capability support needs coordinated identity, policy, and transport changes, not a blanket removal of checks.
- `../explanation/interfaces/secret-interface.rst`: manual authorization, fresh lookup, systemd delivery, selector-change revocation, and the difference between process/container start and usable credentials.
- `../../.kb/daemon.md`: socket activation discards in-memory state; new identity/reference/connection information must be persistent, with backend/interface registration before connection reload. Treat shared lifecycle/rollback as new work, not an already existing feature.
- `../../internal/overlord/ifacestate/ifacemgr.go`: `ensureBackendInit` currently enumerates project workshops before `reloadConnections`, which removes connections whose workshop identity is absent. Capability endpoints need explicit discovery/registration before pruning; storing a connection alone will not preserve it across restart.
- `../../internal/overlord/workshopstate/manager.go`: `ResolveWorkshopInstanceID` currently authenticates callbacks by searching workshop instances and matching user/instance identity. A capability needs its own authenticated runtime identity for hooks and secret requests, without being listed as an ordinary project workshop or borrowing a consumer's identity.
- Keep runtime ownership/reference accounting distinct from SDK artifact caching. `findTrySdk` may reuse matching imported SDK content; that does not authorize sharing a running service or another user's credential context. Shared update locking, manifests, and multi-consumer rollback are new orchestration work, not guarantees already supplied by ordinary per-workshop refresh.

Do not specify new Go signatures, wire schemas, migration encodings, relay paths, or exact future CLI grammar. Those are implementation details, whereas this spec's acceptance contract is the purpose of this review.

#### Acceptance scenarios

Include concrete inputs and observable expected outcomes for all of these **future implementation** acceptance cases. Label them as required proof, not tests run or features currently available:

1. User Alice's projects A and B both declare compatible `github-readonly`: exactly one capability container serves both; its SDK payload is absent from both consumer root filesystems. Alice's separately named `github-admin` is a different instance.
2. User Bob declares `github-readonly`: Bob has a separate instance/credential context and cannot access Alice's via guessed endpoint identifiers. Another project with the same relative local-source name but different source location is not treated as an identical recipe.
3. A declares a secret slot but no manual grant: no credential is available; adding a declarative connection still does not grant it. After Alice explicitly connects the capability plug, the capability can retrieve it and provide its service; consumer processes cannot retrieve it through that capability's credential channel.
4. A and B supply conflicting source/base/credential selectors for the same name: the second operation fails before mutating the existing service or grants. An unchanged keyring selector whose stored value rotates returns the new value on the next retrieval; existing long-running processes may need a restart to request again.
5. Missing, locked, ambiguous, and disconnected secrets each retain the existing failure behavior; no raw credential appears in Workshop's persistent state or logs. Changing a sole consumer's selector drops its grant and requires reconnecting.
6. Stop A while B runs: service stays running. Stop B: service stops and state remains. Restart A: reuse the same retained instance/state. Removing A while B still declares it retains the instance; removing B's final declaration deletes it but leaves the keyring item intact.
7. Publish an unchanged try build and refresh: reuse matching content. Publish a changed try build and refresh A: both A and B use the new shared revision after the documented interruption, without capability SDK files being installed into A or B.
8. Inject failure during that shared update: both consumers regain the prior instance/revision, valid connections, service state, and references. A failed initial launch must not delete an instance already serving B. Concurrent operations must not double-create or prematurely delete a shared instance.
9. Restart/socket-deactivate the daemon with active and stopped consumers: references and valid grants survive; connection reload does not discard capability endpoints; the service is not stopped merely because the daemon idles.
10. A connected consumer can reach the intended service; an unconnected workshop cannot bypass the connection via its network address or the host relay. Connect/disconnect in either supported plug/slot direction honors the interface's policy and does not broaden ordinary workshop-to-workshop access.

### 3. Verify and commit only the specification

Use the scoped checks in Verification after the document is complete. Address only defects in this new spec; leave unrelated failures/edits alone. Then use eval's selective `commit` namespace, never `git add` or `git commit`:

```python
d = await commit.draft()
await d.only("docs/specs/capabilities.md")
await d.commit(
    "Doc: Specify Workshop capabilities",
    ["- Define shared SDK-built services, credential boundaries, lifecycle, and trial-SDK updates.",
     "- Record the behavioral contract for review before implementation."],
)
```

If a selective draft reports overlapping edits to this path, inspect those units and include only this task's authored lines; do not include another actor's changes. Let configured commit hooks run normally. Report the resulting branch, spec path, local commit SHA, checks/results, and that capability implementation has not started. Do not claim an issue, PR, or remote branch exists.

## Critical files & anchors

Implementer rereads these before writing; line numbers are hints, not edit anchors:

1. `docs/contributing/development.rst`, “Choose a task”, “Create a branch”, and “Commit” — feature workflow and larger-change agreement.
2. `docs/contributing/documentation.rst`, “Write” and “Commit” — documentation placement, markup conventions, and `Doc:` commit subject.
3. `docs/coding-style-guide.md:1-18` — existing orphan MyST page header to reuse for an unimplemented proposal.
4. `docs/Makefile:178-201` — `lint-md` supports limiting `DOCS_SOURCEDIR`; avoid the whole docs-check action for a single-file spec.
5. `docs/explanation/interfaces/secret-interface.rst`, “Connection”, “Service requests”, and “What a connection exposes” — preserve the actual secret boundary and startup behavior.

## Verification

This is a specification-only change: **do not run Go tests, LXD operations, Spread, or the feature acceptance scenarios as if capabilities already existed.** The scenarios above are part of the deliverable and define later implementation proof.

After the final document edit, from `/project`:

1. Run the existing Markdown check scoped to the new document:

   ```sh
   make -C docs lint-md DOCS_SOURCEDIR=specs/capabilities.md
   ```

   Expected: `pymarkdownlnt exited with code 0`. Its existing Makefile prerequisite provisions `docs/.venv` if absent; generated environment files are not part of the commit. If using the already-running `dev` workshop's tool environment instead, the exact equivalent is:

   ```sh
   workshop exec dev -- make -C docs lint-md DOCS_VENVDIR=/home/workshop/.docs-venv DOCS_SOURCEDIR=specs/capabilities.md
   ```

   Use that alternative only when the host documentation environment cannot be provisioned and `dev` is already available; do not launch a new workshop for this spec. Run snap-packaged Workshop through a PTY. If both tool environments are unreachable, report the actual dependency failure rather than claiming a passing lint.

2. Check local source/documentation links in the new Markdown file. Run this read-only command from `/project`:

   ```sh
   python3 -c 'from pathlib import Path; import re; p=Path("docs/specs/capabilities.md"); links=re.findall(r"\]\(([^)]+)\)",p.read_text()); local=[v.split("#",1)[0] for v in links if "://" not in v and not v.startswith("#")]; missing=[v for v in local if not (p.parent/v).exists()]; assert local, "no source links checked"; assert not missing, f"broken local links: {missing}"; print(f"Checked {len(local)} local links")'
   ```

   Expected: at least one local source link checked and zero broken paths. This verifies the new review artifact's source navigation, not a source-text unit test.

3. Review the proposal's acceptance table against the named Alice/A/B/Bob inputs: each input must have a concrete observable outcome, and all user-selected behaviors must be covered. In particular, verify there is no contradictory claim that stopping a consumer releases its declaration, a daemon exit stops its service, a declarative secret connection grants access, or refreshing A leaves B on an independent revision. This is a specification-content review; no runtime behavior is being claimed.

Do not run the whole documentation build, network link crawl, or unrelated check suites for this file-only proposal. Commit hooks may perform their own configured checks; do not disable them. If hooks fail on unrelated existing files or missing external tools, preserve user work and report the failure without broadening the change.

## Assumptions & contingencies

- The user chose a local, committed specification first, not implementation, publishing, or creation of a remote issue/PR. The document is explicitly proposed behavior and does not claim compatibility with the current parser or CLI.
- The user chose user-wide explicit sharing, retaining idle container state until the final applied declaration is removed, manual secret connections, shared updates initiated by any consumer, and reuse of the trial SDK workflow. These are normative proposal decisions, not implementation options left to the author.
- `docs/specs/capabilities.md` is a newly selected proposal location, not an established repository convention. If the exact file already exists at execution time, read it and integrate only this specified content without replacing unrelated material; if it is an unrelated proposal, use `docs/specs/workshop-capabilities.md` instead and substitute that path consistently in checks and selective commit.
- If local commit creation fails because Git author identity or a required hook dependency is unavailable, do not change global Git settings or disable hooks. Leave the verified spec on the feature branch and report the exact failure; do not claim a commit exists.
