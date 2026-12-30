# tacet

**Secrets stay silent.** A project says *which* secrets it needs in `tacet.yml`.
*Where* each value lives is up to you: an encrypted store on disk, 1Password,
or a tacet server. tacet resolves the values when a command starts. They never
end up in the repository, in a `.env.local` or on disk in plain text.

```
$ cat tacet.yml
version: 1
project: nema/slack
secrets:
  GITLAB_TOKEN: {}
  SLACK_CLIENT_SECRET: {}
  SLACK_SIGNING_SECRET: { optional: true }

$ tacet check --stage prod
nema/slack (stage prod)
  ✓  GITLAB_TOKEN          local://shared/gitlab-token
  ✗  SLACK_CLIENT_SECRET   not linked
  -  SLACK_SIGNING_SECRET  optional, not linked
1 required secret(s) not ready

$ tacet run --stage prod -- docker compose up -d
```

## Install

```
curl -fsSL https://raw.githubusercontent.com/nema-im/tacet/main/install.sh | sh
```

Linux and macOS, amd64 and arm64. The script verifies the download against the
release's `.sha256` file and installs to `/usr/local/bin` if writable, else
`~/.local/bin`. Pin a version with `TACET_VERSION=0.7.0`, pick the directory
with `TACET_INSTALL_DIR`.

From source:

```
go install github.com/nema-im/tacet/cmd/tacet@latest    # from source
```

In a Dockerfile or CI image, copy the static binary from the image:

```dockerfile
COPY --from=ghcr.io/nema-im/tacet:0.7 /usr/local/bin/tacet /usr/local/bin/tacet
```

