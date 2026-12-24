# Security

## Report a vulnerability privately

Contact the maintainer privately through a trusted channel you already have. Keep vulnerability details out of public issues, discussions and patches.

Include the affected revision, platform, component, required permissions, expected behavior and observed impact. Give minimal reproduction steps using synthetic data. Redact tokens, cookies, private paths, hostnames and personal content. Do not attach a real workspace, database, backup or complete transcript.

## Trust boundaries for operators

Treat the Hub, paired Nodes and their operating-system accounts as trusted infrastructure for one owner. Use separate environments for mutually untrusted users.

| Boundary | What to protect |
| --- | --- |
| Browser and Hub | Keep the default loopback listener for local use. For remote access, require authentication and HTTPS/WSS, restrict trusted proxies and keep metrics private. Protect owner tokens and session cookies. |
| Hub and Node | Pair only machines you control or trust. Deliver the single-use pairing token privately. A paired Node retains a separate revocable credential and can see the work assigned to it. |
| Node and agent | Keep OS confinement enabled. Start read-only, review the selected directories and limit writable paths. Writable runs can change files, CLI state and caches. Disabling the sandbox removes this layer of protection. |
| Tools and providers | Read-only filesystem access does not prevent network requests or remote side effects. Review provider settings, MCP tools and channel permissions before sharing context. Enabling stdio MCP lets the Hub start local subprocesses. |

## Stored data and exposure

Protect the entire `$ALEX_HOME` tree on each host. Hub transcripts, artifacts, Brain history and SQLite records may contain sensitive content. Node workspaces, journals and credentials have their own lifecycle. Apply the same access controls to backups and exported diagnostics.

If a device or credential is exposed, isolate the affected host, revoke the relevant Node credential, access token or session, and rotate any exposed provider secrets. Review recent runs and external tool activity before reconnecting. Revocation cannot recall data already copied to another machine or service.

## Alex 3 deployment modes

The default listener is loopback. Explicit non-loopback listeners without an owner origin permit read-only spectators. Restrict such listeners to an isolated network. For the private HTTPS site use `--owner-origin` with exact reverse proxy addresses in `--trusted-proxy`. A proxy can attest to HTTPS transport only. Direct traffic and forged forwarding headers do not establish an identity.

The offline importer copies the active owner's unrestricted token verifiers and active session verifiers only on an explicit `--owner-access` request. Keep `owner-access.db` private. Browser sessions require HTTPS and use HTTP-only cookies. Authenticated writes from a browser require both an exact Origin and an explicit client header. Archived conversations and files are accessible only to the local owner and the authenticated private site. Archive import does not create instructions, grant access to a repository, or start a connector.

The authenticated private web app and direct local owner browser share the knowledge and settings pages. The Web profile and instruction switches cover both owner browser entry points. Spectators and staging collaborators cannot use those management APIs. Project control actions retain their own authorization checks.

## Who the Feishu bot answers

The bot answers direct messages, commands and card buttons only from the owner's Feishu account. While that account is not filled in, it answers nobody in private. The Channels page shows this and lets the owner claim the account from a message they just sent.

Groups are closed until the owner opens them on the Channels page. A group that was already in `allowed_chat_ids` stays open. Questions in an open group run in the owner's own CLI environment without isolation, so do not open a group that has outsiders in it.

An earlier version treats an empty `allowed_chat_ids` as every group. Before going back to one, put a group in the list or remove the bot from its groups.

## Codex chat networking

Ordinary owner chats from the local web app, signed-in private web app and verified Feishu direct messages request network access by default. This permits outbound connections, including to services reachable from the node. Filesystem limits and on-request approvals still apply. Plan mode, external chats, project directories and automated missions do not receive this grant. Asking Alex to remind you or to go on later does not end it: a conversation with nothing but such a request keeps its network access, and so does the turn that Alex starts there for you when the time comes. Setting a goal or binding a project ends it.

A node using `workspace-grant.json` must explicitly set `"chat_network": true` and restart its daemon to allow this access. Omitting the field preserves its existing network policy. The independent `loopback` setting still applies outside authorized chats. Remove the new field before rolling back to a node version that rejects unknown settings.

## Managed skill sources

Only an authenticated owner can preview or import a skill. A node exposes no skill directories until a local administrator supplies `skill-sources.json` beside its pairing file. It maps short source names to absolute parent directories. Use dedicated, non-secret directories. The inventory returns child names and digests. Selecting a child rechecks its digest before reading the bundle.

Upload a single SKILL.md, a directory or a ZIP from a fixed Git revision. Only UTF-8 text in references, assets, templates and scripts is accepted. No automatic installation, build or hook execution occurs. Codex receives the approved resources read-only. Restricted Claude and text-only Pi use the approved text instructions and refuse bundles needing additional files. Replacing or rolling back always produces a disabled revision. Enable it explicitly for the intended owner source. The preparation receipt records the delivered manifest, not a claim that the model invoked a skill.
