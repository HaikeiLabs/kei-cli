# Kei CLI

The `kei` CLI from [Haikei Labs](https://haikeilabs.com) signs you in to Kei, sets up a runtime, manages groups, policies and connectors, and connects coding agents such as Claude Code and Codex.

[Docs](https://docs.haikeilabs.com) · [Discord](https://discord.gg/g6QaTYWXDa)

## Install

Binary releases of kei-cli are available for macOS and Linux (arm64 and amd64).
The installer downloads the matching archive and verifies its SHA-256 checksum.

### Option 1: curl install (recommended)

The install script is hosted at `https://haikeilabs.com/install.sh`. If that URL is unreachable,
fall back to `https://kei-cli-releases.s3.us-east-1.amazonaws.com/kei-cli/install.sh` instead.
`AWS_S3_RELEASES_URL_BASE` can override the S3 endpoint. The install script detects your OS and
architecture and defaults to `/usr/local/bin`:

```sh
# Install the latest version to a user-writable directory:
export PATH="$HOME/.local/bin:$PATH"
curl -fsSL "https://haikeilabs.com/install.sh" \
  | sh -s -- -d "$HOME/.local/bin"

# Install a specific version:
curl -fsSL "https://haikeilabs.com/install.sh" \
  | sh -s -- -v 0.2.0 -d "$HOME/.local/bin"
```

After installing, verify:

```sh
kei help
kei --version
```

### Managing the installation

The installer records what it installs in a `.kei-install-manifest` file in the
install directory. Use it to install only the proxy or to remove the
installation:

```sh
# Install only kei-proxy (from the standalone kei-proxy release). The default
# version is the pinned KEI_PROXY_VERSION; use -v to select a specific release.
curl -fsSL "https://haikeilabs.com/install.sh" \
  | sh -s -- --proxy-only -d "$HOME/.local/bin"

# Example: install a specific published kei-proxy release.
curl -fsSL "https://haikeilabs.com/install.sh" \
  | sh -s -- --proxy-only -v 0.26.0 -d "$HOME/.local/bin"

# Remove exactly the files the installer recorded (kei, kei-proxy, and the
# manifest) from the install directory.
curl -fsSL "https://haikeilabs.com/install.sh" \
  | sh -s -- --uninstall -d "$HOME/.local/bin"
```

### Option 2: go install (development use)

For development environments with Go 1.27+, you can build and install from
the Go module:

```sh
go install github.com/HaikeiLabs/kei-cli/cmd/kei@latest
export PATH="$(go env GOPATH)/bin:$PATH"
```

Add the export line to `~/.zshrc` (or your shell's startup file) to make it
permanent. For deployed binaries, use the S3 release installer above.

Upgrade a deployed CLI in place from the official S3 release endpoint (no Go
installation required):

```sh
kei upgrade                         # latest stable, signed-manifest verified release
kei upgrade --version 0.2.0         # pin a release (optional leading v accepted)
kei runtime update inspect         # inspect desired, current and latest proxy versions
```

`kei upgrade` resolves `latest.txt`; both upgrade forms then require the
versioned signed runtime manifest. They verify its detached signature against
the pinned release-signing public-key fingerprint and check the selected
archive against the signed SHA-256 and release checksums. The Kei CLI and its
bundled `kei-proxy` are compared independently: an older or equal target is not
installed, and a newer installed proxy is kept even when a newer CLI release
bundles an older proxy. If only the proxy is behind the release pin, the archive
is downloaded and only the proxy is replaced. `--force` can reinstall an equal
Kei CLI version, but never downgrades either binary. Explicit older CLI targets
are rejected. The no-argument spelling remains compatible for latest-release
installs, but it is not a checksum-only fallback. Every upgrade fails closed if
the manifest, signature, signer, or checksum is missing or invalid; historical
releases without signed manifests are not supported by these upgrade commands.
Neither a notice nor a policy read runs an upgrade; the operator must invoke an
upgrade command. The current executable's directory must be writable. To use a
mirror or alternate endpoint, set `AWS_S3_RELEASES_URL_BASE`; otherwise
`https://kei-cli-releases.s3.us-east-1.amazonaws.com` is used. `gpg` is required
for every `kei upgrade` form. The standalone `install.sh` bootstrap installer
retains its existing SHA-256-checksum behavior.

After the binaries are replaced, `kei upgrade` restarts the installed runtime
service and kei-proxy serve agent, and reports any `kei-proxy serve` process
still running the previous binary (started by a harness or by hand, so no
service restart covered it) with the pid to kill. `kei doctor` also reports
the policy bundle's last successful refresh time; if needed, run
`kei-proxy policy sync --force` to request an installation-scoped refresh.
The `upgrade available` check shows the installed kei and kei-proxy against
the latest release (and the kei-proxy that release bundles), and the
stale-process checks end with `run kei upgrade (it restarts installed services)
or restart the process`.

`kei upgrade` never updates the Pi extension (kei-lime-pi). When Pi has it
installed at user scope, `kei doctor` reads its version from Pi's package
directory and warns when it is older than 0.1.5, the first version whose tool
calls the console counts, with the fix
`pi update git:github.com/HaikeiLabs/kei-lime-pi`. Restart open Pi sessions
afterwards. Without Pi, or without the extension, the check prints nothing.

#### Runtime update inspection and notice

`kei runtime update inspect` reads the authenticated runtime's desired proxy
version and update mode. It displays those separately from the current and
latest available bundled proxy versions. In `notify` mode, an interactive
command may print a notice at most once per day for a desired target; the notice
includes the exact `kei upgrade --version VERSION` command. No command
automatically applies a desired release.

Post-apply status uses the `version_reporter_id` returned by the authenticated
runtime update-instructions API for that installation; operators do not need
to copy it into local CLI configuration. Catalog returns only the server-
designated identity for the authenticated installation. If no identity is
designated or the server is too old to return it, the CLI skips the report.
Reports use the authenticated runtime heartbeat and contain only bounded update
state/error fields. Older servers may ignore these optional heartbeat fields
without affecting the upgrade result.

#### Latest-release update check

Commands check the same release index as `kei upgrade` at most once a day
(cached in `~/.config/kei-update-check.json`, short timeout, silent offline).
When a newer kei or bundled kei-proxy is published they print one line on
stderr, at most once a day:

```text
kei 0.4.0 is available (you have 0.3.7) — run kei upgrade
```

Nothing is printed with `--json` or `--quiet`, or when stdout is not a
terminal. Turn the check off with `KEI_NO_UPDATE_CHECK=1`, or with
`update_check: false` in `~/.config/kei.yaml` (CI and air-gapped installs).
Set `KEI_DEBUG=1` to see why a check failed.

### Building from source

```sh
go build -o tmp/kei ./cmd/kei/
./tmp/kei help
```

## Configure a local runtime

To run a local headless harness against an existing Kei runtime installation,
run setup once:

```sh
kei setup
```

Setup prompts for the production control-plane URL, runtime installation token,
local harness URL, `kei-proxy` path, and optional model settings. It verifies the
token with Kei before saving the configuration to `~/.config/kei.yaml`. The file
is created with `0600` permissions and the token is never printed. For scripted
or non-interactive setup, pass the token explicitly (be aware it may be saved
in shell history):

```sh
kei setup \
  --control-plane-url https://runtime.haikeilabs.com \
  --runtime-token RUNTIME_INSTALLATION_TOKEN
```

Verify the saved runtime installation and send its heartbeat through the local
`kei-proxy` binary:

```sh
kei runtime bootstrap
```

Use `--config PATH` if you need a separate configuration file. The runtime
token is used only by the local proxy; it is not sent to the model or written
to the repository.

## Runtime service

The runtime can run as a background service that heartbeats independently of
any harness, using the runtime token in `~/.config/kei.yaml` (not the kei
login token):

```sh
kei runtime service install
kei runtime service status
kei runtime service uninstall
```

`kei runtime service install` writes a LaunchAgent on macOS
(`~/Library/LaunchAgents/com.haikeilabs.kei-runtime.plist`) or a systemd
`--user` unit on Linux (`~/.config/systemd/user/kei.service`), then loads
and starts it. The service runs `kei runtime heartbeat --config <path>` on a
loop and restarts automatically if it exits.

On macOS the service has two log files:

- `~/Library/Logs/kei-proxy/runtime.log` is the log of `kei-proxy`. It keeps
  three files of at most 5 MiB. This needs `kei-proxy` 0.23.0 or later; an
  older one logs to the file below.
- `~/Library/Logs/kei-runtime.log` has the rest: a missing or invalid config
  file or token, and crash reports. macOS never shortens it. To make space, run
  `kei runtime service uninstall`, delete the file, and install again.

To use another path, set `KEI_LOG_FILE` under `EnvironmentVariables` in the
LaunchAgent. An empty value turns the separate log off. `kei runtime service
install` writes the LaunchAgent again, without your change. On Linux, logs go to
the journal: `journalctl --user -u kei`.

`kei runtime service status` reports whether the service is installed and
running. An installation that has never sent a heartbeat reports as
`pending` in `kei bot status` until the first successful heartbeat arrives.

`kei runtime service uninstall` stops the service and removes the definition
file. No `--yes` flag is needed.

## Login

The CLI uses Kei device authorization. It prints a browser URL and one-time
verification code; complete the flow in your browser:

```sh
kei login
```

The approval page opens automatically. Use `--no-browser` in a headless
environment.

The login token is stored in the operating system credential store. It is not
printed or written to the repository.

After a successful login, `kei login` prints a short summary: this kei and its
kei-proxy against the latest release, and every runtime installation in the
organization whose reported kei-proxy is below the organization's minimum
runtime version (name, current version, the version needed, what it misses,
and the upgrade step). The summary never blocks the login; a lookup that fails
is left out. With `KEI_NO_UPDATE_CHECK=1` the release part is skipped.

## Logout

Remove the stored CLI token for a Kei environment:

```sh
kei logout
```

Logout only removes the local credential from the OS keychain; it does not
revoke the token server-side. It is idempotent: running it while not logged
in succeeds and reports that no session was stored.

## Feedback

Submit feedback to the Kei support channel with optional supporting files:

```sh
kei feedback \
  --description "The session stopped unexpectedly." \
  --session ./session.jsonl \
  --screenshot ./error.png
```

Repeat `--file`, `--session`, or `--screenshot` to attach more evidence. The CLI
shows the description and file names/sizes, then asks before submission; use
`--yes` to skip the confirmation. Submissions require `kei login` and are sent
to the same bug-report endpoint as Console reports. Requests are limited to
4 MiB total and eight evidence files. Text attachments are redacted for common
secrets and email addresses by the server. Review images and other binary
attachments yourself before confirming; their contents are not redacted.

`--export` attaches a redacted transcript from a coding harness:
`kei feedback --export claude [--session ID]` (without `--session` the latest
session for the current directory is used), and likewise for `codex` and
`opencode`. Claude Code sessions run from the Claude Desktop app already work
with `--export claude` (the same `~/.claude/projects` files). Plain Claude
Desktop chats (claude.ai) use `--export claude-desktop --file EXPORT`, where
EXPORT is the data export `.zip` or its `conversations.json`; pick one
conversation with `--session UUID_OR_NAME`, or re-run without `--session` to
list up to 20 conversations. Exported transcripts go through the same
redaction, preview and confirmation as any other transcript and are never
uploaded unredacted.

## Manage installations

List runtime installations for an organization (the CLI does not persist an org ID, so `--org` is required):

```sh
kei bot list --org ORGANIZATION_ID
kei bot list --org ORGANIZATION_ID --all
kei bot list --org ORGANIZATION_ID --json
```

The table includes installation ID, name, platform, status, workspace IDs, and relative last-heartbeat time. `--all` fetches all pages; otherwise the command fetches one page and indicates when more results are available. JSON output contains the safe installation items only.

Create pending installation metadata for a bot:

```sh
kei bot init \
  --platform cli \
  --name "Local OpenWebUI" \
  --workspace "My Workspace"
```

Use `--platform cli` for a platform-neutral local runtime such as
`kei-connector-runtime` behind OpenWebUI. The existing `teams`, `discord`, and
`slack` values remain for chat-platform installations. The `--workspace` flag
is optional on `init`; when provided, the workspace ID or name is forwarded to
the installation record.

The command prints the installation ID. Use that ID to inspect the installation
or manage its agent assignments. `kei bot delete INSTALLATION_ID` permanently
removes the installation; the API refuses with a clear message while its
credential is still active, so revoke the credential first. `--json` stdout
remains the API response:

```sh
kei bot status
kei bot status --installation INSTALLATION_ID
kei bot logs INSTALLATION_ID
kei bot update --installation INSTALLATION_ID --name "Renamed runtime"
kei bot update INSTALLATION_ID --ephemeral
kei bot update INSTALLATION_ID --ephemeral=false
kei bot delete INSTALLATION_ID --yes
kei bot agents list --installation INSTALLATION_ID
kei bot agents add --installation INSTALLATION_ID --agent AGENT_ID
kei bot agents add --installation INSTALLATION_ID --agent AGENT_ID --default
kei bot agents remove --installation INSTALLATION_ID --agent AGENT_ID
```

To run a bot as an agent you create, keep this order:

```sh
kei agents create --name AGENT_NAME --workspace WORKSPACE
kei bot agents add --installation INSTALLATION_ID --agent AGENT_ID --default
kei bot credential --installation INSTALLATION_ID --workspace WORKSPACE
```

For a new bot, use `kei bot init --agent AGENT_ID` in place of the second
command. Without an agent, `kei bot credential` creates one for the bot. The
agent must be in the same workspace as the bot: `kei bot agents add` names both
workspaces when they differ, and changes nothing.

Mark a runtime that runs only during jobs, such as a CI runner, with
`--ephemeral`. It heartbeats only while a job runs, so the console shows its
last run instead of a stale heartbeat. `kei bot list` and `kei bot status` show
the flag. Only org owners and admins can change it.

`kei bot status` takes the bot's NAME, as `kei bot list` shows it, or
`--installation`. Without either it shows the bot this machine is set up with.

`kei bot logs` shows what Kei recorded for a bot, newest first: runtime starts
and stops, connection changes, and allow and deny decisions. It takes a name or
an ID, and without one it uses the bot this machine is set up with. Narrow it
with `--class lifecycle,connectivity,decision`, `--from` and `--to`; `--limit`
sets how many entries to show (default 50). Only people with access to the
bot's workspace can read them. For the machine itself, use `kei doctor`.

### Let a bot use your own connected accounts

`kei connect` asks this after the setup, for the bot it set up. To change it
later:

```sh
kei bot connections enable            # the bot this machine is set up with
kei bot connections enable NAME       # another cli bot, by name
kei bot connections disable [NAME]
```

While it is on, the bot can use your connected accounts in its workspace, and so
can anyone who has its credential. Only turn it on for an agent that only
you use. It is off for every new credential, and
rotating the credential turns it off. Only the bot's owner, who created or last
rotated its credential, can turn it on. That needs an answer in a terminal:
`--yes` never allows it. The owner or an admin can turn it off.
If two bots have the same name, choose one with `--installation ID`.
`kei bot status` shows the setting as `owner_connections`. An owner with a linked
chat account is not affected by it.

`kei bot status` includes the installation lifecycle fields above and, when the
server has reported it, a read-only `policy_bundle` snapshot with its state,
version, revision, digest, timestamps, and safe reason code. A `null` value means
no compatible health report is available; it does not change installation
`status` or `binding_status`. The CLI never prints bundle contents or runtime
credentials. Health projection availability depends on the runtime/catalog
producer rollout.

To create or rotate a runtime credential for a command pipeline, stdout must
be redirected or piped; the CLI refuses to print a credential to an
interactive terminal:

```sh
kei bot credential --installation INSTALLATION_ID --workspace WORKSPACE_ID | secret-manager import
kei bot credential --installation INSTALLATION_ID --workspace WORKSPACE_ID --rotate | secret-manager import
```

The `--workspace` flag is required and accepts a UUID or an exact workspace
name. When a name is given, the CLI resolves it to a UUID by calling the
workspaces API. The workspace value can also be set via the `KEI_WORKSPACE_ID`
environment variable.

List available workspaces:

```sh
kei workspaces list
kei workspaces list --json
```

Show one workspace, rename it, or set the current workspace by name or ID.
`kei workspaces use` still saves the workspace's name, so `--workspace`-less
commands keep resolving it:

```sh
kei workspaces get e2e --json
kei workspaces use e2e
kei workspaces use 55555555-5555-5555-5555-555555555555
```

Create a workspace (organization admins). The server records you as its
creator and grants you initial membership:

```sh
kei workspaces create --name e2e --yes
```

List a workspace's members, or add one. WORKSPACE is a name or an ID, and
USER is a user ID or an email (resolved through the users list). Adding a
member requires the workspace's organization seat capacity and an
organization admin. The member list is read before writing: a user who is
already a member is left as-is unless `--role` is passed, and then the
confirmation names the role change (from X to Y):

```sh
kei workspaces members list e2e --json
kei workspaces members add e2e ada@example.com
kei workspaces members add e2e 55555555-5555-5555-5555-555555555555 --role admin --yes
```

Read or set a workspace's delegation authority ceiling. The catalog requires
an organization owner or admin. `get` shows the effective ceiling; `update`
sets a positive integer number of seconds and sends an exact PATCH update mask.
The default is 86400 seconds (24 hours). The ceiling limits the authority
snapshot applied when a delegation is created; it does not retroactively
change existing handoffs or sessions. It does not enable delegation.
`--workspace` accepts a workspace name. If omitted, the CLI uses
`KEI_WORKSPACE`, the deprecated `KEI_WORKSPACE_ID`, the saved current
workspace, then the organization's default workspace. If no workspace can be
selected, the command fails without issuing the ceiling request. A failed
PATCH (including a 404 or 500 response)
may still have changed the value; verify it with `get` before retrying.

```sh
kei workspaces delegation-ceiling get --workspace e2e
kei workspaces delegation-ceiling update --workspace e2e --max-authority-duration-seconds 7200
```

The CLI rejects zero, negative, fractional, duration-suffixed, and values too
large to represent as a Go `time.Duration` before making an API request.

Rename a workspace. WORKSPACE is a name or an ID; the catalog route only
updates the name, and a saved current-workspace entry naming the old name is
refreshed:

```sh
kei workspaces update e2e --name e2e-renamed
```

The catalog has no route to remove a workspace member, so there is no
`kei workspaces members remove`. There is no `kei workspaces delete` either:
the server leaves agents, groups and policies behind when a workspace is
deleted, so the command waits for that to be fixed.

Create a group in one workspace. `--workspace` is required, so a group never
lands in the default workspace by omission:

```sh
kei groups create --name e2e-analysts --workspace e2e --description "connector e2e" --yes
```

List a workspace's groups, for example to find a group's ID by name:

```sh
kei groups list --workspace e2e --json
kei groups update e2e-analysts --description "Analytics team" --workspace e2e --json
kei groups children list e2e-analysts --workspace e2e --json
kei groups children add e2e-analysts child-group --workspace e2e --yes
kei groups children remove e2e-analysts child-group --workspace e2e --yes
```

Organization owners and admins can manage service principals. The organization
is taken from the current `kei login` token:

```sh
kei service-principals create --name kei-bug-intake --description "Discord bug intake" --yes
kei service-principals list --json
kei service-principals get kei-bug-intake
kei service-principals update kei-bug-intake --disabled --yes
kei service-principals update kei-bug-intake --enabled --yes
kei service-principals delete kei-bug-intake --yes
```

Bind a principal to an installation/agent pair (both IDs are UUIDs), list or
remove bindings, and manage group membership. The workspace is required; group
and workspace names are resolved by the CLI. Group membership follows the
existing `kei groups members` command style, using `--service-principal`:

```sh
kei service-principals bind kei-bug-intake --installation INSTALLATION_ID --agent AGENT_ID --workspace Main --yes
kei service-principals bindings list --workspace Main
kei service-principals unbind kei-bug-intake --installation INSTALLATION_ID --agent AGENT_ID --workspace Main --yes
kei service-principals unbind --binding-id BINDING_ID --workspace Main --yes
kei groups members list GROUP_ID --service-principals --workspace Main [--json]
kei groups members add Support --service-principal kei-bug-intake --workspace Main --yes
kei groups members remove Support --service-principal kei-bug-intake --workspace Main --yes
```

`groups members list` lists users by default, preserving the existing output.
Use `--service-principals` to list the other member type; that mode requires
`--workspace` and follows all API pages. JSON output is an array of
`service_principal_id`, `name`, and `assigned_at` records.

A binding only authorizes that installation/agent pair to select the principal;
ordinary group policy grants still control access.

Create and list agents. Creating an agent also creates its own principal, so
adding the agent to a group gives it agent permissions from that group: Kei
checks the agent's groups whenever it acts with agent permissions. `--agent`
takes an agent name or ID:

```sh
kei agents create --name pedro --description "Sales and support intake" --workspace Main --yes
kei agents list --workspace Main [--json]
kei groups members add bug-reporters --agent pedro --workspace Main --yes
kei groups members remove bug-reporters --agent pedro --workspace Main --yes
```

Show an agent (by ID or name) with its workspace, status, connection and model profile; `--json` stdout is the API response. Without `--workspace`, get finds the agent anywhere in the organization; with `--workspace` (name or ID), a flag naming another workspace is refused:

```sh
kei agents get pedro --workspace Main [--json]
```

Update an agent's name or description. The PUT replaces the whole object, so the command reads the agent first and sends every writeable field — description, connection and model profile included — back unchanged; only the flags you pass change, and an explicit `--description ""` clears the description. With `--workspace` (name or ID), the flag must name the workspace the agent is in: a mismatch is refused before anything is written, so an explicit `--workspace` never touches an agent in another workspace. Without `--workspace`, update finds the agent anywhere in the organization, like get. `--json` stdout remains the API response:

```sh
kei agents update pedro --name "Sales intake" --workspace Main
kei agents update pedro --description "Handles billing questions" --workspace Main
```

Move an agent (by ID or name) and its workspace-bound resources with an explicit plan. Dry runs never write; normal moves preview, refuse unresolved blockers, and require confirmation unless `--yes` is supplied:

```sh
kei agents move Default --to-workspace Playground --dry-run
kei agents move Default --to-workspace Playground --group Analysts=copy --installation INSTALLATION_ID=detach --yes
```

Use repeatable `--group NAME=move|copy|leave` and `--installation ID=move_all|detach` options to resolve shared-resource decisions. If the agent's model-profile assignment has no destination equivalent, the move is blocked by default. `--model-profile drop` explicitly removes the assignment (not the source profile or its credentials); after the move, recreate the profile in the destination workspace and assign it with `kei model-profiles create --workspace DEST --display-name PROFILE --endpoint ENDPOINT --auth-type api_key --default-model MODEL --agent AGENT_ID`, providing the destination-scoped key via stdin, then restart the runtime. Human dry-run and next-step output explain this follow-up. After a successful move, human output also lists each installation whose credential was re-scoped and instructs you to run `kei-proxy policy sync --force`; `--json` stdout remains the API response.

Delete an agent (by ID or name) from a workspace. The workspace is selected with `--workspace` (name or ID), or falls back to `KEI_WORKSPACE`, the workspace saved with `kei workspaces use`, and finally the default workspace. Deletion previews and requires confirmation unless `--yes` is supplied; `--json` stdout remains the API response. The API refuses the delete with a clear message while the agent still has runtime installations or group, connector-binding, or model-profile assignments:

```sh
kei agents delete Default --workspace Playground
kei agents delete Default --workspace Playground --yes
```

The CLI always targets the Kei production API at `https://app.haikeilabs.com`.
Set the `KEI_WEB_URL` environment variable to override the endpoint for
development and testing.

## Manage connectors

Connector setup renders from the `kei.connector-setup/v1` schema in
`kei-connector-contracts` v0.3.0, the same definition the console uses. The
CLI offers the providers Kei has built connectors for: `gmail`,
`google_drive`, `linear`, `github`, `tito`, `skills_repo`, and the generic
`http_api`. There is no dedicated CRM provider: register a CRM API as an
`http_api` connector and name it (for example `crm`).

```sh
# OAuth: pick the account model (per_user is the default).
kei connectors create --workspace Main --provider gmail --name team-mail
kei connectors create --workspace Main --provider google_drive --name shared-drive --account-model shared
kei connectors reconnect CONNECTOR --workspace Main   # opens the consent page for a shared account

# Shared secret: non-secret fields with --set; the secret is read without echo.
kei connectors create --workspace Main --provider tito --name events --set account_slug=acme
<secret-manager read> | kei connectors create --workspace Main --provider tito --name events --set account_slug=acme
kei connectors reconnect CONNECTOR --workspace Main   # replaces the secret (a new generation)

# Skills repository (skills_repo): the workspace's agent skill source on GitHub.
# ref defaults to main and subdirectory to skills/ ("/" is the repository root).
# Users read it with their own GitHub OAuth (per_user), or pass --credential-ref
# for a shared token already in your secret manager.
kei connectors create --workspace Main --provider skills_repo --name org-skills \
  --set repo_url=https://github.com/HaikeiLabs/skills [--set ref=v1.2.0] [--set subdirectory=skills/]
kei connectors create --workspace Main --provider skills_repo --name org-skills \
  --set repo_url=https://github.com/HaikeiLabs/skills --credential-ref kei/prod/skills/github-token

# Generic HTTP API (http_api): name it, register its https base URL and the
# methods and paths agents may call. The shared API key is read without echo,
# sealed, and stored under a kei:// reference the catalog assigns.
<secret-manager read> | kei connectors create --workspace Main --provider http_api --name crm \
  --base-url https://crm.example.com --methods GET,HEAD,POST,PATCH \
  --paths '/api/investors,/api/investors/*' --query limit,cursor --auth-header X-KEI-API-Key

# Databases (postgres, mysql, mssql, snowflake): read from the catalog's connector
# providers, not built into the CLI. One shared account only (per_user is
# rejected) and one secret field: the DSN of a read-only role, or for snowflake
# the key_pair JSON of a read-only service user. The secret is read without
# echo, from stdin, or from --secret-file; it is never a flag, and it is sealed
# to the workspace's runtimes before anything is sent. Capability: query.run.
kei connectors create --workspace Main --provider postgres --name warehouse
<secret-manager read> | kei connectors create --workspace Main --provider mysql --name orders-db
kei connectors create --workspace Main --provider mssql --name finance-db --secret-file ./mssql.dsn

# Rotate an existing database connector's secret (postgres, mysql, mssql,
# snowflake), like Edit in the console: reconnect reads the secret field from
# the catalog, seals the new value, and delivers it as a new generation through
# :setSecret. The value is never a flag. Use --secret-file for a multi-line
# value such as Snowflake's key_pair JSON. --keep-secret reactivates without
# replacing the secret.
kei connectors reconnect CONNECTOR --workspace Main                         # no-echo prompt
<secret-manager read> | kei connectors reconnect CONNECTOR --workspace Main  # stdin
kei connectors reconnect CONNECTOR --workspace Main --secret-file ./snowflake-key-pair.json
# Secret delivery status, the same as the console's "Secret delivery":
kei connectors get CONNECTOR --workspace Main
#   Secret:      dsn set (generation 3, delivered 2026-11-11T15:00:00Z)
#   Secret:      dsn pending delivery (generation 2)
#   Secret:      dsn not set

# Remote MCP server, from a catalog connector template. The template's kind
# (read from the catalog) picks the path; --kind mcp only checks it. The slug
# defaults to one derived from --label and cannot be changed later. Pass
# --mcp-url when the template has no URL, and --expected-issuer to pin the
# OAuth authorization server the MCP server must use.
kei connectors create --workspace Main --kind mcp --template custom_mcp --label "Grafana (prod)" \
  --mcp-url https://mcp.grafana.example/mcp [--slug grafana_prod] [--expected-issuer https://login.example.com/tenant/v2.0]

# A remote MCP server that takes a static API key (template custom_mcp_api_key,
# auth_method secret_ref): the key is read without echo, or from stdin, one
# line per credential field, sealed to the workspace's runtimes and set before
# anything else is sent.
<secret-manager read> | kei connectors create --workspace Main --template custom_mcp_api_key --label "Internal tools" \
  --mcp-url https://mcp.internal.example/mcp

kei connectors list --workspace Main   # label, slug, kind, provider, state, account model, MCP URL
kei connectors list --workspace Main --manifests   # adds each MCP connector's tool-manifest status

# An MCP connector's tools come only from its approved tool manifest. The
# runtime submits each manifest it observes as a candidate; review it here.
# "tools" is an alias for "manifests".
kei connectors manifests list CONNECTOR --workspace Main
kei connectors manifests show CONNECTOR --workspace Main               # newest candidate, with its changes against the approved manifest
kei connectors manifests show CONNECTOR MANIFEST_ID --workspace Main
kei connectors manifests approve CONNECTOR MANIFEST_ID --workspace Main   # org admins; shows the changes, then asks (or --yes)
kei connectors get CONNECTOR --workspace Main   # http_api: base URL, methods, paths, auth header, secret ref; mcp: slug, MCP URL, issuer
kei connectors update CONNECTOR --workspace Main --add-capabilities github.git.refs.get,github.git.blobs.create --yes
kei connectors update CONNECTOR --workspace Main --remove-capabilities github.git.refs.create --yes
kei connectors update CONNECTOR --workspace Main --capabilities github.git.refs.get,github.git.refs.create --yes # replace the full declared set
kei connectors disable CONNECTOR --workspace Main --yes  # suspends it; every call through it is denied (org admins)
kei connectors enable CONNECTOR --workspace Main         # sets it active again (org admins)
kei connectors delete CONNECTOR --workspace Main --yes   # revokes the connector
```

Every command that takes a `CONNECTOR` accepts its ID or its name (name,
display name or slug) within `--workspace`. When several connectors share
the name, the command stops and lists their IDs; pass one of them instead.

`connectors enable` and `connectors disable` change only the connector's
status through `PATCH /api/v1/data-connectors/{id}?update_mask=status`
(`active` or `suspended`). The catalog allows this for organization owners
and admins only. `disable` asks first unless `--yes` is given.

`connectors update` changes only the connector's declared capabilities through
`PATCH /api/v1/data-connectors/{id}?update_mask=capabilities`. Use
`--add-capabilities` / `--remove-capabilities` for a delta that preserves
existing declarations, or `--capabilities` to replace the full set. New names
must be present in the Catalog's `operation_capabilities` metadata. The command
requires `--yes`; it does not change policies, bindings, OAuth connections, or
credentials. A declaration makes an operation available to authorization—it
does not grant permission to use it.

Missing fields are prompted for, with the schema's labels and defaults. A
secret field is never accepted as a flag: it is read from the terminal without
echo, or from stdin. The CLI seals it to the workspace's runtime
credential-sync keys (the envelope the console uses for model-profile keys),
and only the sealed copies are sent. The runtime stores the secret in the
tenant secret manager, and the connector becomes connected when it does. To
use a secret that is already in your secret manager, pass `--credential-ref
REF` instead.

`manifests show` prints the candidate's tools and its changes since the
approved manifest: `+` added, `-` removed, `~` changed (description or
inputSchema). Tool names and descriptions come from the MCP server, so the
CLI replaces control characters in them before printing. `manifests approve`
needs the manifest's ID (it never picks one), prints the same changes, and
asks before calling the catalog's `:approve` method; pass `--yes` in scripts.
Approving a candidate replaces the connector's current approval.

An OAuth MCP connector's users connect their own accounts (per user), so
`create --template` sends no credential, capability or policy fields: only
the template, the label, and the optional slug, MCP URL and expected issuer.
A `secret_ref` template's connector holds one shared identity instead: the
catalog names each secret in the workspace's credential store, and the CLI
sets each of the template's credential fields with `:setSecret`, sealed like
any other connector secret. It reads and seals them before creating the
connector, so a missing secret or delivery recipient creates nothing. Storing
a secret does not activate the connector; it becomes connected when the
runtime acknowledges delivery.
`--template` cannot be combined with `--provider` or the provider path's
flags. If the catalog accepts a create but does not store
`--expected-issuer` (a catalog that predates it), the CLI deletes the
connector it just created and fails, rather than leave one that would trust
any authorization server.

An `http_api` connector's methods choose its capabilities: each allowed method
declares the connector contract's `http.<method>` capability, so `POST` and
`PATCH` are writes (they need a kei built against kei-connector-contracts
v0.8.0 or later). The registration is checked against the contract before
anything is sent: an https public host without credentials, a relative path
pattern, and a valid header name. The key goes in `Authorization: Bearer`
unless `--auth-header`/`--auth-scheme` say otherwise; the header is always
redacted.

## Manage policies

```sh
kei policy list --workspace Main
kei policy create --workspace Main --group Engineering --deny 'path:**/*.env'
kei policy create --workspace Main --group db-readers --allow tool:mysql_query --connector mysql-seed
kei policy create --workspace Main --group db-readers --allow tool:web_search --no-connector
kei policy test --workspace Main --as group:Engineering 'path:**/*.env'
kei policy test --workspace Main --as user:USER_ID --connector linear --capability create_issue \
  --resource-id issue-123 'tool:create_issue'
kei policy test --workspace Main --as user:USER_ID \
  --tool-args '{"title":"Fix login"}' 'tool:linear_create_issue'
kei policy update deny-env --deny 'path:**/*.env' --workspace Main   # ID or name
kei policy update allow-git --enabled false --workspace Main
kei policy explain --as group:Engineering 'path:**/*.env' --workspace Main
kei policy file --workspace Main --out policy.hujson     # read-only HuJSON export
kei policy delete deny-env --workspace Main --yes        # ID or name
kei policy migration-report --workspace Main               # read-only dry run (ADR-038)

# An agent gets access through group membership (kei policy create --group), not a per-policy scope.
# --agent-id is deprecated and ignored.
```

A `path:` target must start with `/`, `~/` or `**`.

`kei policy test` answers what the runtime decides for a call: `--as` takes a
real subject (`user:ID`, `sp:ID`, `agent:ID`, `group:ID`, `autogroup:member`,
`autogroup:admin`), and a `tool:` target can carry the context of the call:
`--agent` names the agent the harness would run the tool on, `--connector`
(ID or name) and `--capability` describe a harness tool target, `--resource-id`
the exact resource it touches, and `--tool-args` a JSON object of tool
arguments for a connector tool. Flags that do not apply to the target are
rejected. With a catalog that supports call context, tool decisions and reason
codes come from the runtime's policy engine for the supplied context.

Kei releases a connector credential only to a permit that names that
connector. A tool permit (`--allow tool:NAME`) takes `--connector ID|NAME`.
Without it, the workspace's only connector is used and named on stderr. With
no connector or several, the grant is created and a warning says "This tool
will not receive connector credentials". `--no-connector` skips the lookup.
Denies and non-tool targets are unchanged.

`kei policy update POLICY` sends only what you change, in the update mask:
`--allow TARGET` or `--deny TARGET` replaces the target and effect, and
`--enabled true|false` turns the rule on or off. `kei policy explain` prints
the decision, the deciding rule and the rules it outranked for one principal
and target; use `kei policy test` when the call needs agent, connector or
tool-argument context. `kei policy file` prints the workspace's policies as one
HuJSON file (org owner or admin), to stdout or to `--out FILE`.

`kei policies` remains a deprecated alias for `kei policy` and still carries
`update` (with its older `--name`/`--src-pattern`/`--dst-pattern`/`--effect`
flags) and `import`.

A policy with no agent applies to every agent in its workspace. With
`--agent-id`, it applies only to that agent, which must be a ready agent in the
same workspace; otherwise the server returns 400 with the reason. This needs a
catalog with HAI-513 deployed. Older catalogs reject `agent_id` with 400
"invalid request body".

## Grant time-bound access

Standing access belongs on groups. For a just-in-time grant to one user or
agent, use `kei access grant`; the server caps the lifetime (7 days by default).

```sh
kei access grant create --workspace Main --principal user:USER_ID --target connector:linear --ttl 4h --reason 'incident 123'
kei access grant list --workspace Main
kei access grant get GRANT_ID --workspace Main
kei access grant revoke GRANT_ID --workspace Main --yes
```

Decide the requests people file for such access. Approving one creates the
access grant. Both decisions name who gets access to what, in which workspace
and until when, and ask first; pass `--yes` in scripts. Text that people wrote
is shown in quotes, and a long reason is shortened (`get` shows all of it). `--ttl` ends the access
earlier than requested, never later. Listing and deciding need an organization
admin.

```sh
kei access request list --workspace Main
kei access request get REQUEST_ID --workspace Main
kei access request approve REQUEST_ID --workspace Main --ttl 2h
kei access request deny REQUEST_ID --workspace Main --reason 'use the staging connector'
```

## Manage invitations

List the organization's invitations. Every row shows the invitation ID, the
invitee email, the role, the workspace the invitation pins, the status
(pending, accepted or expired) and when it was created and expires. The
invitation token — the secret that lets the invitee join the org — is never
printed, in human or `--json` output:

```sh
kei invitations list [--json]
```

Revoke a pending invitation by invitee email (case-insensitive) or by
invitation ID. The command finds the pending invitation in the list, asks for
confirmation unless `--yes` is supplied, and then revokes it; if two pending
invitations share the email, the command lists them by ID and refuses until
you pass one ID. No token is ever printed, including in errors:

```sh
kei invitations revoke USER@example.com [--yes] [--json]
kei invitations revoke INVITATION_ID --yes
```

Creating invitations is not a CLI command; send them from the console.

## Show and change organization settings

`kei org get` shows your organization and its runtime update policy, and
`kei org update` changes the policy. `--desired-runtime-release` is the oldest
kei-proxy version that counts as up to date (`none` for no minimum). With
`--runtime-update-mode report`, admins see which runtimes are older; `notify`
also shows a notice to people on those runtimes. Neither installs anything. To
rename the organization, use the console.

`kei org settings` shows or changes audit escrow. With escrow on, Kei may add a
key that Kei holds to new audit records, so that Kei can decrypt the tool-call
arguments in them. It is off by default, and turning it on needs at least one
active key of your own (`kei audit keys create`).

```sh
kei org get
kei org update --desired-runtime-release 0.22.0 --runtime-update-mode notify
kei org settings get
kei org settings update --audit-escrow off
```

Both updates say what changes and for whom, and ask first; pass `--yes` in
scripts. They need an organization owner or admin.

## Sync your Entra directory

An organization admin can have Kei sync the organization's groups and members
from Microsoft Entra app-role assignments or one security group. The settings live on your
organization in Kei (`/api/v1/organizations/{org}/directory-sync`); the
organization is the one your `kei login` token is bound to. You need three
GUIDs from Entra: your tenant ID, the client ID of the sync app registration
that has the Kei federated credential, and either the client ID of the app
whose app roles are synced or the object ID of the security group to sync.

```sh
# 1. Save the ids (the first set creates the configuration; dry run is on by default).
kei directory-sync set --tenant-id TENANT_GUID --client-id SYNC_APP_GUID --app-id ROLES_APP_GUID

# Or select one Entra security group by its object ID (mutually exclusive with --app-id).
kei directory-sync set --tenant-id TENANT_GUID --client-id SYNC_APP_GUID --group-id GROUP_GUID

# 2. Turn it on. Runs stay in dry run: nothing is written, each run records what it would do.
kei directory-sync enable

# 3. After the next sync interval, read what it would change.
kei directory-sync report                 # newest run: result, stats, changes
kei directory-sync report --limit 10      # the last 10 runs as a table
kei directory-sync get                    # settings and a last-run summary

# 4. When the report looks right, let it write (optionally create missing users).
kei directory-sync set --dry-run=false [--create-users=true]

# Stop syncing at any time.
kei directory-sync disable
```

`set` changes only the flags you pass (`--tenant-id`, `--client-id`,
`--app-id` or `--group-id`, `--dry-run`, `--create-users`, `--revoke`); booleans take
`=true` or `=false`. `--revoke=true` removes memberships that are no longer
assigned in Entra. `set`, `enable`, and `disable` ask for confirmation; pass
`--yes` in scripts. `get --json` and `report --json` print the API response.
`get` exits 1 with "No directory sync configured." until the first `set`.

## Configure first-party diagnostics eligibility

An organization admin can control which agents and runtime installations are
eligible for Kei-hosted, content-free first-party diagnostics. These commands
use your `kei login` organization and the diagnostics settings APIs; the server
continues to enforce organization-admin authorization.

```sh
kei diagnostics organization get
kei diagnostics organization set --mode opt_in
kei diagnostics agent --workspace Main --agent AGENT_ID --opt-in=true
kei diagnostics installation --installation INSTALLATION_ID --opt-in=true
```

The organization mode is `enabled` or `opt_in` (the default). In `enabled`
mode, all configured agents and installations are eligible; in `opt_in` mode,
explicit agent and installation opt-ins are additive, and an agent opt-in
covers its installations. Set `--opt-in=false` to remove that explicit grant.
Writes ask for confirmation; use `--yes` for scripts. Each command accepts
`--json` to print the API response. The local
`KEI_DIAGNOSTICS_FIRST_PARTY_DISABLED=true` opt-out always wins, including when
the organization mode is `enabled`. These settings do not configure a
customer-owned OTLP destination.

## Manage model profiles and the credential store

Model profiles and the credential store are organization resources in the
Kei API (`/api/v1/organizations/{org}/...`). `kei credential-store` is an
administrative kei CLI command; it calls the Kei API with your CLI login and is
not a kei-proxy call. The organization is the one your
`kei login` token is bound to. Pass `--workspace` (a name or ID) to work with a
workspace's profiles; omit it for organization-level profiles. Profile
arguments accept an ID or a display name; `--agent` takes an agent ID. Writes
require an organization admin.

`kei credential-store get` is read-only and prints only the store reference
and metadata. It never prints stored secret values or backend configuration,
matching `aws secretsmanager describe-secret` and `gcloud secrets describe`.

`kei credential-store put` creates the organization's store, or replaces its
configuration if one exists. It sends `PATCH
/api/v1/organizations/{org}/credential-store` with
`update_mask=secret_backend,backend_config,secret_name_prefix` and
`allow_missing=true` (AIP-134). The API answers 201 when it created the store
and 200 when it updated it. The store attaches to the organization's default
workspace; no `--workspace` flag is needed. `put` requires `--secret-backend`
and `--secret-name-prefix`. `kei credential-store update` sends PATCH with only
the fields you pass and never creates a store.

`--secret-name-prefix` is not a secret name or a secret value. It is the start
of the names Kei generates: Kei appends `-<id>` to it for each secret, so
`my-chat` gives `my-chat-<uuid>` for a model profile key. Use letters, digits
and hyphens, starting with a letter. A secret already in the vault under any
other name is not found.

With `--workspace`, `put` writes the workspace's own store and
`kei credential-store delete --workspace W` removes it, after which the
workspace uses the organization's store again. Both say what changes and ask
first; pass `--yes` in scripts. Secrets are never moved or deleted: those
stored under the old store stay in its backend. Both refuse the default
workspace, because its store is the organization's store. A store that still
holds credentials can't be deleted or pointed at another backend.

An older Kei API without this change (HAI-954) returns 404 or 400 for
PATCH-create, and one without the route returns 405. `put` then says the
catalog needs the HAI-954 update.

`kei credential-store status [--workspace W] [--agent A] [--json]` shows
whether a secret can be delivered in a workspace (or to the runtimes that
serve one agent): the resolved store (organization or workspace override,
backend, status), the number of credential-sync runtimes, `ready`, the
reasons (`no_store`, `store_disabled`, `no_sync_runtime`), and the next step.
It never prints key material. Connector secrets (create and reconnect,
database connectors included) and API-key model profiles (create and update)
check the same readiness first and print the same message, for example
`credential store not ready (no_sync_runtime): <next step>`. With no store,
the next step is the exact `kei credential-store put ...` command; the CLI
never creates a store on its own. A connector that names an external secret
with `--credential-ref` needs an active store but no credential-sync runtime.
So does an API-key model profile created or updated with `--secret-name`;
when a model profile fails with `no_sync_runtime`, the message names
`--secret-name` as the alternative.

```sh
# Create the credential store (or replace its configuration), then change one field.
kei credential-store put --secret-backend aws-secrets-manager \
  --backend-config '{"region":"us-east-1","account_id":"123456789012"}' --secret-name-prefix my-chat
kei credential-store update --secret-name-prefix my-chat-prod
kei credential-store get

# A workspace's own store (an override of the organization's): get --workspace
# reads it; with no override the workspace uses the organization's store.
kei credential-store get --workspace e2e
kei credential-store put --workspace e2e --secret-backend aws-secrets-manager \
  --backend-config '{"region":"us-east-1","account_id":"123456789012"}' --secret-name-prefix e2e-chat
kei credential-store delete --workspace e2e

# A keyless profile does not require a credential store or runtime.
kei model-profiles create --workspace Main --display-name local --endpoint https://llm.internal/v1 \
  --default-model llama-3 --auth-type none --workspace-default

# An API-key profile: the key is read from stdin (or typed without echo).
<secret-manager read> | kei model-profiles create --workspace Main --agent AGENT_ID \
  --display-name openai --endpoint https://api.openai.com/v1 --default-model gpt-4.1 --auth-type api_key
<secret-manager read> | kei model-profiles update openai --workspace Main --rotate-key

# An API-key profile that uses a secret already in the configured credential
# store: no key is read, nothing is delivered, and no credential-sync runtime is
# needed. Pass the secret's name; Kei composes the reference from the store.
kei model-profiles create --workspace Main --workspace-default \
  --display-name openai --endpoint https://api.openai.com/v1 --default-model gpt-4.1 \
  --auth-type api_key --secret-name openai-prod
kei model-profiles update openai --workspace Main --secret-name openai-prod-v2

kei model-profiles list [--workspace Main] [--json]
kei model-profiles get openai --workspace Main
kei model-profiles update openai --workspace Main --default-model gpt-4.1-mini
kei model-profiles set-default PROFILE                    # organization default (org-level profile)
kei model-profiles set-default openai --workspace Main    # workspace default
kei model-profiles assign openai --workspace Main --agent AGENT_ID
kei model-profiles assignment --workspace Main --agent AGENT_ID [--json]
kei model-profiles set-agent-default openai --workspace Main --agent AGENT_ID
kei model-profiles unassign openai --workspace Main --agent AGENT_ID
kei model-profiles readiness openai --workspace Main      # can runtimes reach the provider?
kei model-profiles test --endpoint https://api.openai.com/v1   # validate an endpoint, offline
kei model-profiles test openai --workspace Main           # validate a stored profile's endpoint
kei model-profiles delete openai --workspace Main --yes
```

Agent profile assignments are independent of the profile's workspace/org
`set-default`: `assign` adds an assignment without replacing other profiles,
`assignment` lists all of an agent's assignments (including the default), and
`set-agent-default` marks one assigned profile as that agent's default.
`unassign` requires a PROFILE to avoid accidentally removing an ambiguous
assignment. Agent operations require both `--workspace` and `--agent`.

`kei model-profiles list` displays NAME, ID, MODEL, AUTH, CREDENTIAL, STATUS,
DEFAULT, ENDPOINT, and SECRET in a table. CREDENTIAL is the API's
`credential_source`: `delivered` (a key sealed and delivered through credential
sync), `reference` (a `--secret-name` profile), or `-` (no key). SECRET is the
composed `secret_ref` of a reference profile, and `-` otherwise; `get` and
`--json` print the full response, including `secret_name`, `secret_version`
and `secret_ref`. Revoked profiles remain visible and are marked in
STATUS. Use `--json` to print the API response as JSON.

An API key is never accepted as a flag and is never printed. The CLI seals it
to the credential-sync keys of the runtimes in the profile's scope (the
agent's runtimes, or the workspace's for a workspace default) with the same
KMP1 envelope used for connector secrets; only the sealed copies are sent.

`--secret-name NAME [--secret-version VERSION]` (create and update,
`--auth-type api_key` only) is the alternative to credential sync: you write
the key into a configured credential store yourself (the organization's store,
or the workspace's override), and Kei stores only the reference. The API
composes the reference from that store's vault, region or project and never
adds its `secret_name_prefix`; a secret in another vault needs that vault
configured as the workspace's override store
(`kei credential-store put --workspace WS ...`). `--secret-version` pins an
Azure Key Vault version (32 hex characters) or a GCP Secret Manager version
number; AWS Secrets Manager takes none. On update, the name and version
replace the reference together, so leaving out `--secret-version` clears a
pinned version.

The CLI reads no key (a key piped on stdin with `--secret-name` is an error;
stdin is never read from a terminal or device, and an open pipe with no data
is not waited on), seals nothing, and still resolves the scope's credential
store, which must be active. It checks only the name's shape (Azure: 1-127 of
`0-9A-Za-z-`; AWS: 1-512 of `A-Za-z0-9/_+=.@-`; GCP: 1-255 of `a-z0-9-`,
starting with a letter), and rejects a value shaped like an API key or token
(`sk-`, `sk-ant-`, `sk-proj-`, `ghp_`, `xoxb-`, `AKIA`, a JWT, and similar)
without echoing it; the API checks the name against the store's backend. A
reference profile is active
immediately, and the runtimes that use it need read access to that secret.
`--secret-name` cannot be combined with `--rotate-key` or `--auth-type none`.
It needs a Kei API with HAI-1190.

Create and update validate `--endpoint` locally with the same rule as the
console and API, before making a request. Invalid endpoints print the specific
failed rule and exit 1.

`kei model-profiles test` does what the console's model-profile **Test**
button does: it checks the endpoint and does not contact the provider. The
endpoint must be an `https` URL with a host and no embedded credentials, query,
or fragment (the console's and the API's rules; the CLI always applies the
production rule, so `http` is rejected). On success it prints
`Configuration is valid; provider credentials will be verified by credential
sync.` and exits 0; otherwise it names the failed rule and exits 1, without
printing the URL. `--endpoint` makes no network request and needs no login;
`test PROFILE` reads the stored profile and checks its endpoint. To see whether
runtimes can actually reach the provider, use `readiness`.

## Search and export audit records

`kei audit query` searches one workspace's tool-call audit records, the same
search as the console's Audit page (`GET /api/v1/audit:query`). The workspace
is a name or an ID; without `--workspace` it is `KEI_WORKSPACE`, the workspace
saved with `kei workspaces use`, or the organization's default workspace.
`--agent` takes an agent name or ID, and `--user` a user ID or email.

```sh
kei audit query --workspace prod --decision deny --from 2026-12-01T00:00:00Z
kei audit query --workspace prod --agent support-bot --limit 100 --json
kei audit query --workspace prod --limit 50 --offset 50   # the next page
```

`kei audit export` exports a workspace's records as NDJSON (`--format json`,
the default) or CSV. The export runs on the server as a long-running operation
(AIP-151): without `--wait` the command prints the operation name and returns;
with `--wait` it polls the operation for up to 10 minutes and prints the
download URL, which expires; with `--wait --out FILE` it saves the file
(mode 0600) instead. When records were too large for the export, the file does
not have them: a warning on stderr says how many, and `--json` shows the number
as `records_left_out`. The exit code stays 0. Exporting needs an organization
owner or admin.

```sh
kei audit export --workspace prod --format csv --from 2026-12-01T00:00:00Z --wait --out audit.csv
```

To read one record's encrypted tool arguments, pass its span ID to
`kei audit decrypt --record` (see `kei audit keys`).

## Transcript capture

`kei transcripts enable --workspace WORKSPACE_ID --confirm-workspace "Main" --terms-version VERSION`
checks the `transcript_capture` feature flag, the paid entitlement and retention,
and an active Kei-managed recipient key before it enables capture. It shows the
capture disclosure and requires the exact workspace name with
`--confirm-workspace NAME`; `--yes` does not skip that typed confirmation.
`--no-kei-key` is available only when an active customer transcript key exists
and requires the exact disclosure `If you lose your keys, Kei cannot recover
these transcripts.` through `--confirm-key-disclosure`.

`kei audit keys create --purpose transcript` creates a hybrid post-quantum
recipient and completes the catalog proof-of-possession challenge. It stores the
private key in a new local file with mode 0600 (`--private-key-out PATH` can
select the path); move that file to your secret manager and remove the local
copy. The CLI does not yet have a secret-manager write resolver for this key.

The transcript entitlement projection includes retention but has no supported
price/config field, and ADR-055 §7 defines no price API for the CLI. The CLI
therefore reports price as unavailable rather than inventing a value or route.

## Rotating a runtime credential into AWS Secrets Manager

When a runtime's Kubernetes secret is owned by an ExternalSecret that syncs
from AWS Secrets Manager, the authoritative store is AWS. Rotate the credential
and update the AWS secret in one pipeline:

```sh
kei bot credential --installation INSTALLATION_ID --rotate \
  | ./scripts/update-aws-secret.sh kei-discord kei_runtime_token
```

`scripts/update-aws-secret.sh` reads the token **only from stdin**, updates
exactly one JSON property (default `kei_runtime_token`) of the secret's
`SecretString` with `jq --rawfile`, and calls `aws secretsmanager
put-secret-value` using `file://` input. The token is never placed in argv,
stdout, stderr, a temp filename, or shell history, and all other JSON fields are
preserved. The second argument is the property name; omit it to use the default
`kei_runtime_token`.

**Preflight first — before you rotate.** The rotation happens in the CLI *before*
the script runs, so a failed destination check cannot prevent the rotation. If
the write fails, the one-time token is consumed and you must rotate again. Verify
the destination is healthy first:

```sh
# 1. Confirm the AWS secret exists and is a JSON object (do this BEFORE rotating).
aws secretsmanager get-secret-value --secret-id kei-discord \
  --query SecretString --output text | jq -e 'type == "object"'
# 2. Confirm you can write to it.
aws secretsmanager describe-secret --secret-id kei-discord
```

The script prints only `Updated property 'kei_runtime_token' on secret
'kei-discord'.` on success. After the AWS secret is updated, the ExternalSecret
syncs it to the cluster; restart the runtime pod if it does not pick up the new
value automatically.

### Key naming

The runtime reads the `KEI_RUNTIME_TOKEN` environment variable. In the
Discord/AWS deployment the token is stored in the AWS secret's lowercase
`kei_runtime_token` JSON property, which the ExternalSecret maps onto the
Kubernetes secret key the deployment consumes. Pass that property name as the
script's second argument (it is the default).

## End-to-end tests

Changes to `kei connect` or `kei bot connections` also need a manual run of the
end-to-end suite in the `kei` repo:
[`tests/harness-e2e/README.md`](https://github.com/HaikeiLabs/kei/blob/main/tests/harness-e2e/README.md).

## Release process

Releases are built and published by `.github/workflows/release.yaml`. For
the step-by-step runbook (prerequisites, watching a run, and what to do when
a run is skipped or fails), see [docs/release.md](docs/release.md).

### How a release runs

The workflow has three jobs:

1. **Authorize manual release.** Runs only for `workflow_dispatch`. It
   fails unless the person dispatching has `admin` permission on the
   repository (a repository or organization owner). It is skipped on tag
   pushes.
2. **Validate tag.** Resolves the release tag and rejects anything that is
   not `vMAJOR.MINOR.PATCH[-prerelease]`. It sets the channel: `prerelease`
   for tags containing `-rc.`, `-alpha.`, or `-beta.`, and `stable`
   otherwise. On a dispatch it also fails if the calculated tag already
   exists.
3. **Release.** Runs only when Validate tag succeeded. On a dispatch it
   first creates and pushes the calculated tag. It then imports the GPG
   signing key, checks the runner's AWS identity and bucket access, confirms
   the pinned kei-proxy archive exists, and runs GoReleaser to build, sign,
   and upload the artifacts. After that it uploads `install.sh`, checks the
   published checksums and installer for leaked credentials, and, for stable
   releases only, writes `latest.txt`.

Validate tag and Release run on the self-hosted `kei-cli-release` runner. The
runner Pod gets its AWS identity from IRSA, a dedicated IAM role for the
release service account. No AWS credentials, OIDC role ARN, or
`configure-aws-credentials` step appear in the repository or the workflow.

### Cutting a release

**Tag push.** Tag a commit on `main` and push the tag:

```sh
git fetch origin
git tag vX.Y.Z origin/main
git push origin vX.Y.Z
```

Before #44, tag pushes silently skipped the Release job. Since #44, a tag
push releases.

**Manual dispatch.** Let the workflow calculate the next version from the
highest stable `vX.Y.Z` tag, then create and push that tag itself:

```sh
gh workflow run release.yaml -R HaikeiLabs/kei-cli -f bump=patch   # or minor, major
```

`bump` defaults to `patch`. A dispatch requires a repository or organization
owner. For anyone else, Authorize manual release fails and nothing is
released. A dispatch releases the head of the ref it is started on, which is
normally `main`.

### The `release` environment

The Release job runs in the `release` GitHub environment. The environment
holds the `GORELEASER_SIGNING_KEY` secret, the ASCII-armored GPG private key
for `kei-cli-releases@haikeilabs.com`. The environment has no required
reviewers and no branch policy. The owner check for a dispatch lives in the
workflow, not in the environment.

Optional repository variables. None are set today, so the defaults apply:

| Variable | Default | Purpose |
|---|---|---|
| `AWS_REGION` | `us-east-1` | Region of the releases bucket |
| `AWS_S3_RELEASES_BUCKET` | `kei-cli-releases` | Releases bucket |

The kei-proxy version is pinned by the `KEI_PROXY_VERSION` file at the repo
root — see the [Bundled kei-proxy](#bundled-kei-proxy) section below.

### What gets published

Everything goes to `s3://kei-cli-releases/kei-cli/`. The public URL is
`https://kei-cli-releases.s3.us-east-1.amazonaws.com/kei-cli/`. Versioned
paths use the version without the leading `v`:

```
kei-cli/
  install.sh                          curl installer; overwritten every release, no-cache
  latest.txt                          latest stable version, e.g. 0.1.6; stable releases only
  <version>/
    kei-cli_<version>_macOS_arm64.tar.gz
    kei-cli_<version>_macOS_x86_64.tar.gz
    kei-cli_<version>_Linux_arm64.tar.gz
    kei-cli_<version>_Linux_x86_64.tar.gz
    kei-cli_<version>_checksums.txt   SHA-256 of every artifact
    kei-cli_<version>_checksums.txt.sig   armored GPG signature of the checksums
    kei-cli_<version>_source.tar.gz
```

Each archive contains `kei`, `LICENSE`, `README.md`, and the pinned `kei-proxy`
for the same platform. A prerelease publishes its `<version>/` directory and
`install.sh`, but leaves `latest.txt` alone. Install a prerelease with
`-v <version>`. GitHub Releases are disabled; S3 is the only distribution
channel. Public reads come from the bucket policy, not object ACLs.

### Verifying a release

```sh
BASE=https://kei-cli-releases.s3.us-east-1.amazonaws.com/kei-cli
curl -fsSL "$BASE/latest.txt"                      # stable releases: prints the new version
V=0.1.6                                            # the version you released
A="kei-cli_${V}_macOS_arm64.tar.gz"
curl -fsSLO "$BASE/$V/$A"
curl -fsSLO "$BASE/$V/kei-cli_${V}_checksums.txt"
shasum -a 256 -c --ignore-missing "kei-cli_${V}_checksums.txt"   # expect: <archive>: OK
```

On Linux, use `sha256sum -c --ignore-missing` instead. A fresh install with
the curl installer is also an end-to-end check, because it verifies the same
checksum. See [docs/release.md](docs/release.md#4-verify-the-release) for the
signature check.

### Upgrading from 0.1.5 or earlier (one time)

`kei upgrade` in 0.1.5 and earlier runs
`go install github.com/HaikeiLabs/kei-cli@<version>`. The entrypoint moved to
`cmd/kei` in 0.1.6 (#38), so that command no longer builds. Reinstall once,
using either method:

```sh
curl -fsSL "https://haikeilabs.com/install.sh" \
  | sh -s -- -d "$HOME/.local/bin"
```

The old `go install` path produced a binary named `kei-cli`, so after
reinstalling you can remove any leftover `$(go env GOPATH)/bin/kei-cli`.
From 0.1.6 onward, `kei upgrade [--version VERSION]` upgrades from S3 and
replaces the running executable after checksum verification.

### Bundled kei-proxy

Each CLI archive bundles the kei-proxy binary for its platform, pinned by
the `KEI_PROXY_VERSION` file at the repo root. During the release,
`scripts/fetch-proxy.sh` reads the pin from that file and downloads
`s3://kei-cli-releases/kei-proxy/<version>/kei-proxy_<version>_<OS>_<ARCH>.tar.gz`
using the runner's IRSA identity. `<OS>` is `macOS` or `Linux`, `<ARCH>` is
`x86_64` or `arm64`, and `<version>` has no leading `v`, even when the pin
does. Each archive is checked against its SHA-256 in
`kei-proxy_<version>_checksums.txt` from the same directory before it is
extracted; a missing file, a missing line or a mismatch fails the fetch. The
Release job fails early if that proxy release does not exist, and again if
the fetched binary's `--version` does not match the pin. A CI workflow
(`verify-proxy-pin.yaml`) checks the same on every PR so the pin cannot drift
unnoticed.

**To bump the pin** when a new kei-proxy is released, edit the
`KEI_PROXY_VERSION` file at the repo root and change the version string
(one line, `vX.Y.Z`). Commit and push — the PR CI verifies the new pin is
valid and the artifact exists.

The installer installs `kei-proxy` when the archive contains it. Older
archives without it still install normally.

For a local test build with no upload and no signing:

```sh
AWS_S3_RELEASES_URL_BASE=https://kei-cli-releases.s3.us-east-1.amazonaws.com \
AWS_S3_RELEASES_BUCKET=kei-cli-releases AWS_S3_RELEASES_REGION=us-east-1 \
GORELEASER_SKIP_SIGN=1 make snapshot
```

Artifacts land in `dist/`. Run `make clean` to remove them.

## Scope

The CLI currently supports login and logout, installation metadata, agent
assignment, installation status, and self-upgrade for the Teams, Discord, and
Slack platform identifiers. Runtime deployment workflows are intentionally
outside the CLI's scope.
