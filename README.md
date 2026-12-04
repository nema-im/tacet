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
`~/.local/bin`. Pin a version with `TACET_VERSION=0.1.0`, pick the directory
with `TACET_INSTALL_DIR`.

From source:

```
go install github.com/nema-im/tacet/cmd/tacet@latest    # from source
```

In a Dockerfile or CI image, copy the static binary from the image:

```dockerfile
COPY --from=ghcr.io/nema-im/tacet:0.1 /usr/local/bin/tacet /usr/local/bin/tacet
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
    servers), else `TACET_OP_ACCOUNT` (or `OP_ACCOUNT`) with the
    account name shown in the 1Password app, which then asks for approval. The
    desktop app sign-in needs a build with cgo (the default on macOS).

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
tacet ci ls|set|rm [NAME]                         GitLab CI/CD variables from your secrets
tacet run -- COMMAND [ARGS...]                    run with the secrets in the environment
```

Every command takes `--stage NAME` (default `$TACET_STAGE`, else `dev`) and
`-f PATH` for the manifest. Files can be moved with `TACET_HOME`,
`TACET_BINDINGS`, `TACET_STORE` and `TACET_IDENTITY`.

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