Windows binaries are on the [releases page](https://github.com/nema-im/tacet/releases).
Signing in through the 1Password desktop app needs the macOS build (or a
`go install` with cgo); Linux and Windows builds sign in with a service account.

## Why

The same token copied into dozens of `.env.local` files cannot be rotated in one
place, is easy to commit by accident and ends up in backups nobody remembers.
tacet keeps one value per secret and lets every project point at it.

## Concepts

- **Manifest** (`tacet.yml`, in the repository): the names of the secrets a
  project needs. No values, no paths, nothing about any backend.
- **Bindings** (`tacet.bindings.yml`, next to the manifest and committed): per
  stage, which reference each secret points at. References are not secret, so
  a server or CI job that checks out the repository resolves the same way.
  Your own `~/.config/tacet/bindings.yml` overrides them (`--user`). tacet
  never imposes a layout; you choose every reference.
- **Reference**: `scheme://path`. The scheme picks the backend, the path means
  whatever that backend makes of it.
- **Backend**: where values live. Available now:
  - `local://` — one [age](https://age-encryption.org)-encrypted file per secret.
    Every file is encrypted to all recipients in `<store>/.recipients`, so a
    laptop, a CI job and a server can each use their own identity. The store
    holds no plain text and can be kept in git.
  - `op://vault/item/field` or `op://vault/item/section/field` — a field in
    1Password, through the official SDK. Vaults, items, sections and fields
    match by ID, else by title (ignoring case); titles containing `/` must be
    referenced by ID. `tacet set` creates a missing item (category API
    Credential, tag `tacet`) or field (concealed); it never creates vaults.
    Sign-in: `OP_SERVICE_ACCOUNT_TOKEN`, `TACET_OP_TOKEN_FILE` or the file
    `~/.config/tacet/op-token` (mode 0600) for a service account (CI,
    servers), else the 1Password app: `tacet config set op-account ACCOUNT`
    (or `$TACET_OP_ACCOUNT` / `$OP_ACCOUNT`) with the account name, sign-in
    address or account ID shown in the app, which then asks for approval. The
    desktop app sign-in needs a build with cgo (the default on macOS).

## Touch ID on macOS

With desktop sign-in, tacet starts a local helper on the first 1Password
request. Approve once, then run more commands in the same terminal tab.
The helper reuses the SDK client. Each command reads current values from
1Password. There is no token file or shared cache of secret values.

The helper exits after 10 minutes without a request. Run `tacet lock` to
end it early for the current account and terminal. Locking 1Password also
[revokes the SDK approval](https://developer.1password.com/docs/sdks/concepts/).

The helper checks the macOS user and POSIX process session of each caller.
Other programs in that same session can use the approved account, including
for writes. Only run trusted programs there. A new tab or a tool that starts
a new session for each command needs a separate approval. To use a fresh
client for each invocation, run `tacet lock` and set
`export TACET_OP_SESSION=off`. Service accounts always bypass the helper.

## Adding a secret by your team's rules

`tacet add KEY` creates a new entry in 1Password, adds KEY to `tacet.yml` and
links it, so nobody has to remember which vault, which title format and which
field names the team agreed on. Those rules live in a file you write
(`~/.config/tacet/conventions.yml` or `$TACET_CONVENTIONS`); tacet ships none.

```yaml
version: 1
companies: {nema: Nema}
purposes:                       # decides the vault
  - {name: ci, vault: "{company} CI", stages: [ci]}
  - {name: runtime, vault: "{company} Server", stage_in_title: true}
title: "{project} - {service} {kind}{stage}"
tags: [tacet]
strip_prefixes: [DOCKER_]
words: {api: API, id: ID}       # spelling in titles
services:                       # brand spelling; the URL gives the item its logo
  slack: {name: Slack, url: https://slack.com}
plain_fields: [client_id]       # stored visibly, everything else concealed
```

```
$ tacet add DOCKER_SLACK_BOT_TOKEN --stage prod
DOCKER_SLACK_BOT_TOKEN (nema/modules/slack, stage prod)
  vault    Nema Server
  item     nema.modules.slack - Slack Bot Token (prod)  (new item)
  field    bot_token
  website  https://slack.com
  tags     tacet
create? y = yes, e = edit, n = cancel [y]:
value for DOCKER_SLACK_BOT_TOKEN:
```

The project prefix comes from the manifest's `project`, service, kind and
field from the variable name, the vault from the stage. If the vault already
has an item for the same service (say the Slack OAuth App), tacet offers to
add the field there instead. `add` never overwrites a value (that is
`tacet set`). Without a terminal it needs `--yes`; `--dry-run` shows the
proposal; `--item`, `--field`, `--service`, `--kind`, `--purpose`, `--url`
override any part.

## Settings

`tacet config` shows your defaults and where each comes from; `tacet config
set` keeps them in `~/.config/tacet/config.yml`, so nothing has to go into a
shell profile:

```
$ tacet config set op-account my.1password.eu   # sign in through the 1Password app
$ tacet config set stage dev                    # stage when --stage is not given
$ tacet config set projects ~/code              # where tacet profile --all looks for projects
$ tacet config
/Users/me/.config/tacet/config.yml
  stage       dev              (config)
  op-account  my.1password.eu  (config)
  projects    /Users/me/code   (config)
```

An environment variable wins over the file (`TACET_STAGE`, `TACET_OP_ACCOUNT`,
`OP_ACCOUNT`, `TACET_PROJECTS`), a flag wins over both; `tacet config` says when one does.

## Profiles

Some facts are not secret but repeated in every project: the company name and
address in legal notices, mail footers and invoices. A profile keeps them in
one file, and each project gets a generated JSON file to read them from.

Profiles are separate from secrets. They never pass through 1Password or the
local store, need no sign-in, and the generated file is meant to be committed.
Do not put anything confidential in a profile.

```yaml
# ~/.config/tacet/profiles.yml (or profiles.json, or $TACET_PROFILES)
version: 1
profiles:
  acme:
    name: Acme Example Ltd
    street: 1 Example Street
    postcode: "01234"
    city: {de: Musterstadt, en: Exampletown}
    former:                        # earlier values, never written into a project
      - {until: "2026-01-31", find: ["9 Old Road"]}
```

The fields are yours to choose. Values are strings, or maps and lists of
strings; quote postcodes and dates. Other keys next to `profiles` are ignored.

```yaml
# tacet.yml
version: 1
project: acme/site
profile:
  use: acme
  write: app/profile.json
```

```
$ tacet profile sync           # writes app/profile.json, commit it
  ✓  acme/site  app/profile.json (acme): written, commit it
$ tacet profile check          # exit 1 if the file is missing or out of date
$ tacet config set projects ~/code
$ tacet profile sync --all     # after a change: every project below ~/code
$ tacet profile show           # the profiles and the projects that use them
```

Builds read the committed file and need neither tacet nor the profiles file.
`tacet profile check` compares against the profiles file, so a CI job that runs
it needs that file as well (`TACET_PROFILES`).

`profile:` needs tacet 0.7 or newer. Older versions reject a `tacet.yml` with a
field they do not know, for every command, so update tacet on servers and in CI
before adding it.

## CI variables

`tacet ci set NAME` copies a secret into a GitLab CI/CD variable, masked,
hidden and protected by default; `tacet ci ls` shows the variables (names
and flags only), `tacet ci rm NAME` removes one.

```
$ tacet ci set OP_SERVICE_ACCOUNT_TOKEN --group nema --from "op://Infra/tacet - Service Account (nema-ci)/credential"
created OP_SERVICE_ACCOUNT_TOKEN in group nema from op://Infra/… (masked, hidden, protected)
$ tacet ci set SENTRY_AUTH_TOKEN --stage ci          # the binding of SENTRY_AUTH_TOKEN, into this project
```

The GitLab URL and token come from `$TACET_GITLAB_URL` / `$TACET_GITLAB_TOKEN`
or from the conventions file, where the token is itself a reference, per
top-level group:

```yaml
ci:
  gitlab:
    url: https://gitlab.example.com
    token: "op://Infra/GitLab Token ({group})/token"
```

With `--repo OWNER/REPO` (optionally `--github-env ENV`) or `--org ORG` the
same commands write GitHub Actions secrets. The value is sealed to the
repository's or organization's public key (libsodium sealed box) before it
leaves tacet; GitHub never shows it again. Organization secrets are visible
to private repositories unless you give `--visibility all|selected`.

```
$ tacet ci set NPM_TOKEN --repo nema-im/tacet --from "op://Nema CI/npm/token"
created NPM_TOKEN in GitHub nema-im/tacet from op://Nema CI/npm/token (sealed)
$ tacet ci set DEPLOY_KEY --repo nema-im/site --github-env production --stage ci
$ tacet ci ls --org nema-im
```

GitHub's token comes from `$TACET_GITHUB_TOKEN`, else the conventions file
(`{owner}` is the repository owner or organization), else the GitHub CLI
(`gh auth token`). It needs permission to manage Actions secrets.

```yaml
ci:
  github:
    token: "op://Infra/GitHub Token ({owner})/token"
```

Browse a backend without seeing any value:

```
$ tacet ls op://
Nema Prod/
Shared/
$ tacet ls op://Shared/GitLab
credential  (concealed)
```

## Commands

```
tacet init [--project NAME] [--from .env.local]   create tacet.yml (takes names, not values)
tacet identity [--classic]                        create or show your age identity (post-quantum)
tacet add KEY [--dry-run]                         new secret in 1Password, named by your conventions
tacet link KEY REF                                bind KEY to a reference
tacet unlink KEY                                  remove a binding
tacet ls [REF]                                    browse a backend (names only)
tacet set KEY [--ref REF]                         store a value (stdin, hidden on a terminal)
tacet import FILE [--prefix REF] [--dry-run]      move values from an existing .env file
tacet check [--verify]                            manifest ↔ bindings ↔ backends, no values shown
tacet diff FILE...                                same values as these .env files? (no values shown)
tacet export [--format sh|dotenv]                 eval "$(tacet export)"
tacet ci ls|set|rm [NAME]                         GitLab CI/CD variables or GitHub Actions secrets
tacet profile show|sync|check [--all]             shared facts that are not secret, as JSON in your projects
tacet run -- COMMAND [ARGS...]                    run with the secrets in the environment
tacet lock                                        end this terminal's 1Password session (macOS)
```

Every command takes `--stage NAME` (default `$TACET_STAGE`, else `tacet config set stage`, else `dev`) and
`-f PATH` for the manifest. Files can be moved with `TACET_HOME`,
`TACET_BINDINGS`, `TACET_STORE`, `TACET_IDENTITY` and `TACET_PROFILES`.

## Moving a project over

```
tacet init --project nema/slack --from .env.local   # then delete what is configuration, not secret
tacet identity
tacet import .env.local --stage prod --prefix local://nema/slack/prod --dry-run
tacet import .env.local --stage prod --prefix local://nema/slack/prod
tacet link GITLAB_TOKEN local://shared/gitlab-token --stage prod   # share one value
tacet check --stage prod --verify
tacet diff .env .env.local --stage prod   # nothing lost? then delete .env.local
```

## Sharing a local store

Add the public key of each machine (`tacet identity` on that machine) as a line
to `<store>/.recipients`. Secrets written before that must be written again
(`tacet set`) to include the new recipient.

New identities are post-quantum: age's hybrid ML-KEM-768 + X25519 keys
(`age1pq1...`), safe as long as either of the two holds. age refuses to mix
them with classic X25519 keys in one file, since the classic key would undo
the protection. A store is therefore all post-quantum or all classic. To join
an older classic store, create your identity with `tacet identity --classic`;
to move a store over, give every machine a new identity, replace `.recipients`
and write the secrets again.

## Roadmap

- interactive linking: pick vault, item and field when `check` finds an unlinked secret
- re-encrypting a store after its recipients change
- `tacet://` backend: a tacet server with per-project access, GitLab CI sign-in
  through `id_tokens`, audit log, end-to-end encrypted
- hosted tacet for teams that neither want a local store nor run a server

## Build

```
go build ./cmd/tacet
go test ./...
```

## License

MIT
