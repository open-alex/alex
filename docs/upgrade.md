# Local Build & Multi-Node Rolling Upgrade (`alex upgrade`)

`alex upgrade` provides a single, portable self-hosted workflow to rebuild Alex from source, atomically swap the installed binary, restart local services, verify `/healthz`, and roll out cross-compiled binaries to remote Nodes over SSH.

## Quick Start

Use `alex upgrade --local-only --dry-run` to preview a local upgrade, then `alex upgrade --local-only` to apply it. This keeps local service and signing settings, skips every configured remote Node, and rejects conflicting `--remote` or `--skip-local` arguments. The default command below also rolls out to all remotes listed in the deployment configuration.

```bash
# Build web + Go binary, atomically install to ~/.local/bin/alex,
# auto-detect & restart local launchd / systemd --user services, and poll /healthz
alex upgrade

# Equivalent Makefile wrapper
make upgrade

# Preview every step without modifying binaries or restarting services
alex upgrade --dry-run

# Override local target binary or skip frontend rebuild
alex upgrade --bin /usr/local/bin/alex --skip-web
```

## macOS Code Signing (Avoiding Repeated Local Network Prompts)

Each ad-hoc Go rebuild produces a new CDHash, which causes macOS to repeatedly prompt for Local Network access when restarting `alex hub` or `alex node`.

Create a persistent self-signed **Code Signing** certificate once:

1. Open **Keychain Access** → **Certificate Assistant** → **Create a Certificate...**
2. Set **Name** to a stable label (for example `Alex Local Codesign`).
3. Set **Identity Type** to `Self Signed Root` and **Certificate Type** to `Code Signing`.
4. Click **Create** and trust the certificate for Code Signing in your login keychain.

Then pass the identity via CLI flag, environment variable, or `$ALEX_HOME/deploy.toml`:

```bash
export ALEX_CODESIGN_IDENTITY="Alex Local Codesign"
alex upgrade

# Or explicitly on the command line:
alex upgrade --codesign-identity "Alex Local Codesign"
```

When set on macOS (`darwin`), `alex upgrade` automatically runs `codesign --force --sign <identity>` on the newly compiled temporary binary **before** atomically renaming it into place.

## Local Service Detection & Restart

By default (`--no-restart=false`), `alex upgrade` detects and restarts local Alex services (Hub before Node):

- **macOS (`launchd`)**: scans `~/Library/LaunchAgents/*alex*.plist` and runs `launchctl kickstart -k gui/<uid>/<label>`.
- **Linux (`systemd --user`)**: queries `systemctl --user list-unit-files --type=service` for units containing `alex` and runs `systemctl --user restart <unit>`.

Override auto-detection with `--services`:

```bash
alex upgrade --services com.example.alex-hub,com.example.alex-node
```

After restarting local services, `alex upgrade` polls `--healthz-url` (default `http://127.0.0.1:9740/healthz`) until `{"status":"ok"}` is returned or `--healthz-timeout` (default `30s`) elapses.

## Multi-Node Rolling Upgrade

Remote nodes are configured via a **local, untracked** TOML file (default `$ALEX_HOME/deploy.toml`, or pass `--config <path>`) and/or repeatable `--remote` CLI flags. Never commit personal hostnames, IPs, paths, or tokens to git.

### Example `$ALEX_HOME/deploy.toml`

```toml
bin = "~/.local/bin/alex"
codesign_identity = "Alex Local Codesign"
healthz_url = "http://127.0.0.1:9740/healthz"
healthz_timeout = "30s"

# Optional: verify remote nodes reconnect as "online" via Hub API
# hub_url = "http://127.0.0.1:9740"
# hub_token = "" # Prefer exporting ALEX_HUB_TOKEN instead of storing in a file

[[remotes]]
name = "linux-worker-1"
ssh = "ops@node1.example.com"
platform = "linux/amd64"
bin = "/home/ops/.local/bin/alex"
service = "alex-node.service"
manager = "systemd-user" # systemd-user | systemd | launchd
node_id = "linux-worker-1"

[[remotes]]
name = "mac-worker-1"
ssh = "ops@node2.example.com"
platform = "darwin/arm64"
bin = "$HOME/.local/bin/alex"
service = "io.example.alex-node"
manager = "launchd"
node_id = "mac-worker-1"
codesign_identity = "Alex Local Codesign"
```

### Inline `--remote` Flag

```bash
alex upgrade \
  --remote ssh=ops@node1.example.com,platform=linux/amd64,service=alex-node.service,node=linux-worker-1 \
  --remote ssh=ops@node2.example.com,platform=darwin/arm64,service=io.example.alex-node,manager=launchd
```

### Rolling Upgrade Sequence

1. **Deduplicated cross-compilation**: builds once per unique `(GOOS/GOARCH, codesign_identity)` combination (`CGO_ENABLED=0`) with `-ldflags` injecting `version`, `commit`, and `buildDate`.
2. **Safe transfer & atomic swap**: uploads each binary via `scp` to a sibling temp file in the remote target directory, sets `0755`, and atomically `mv -f`s it into place before restarting the remote service.
3. **Post-restart verification**: verifies remote `<bin> version --json` matches the built commit, checks the remote service is active, and (when `node_id` and `ALEX_HUB_TOKEN` / `--token` are provided) polls `GET /api/v1/nodes` until the node reports `state == "online"`.
