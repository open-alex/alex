# Security

## Report a vulnerability privately

Use [private vulnerability reporting](https://github.com/open-alex/alex/security/advisories/new) on GitHub. Only the maintainers can read the report. Keep vulnerability details out of public issues, discussions and patches.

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

## Claude on a device with a workspace grant

`workspace-grant.json` limits Claude to reading files in the granted directories, and to editing in one checkout at most. It cannot run commands or search the web there. To lift this, write `"claude_unrestricted": true` into the file and restart the daemon. Omitting the field changes nothing.

With the field, the granted directories no longer hold Claude. It runs as your account with your own Claude settings, hooks and allowed commands. It can run any command, use the network, and read and change everything your account can reach, including other repositories, keys, Alex's own data and this file. Only the permission mode stands in front of that: "Ask" (询问) puts each step that needs approval to you, "Auto" (自动) leaves it to Claude's own review, and "Read-only" (只读) lets it change nothing. In "Auto" most steps run without a question to you, and that includes a push to a remote that you told it to make. Alex checks and commits changes in the checkout as before. It does not check changes that Claude makes elsewhere.

This holds only for what you say in the web app or in a verified Feishu direct message, and for what Alex does to carry that out, such as schedules, waits and the steps of a goal. Group members, unknown senders and programs that call the Hub on their own stay restricted. So does the `alex` command when it sends a sentence or has a goal go on, because a model can run it, and so does whatever comes out of such a turn. A turn that Alex goes on with after a used-up quota counts as the turn it goes on with: yours if that one was, and restricted if it was not. A schedule that you make with `alex trigger create` is not restricted, because an executor cannot use that command. When you hand over open work, be it all of it or one piece by name, a goal or a conversation that a program wrote last is taken up as well, but stays restricted. A conversation from an earlier version of the Hub, which did not record who wrote in it, counts as yours. A turn that a device holds to its grant, such as one of Codex, cannot pass its work on to Claude in another conversation: what it says there is restricted too. A schedule, a wait or a goal that such a turn sets up for you still counts as yours, so Claude is not restricted if it is the one to carry it out. Alex shows a receipt for each in the conversation. The step in which Alex reviews a goal is always restricted. Steps and waits that an earlier version of the Hub stored stay restricted until you have the goal go on once more. The Claude exemption alone still requires a granted starting directory. It leaves Full access (完全放开) disabled and keeps the limits of Codex in place.

One gap remains on the machine of the Hub. The Hub knows your page by what a request says about itself, and any program that runs as your account can say the same. For this reason the Hub also looks at whose child process sent the request, and an executor that Alex started does not pass for your page. It always does so when somebody has a goal go on, wait or answer on its page. For a sentence it does so only while a device has this field, so a schedule or a wait that came out of an earlier sentence counts as yours. If `ps` or `lsof` fails, the request is still yours, but Claude stays restricted for it. The Hub does not recognise an executor's process that has detached from its parents, nor any other program that passes for your page. What such a program says runs Claude without the limits. Goals are another gap. One that is written or revised with `alex mission create` or `alex mission revise` is signed with your name, and the Hub cannot tell it from your own when you hand over open work or have it go on. Leave the field out if you do not trust everything that runs as your account there.

A conversation that Claude began before the change goes on in a new Claude session, in either direction. Alex says so in the conversation and hands over the original request, the changed files and the last turns.

Remove the field before rolling back. An earlier version rejects the unknown setting and its daemon does not start, so the device stays offline until the field is gone.

## Full access on a device with a workspace grant

By default a device with a workspace grant refuses Full access (完全放开). The independent `full_access` field in `workspace-grant.json` takes effect after the daemon restarts. When it is true, a verified turn from you or a task on your behalf in Full access can start outside the granted directories. The executor can run commands and read or change anything your account can reach, including credentials and other repositories, without asking. The owner verification limits above apply to this setting as well. Pi remains chat only. Antigravity cannot enforce a directory boundary and is available on a managed device only in Full access.

The Hub checks the selected executor’s reported capability before dispatch and again after a queue wait. The device also checks its local grant. A managed device that omits the capability cannot accept the turn. Other permission modes retain their existing limits. Choosing Full access in a new or explicitly selected conversation keeps it there until you change it. That choice leaves the global default and other conversations unchanged.

A managed checkout can stay active while you work in another repository. To preview a diff outside the workspace, the device must have recorded this repository for the full-access turn, still allow Full access, and list a containing directory in `project-roots.json`. Viewing this diff grants no additional permission to undo, merge, browse or use tools. If the device goes offline or refuses a preview, the Hub cannot read the managed full-access copy directly from disk.

Upgrade the daemon before adding `full_access`. Older daemons reject unrecognized fields. Remove the field before rolling back to a daemon that predates it. A saved capability from an earlier connection cannot authorize a new one.

## Managed skill sources

Only an authenticated owner can preview or import a skill. A node exposes no skill directories until a local administrator supplies `skill-sources.json` beside its pairing file. It maps short source names to absolute parent directories. Use dedicated, non-secret directories. The inventory returns child names and digests. Selecting a child rechecks its digest before reading the bundle.

Upload a single SKILL.md, a directory or a ZIP from a fixed Git revision. Only UTF-8 text in references, assets, templates and scripts is accepted. No automatic installation, build or hook execution occurs. Codex receives the approved resources read-only. Restricted Claude and text-only Pi use the approved text instructions and refuse bundles needing additional files. Replacing or rolling back always produces a disabled revision. Enable it explicitly for the intended owner source. The preparation receipt records the delivered manifest, not a claim that the model invoked a skill.
