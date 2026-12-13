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
