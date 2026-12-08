# Contributing to Muster

Thank you for helping. This guide covers how work is proposed, how a pull request is built and what it must prove.
[`AGENTS.md`](AGENTS.md) is the detailed guide for everyone who writes code for Muster, people and coding agents alike;
read it before your first pull request. Terms such as Alert Group, Route or Destination have the meaning given in
[`CONTEXT.md`](CONTEXT.md).

## Proposing work

Open an issue with one of the forms:

- **Bug** — something does not work as documented.
- **Feature** — a change in behaviour you would like to see.
- **Integration request** — an alert source or a messenger Muster should talk to.
- **Story proposal** — a piece of work described as a problem, a proposed capability and ideas for its acceptance.

Implementation work is planned as story contracts in [`design/stories/`](design/stories/README.md). A story is one pull
request that delivers one observable behaviour; its issue, titled `S-NNN: <title>`, is generated from the story file.

## Development setup

You need Go 1.27, Node 24 (see `.node-version`), pnpm 12, GNU make and git. With the default `GOTOOLCHAIN=auto`, the
`go` command fetches the toolchain that `go.mod` asks for. Install pnpm with `npm install -g pnpm@12`: it switches to
the exact version that `packageManager` in `web/package.json` pins. The Makefile runs pnpm from the repository root,
which has no `package.json`, so with corepack also run `corepack install -g pnpm@<that version>`; otherwise corepack
starts its default pnpm, which refuses the project. The Makefile installs its pinned tools (golangci-lint,
go-test-coverage, go-licenses, govulncheck, gremlins, helm, kubeconform, oras, promtool) into `bin/tools/` on first use,
built with the project's toolchain. `make compose-check` also needs the Docker CLI with the compose plugin, but no
running daemon; `make dev-db` and `make dev` need Docker with the compose plugin and a running daemon. `make e2e-go`
also pulls the example bridge's image (`ghcr.io/muster-io/muster-example-bridge`, pinned by digest in
`test/e2e/bridge_example_test.go`) from GitHub Container Registry and runs it with host networking, so it needs Docker
Engine on Linux, as on the CI runners.

The Makefile is the only entry point:

| Target | Does |
|---|---|
| `make help` | lists the targets (the default goal) |
| `make fmt` | formats Go code (gofmt and goimports through golangci-lint) and the SPA (oxfmt) |
| `make lint` | checks licence headers and the Go module lists of the Renovate configuration, runs golangci-lint, Redocly on the spec, TypeScript type check, oxlint and oxfmt check |
| `make lint-arch` | runs the architecture lints (see AGENTS.md) |
| `make test` | runs the unit tests and the coverage gate: 95 % for `internal/groups`, `routing`, `delivery` and `timers`, 80 % for every other package |
| `make test-race` | the same with the race detector |
| `make generate` | runs code generators for the OpenAPI server and clients and the route tree |
| `make generate-check` | regenerates and fails if generated files are not current |
| `make build` | builds the SPA, then `bin/muster` with the version and the commit |
| `make licenses` | checks dependency licences for shipped artifacts and reports tooling licences |
| `make vulncheck` | finds vulnerable Go code and high SPA advisories |
| `make mutation` | runs mutation testing over the core packages |
| `make helm-check` | lints the chart, renders it with default and all-options values, validates both with kubeconform, and checks its alert rules and dashboard against reference.md and the metric catalogue |
| `make rules-test` | renders the chart's alert rules and runs their unit tests in `deploy/helm/muster/tests/rules/` with promtool |
| `make compose-check` | checks the compose example with `docker compose config` |
| `make dev-db` | starts the development PostgreSQL on `127.0.0.1:55432` with Docker Compose, with `autovacuum_naptime` at 5 s, so that the load test's new database is analyzed while its tables grow, as a long-running one already is |
| `make dev` | starts the development PostgreSQL, builds the binary and runs `muster dev` |
| `make e2e` | builds the binary and runs the end-to-end suites on `muster dev`, Go and then Playwright; `E2E_REPLICAS=2` runs the Go suite with two replicas |
| `make e2e-go`, `make e2e-web` | runs one of the two suites: the Go suite, or the Playwright specs of the SPA; `TEST_SHARD=i/n` runs shard i of n of the Go suite and `E2E_WEB_SHARD=i/n` shard i of n of the Playwright specs, as CI does |
| `make load-test` | runs the load test against a running `muster dev`; `LOAD_TEST_FLAGS` passes `-rate` and `-duration` |
| `make ci` | runs the pull-request tier locally: `lint`, `lint-arch`, `generate-check`, `licenses`, `test-race`, `build` |
| `make clean` | removes `bin/`: the binary, the coverage profile and the installed tools |

`muster dev` starts the fake Alertmanager, Mattermost and Telegram servers on `127.0.0.1:19093`, `127.0.0.1:18065` and
`127.0.0.1:18081`, a second fake Mattermost server on `127.0.0.1:18066`, the fake bridge on `127.0.0.1:18094` and the
fake Slack server on `127.0.0.1:18097`, and prints their addresses; each records its requests at `/_fake/requests` and
takes scripted faults at `/_fake/faults`. Both Mattermost servers and the Telegram server also serve a second bot, with
the published tokens `muster-dev-mattermost-token-b` and `234567:dev-telegram-token-b`, so that several Connections of
one messenger can be tried; `muster dev` creates no Connection for them. The fake bridge serves two bots as well:
`muster-dev-bridge-token`, which the demo Connection "Example Bridge" uses in poll mode, and
`muster-dev-bridge-token-b`, for which `muster dev` creates no Connection; `/_fake/config` changes what its `info` says,
such as the protocol version, the features or the event delivery modes. The fake Slack server serves two Slack apps,
each a workspace with a bot, so that Slack Connections can be tried without a workspace: the bot token
`xoxb-muster-dev-slack-token` with the app-level token `xapp-muster-dev-slack-token`, which the demo Connection "Example
Slack" uses in `socket` mode, and `xoxb-muster-dev-slack-token-b` with `xapp-muster-dev-slack-token-b`, for which
`muster dev` creates no Connection; their Slack signing secrets are `muster-dev-slack-signing-secret` and
`muster-dev-slack-signing-secret-b`. Under `muster dev` a Slack Connection whose bot token is one of these calls the
fake server instead of `slack.com`; `/_fake/config` sets the scopes of each app, the revoked tokens, the tokens answered
as a person's, the app of each token, the channels of each app, merged by id, a page size for `conversations.list`, the
`request_url` of each app, its Interactivity Request URL, the `extra_connections` of each app, the Socket Mode
connections of other programs that its `hello` counts, and `messages_tab_off`, the apps whose Messages tab is off, whose
bot's direct messages to a person answer `messages_tab_disabled`; both apps have the channel `C0FAKEALERTS` "alerts",
with the bot, and `C0FAKEOTHER` "other", without it, and the people `U0FAKEALICE`, `U0FAKEBOB`, `U0FAKECAROL` and
`U0FAKEDORA` are in every channel with the bot. Each app's directory pages them with `users.list` over three pages,
beside Slackbot, two accounts whose display name is "Sam", a bot whose display name is "Bob", the app's bot user and a
deleted account whose display name is "bob"; `users.lookupByEmail` finds them by `alice@example.org` and the like in any
letter case, `users.info` by user id, and `conversations.open` answers the bot's direct chat with one of them.
`chat.postMessage` to a person's user id posts into that direct chat, `cannot_dm_bot` for a bot and `user_not_found` for
a deleted account, and `GET /_fake/dms?user=U…&app=a|b` lists what the bot sent there, such as an Account link code. In
Socket Mode `apps.connections.open` answers an address `ws://127.0.0.1:18097/link/?ticket=…&app_id=…` with a single-use
ticket; `/link/` accepts one WebSocket for it and sends `hello`, whose `num_connections` counts the app's open sockets
that said `hello` and its `extra_connections`, or `too_many_websockets` when that would exceed ten.
`GET /_fake/socket` shows each app's open and opened sockets, its `hello`s and whether the last planned refresh
overlapped the next socket, and every envelope sent with its confirmation; `POST /_fake/socket` sends the newest socket
of an app a `disconnect` with a reason, arms sockets without `hello` or refused with `too_many_websockets`, ends the
newest socket without `disconnect` (`close`) or sends an envelope of a given type (`send`). `POST /_fake/press`
presses a button or a Snooze option of a message as one of them, as Slack would: to the app's `request_url`, signed
with its Slack signing secret, answering Muster's status; or, when the app has no `request_url` and a socket that said
`hello`, or the press names the `transport` `socket`, as an `interactive` envelope through the newest such socket,
answering whether Muster confirmed it within three seconds and how long that took. A wrong signature, a timestamp
offset or another message's value make the negative cases. Muster's private answers show at `/_fake/ephemeral`
(`chat.postEphemeral`) and `/_fake/responses` (the press's `response_url`, which the fake serves at `/actions/…`, so
that faults reach it). Muster itself joins them with the runtime, which a later story adds: from the runtime on,
`muster dev` also listens on `:8080` (app), `:8081` (ingest) and `:8082` (internal) and connects to the development
database, and `muster dev --replica` runs an additional replica on `:9080`, `:9081` and `:9082`, without fake servers,
against the same database; until then the replica only prints that it started and waits. Every `MUSTER_*` variable
with a development default takes it unless the variable is set, even empty, and `muster dev <command>` runs another
command with the same defaults. The database default also yields to any field of the main connection
(`MUSTER_DATABASE_HOST`, `_PORT`, `_NAME`, `_USER`, `_PASSWORD`, `_PASSWORD_FILE`, `_SSLMODE`), and the master key and
the Admin password to their `_FILE` variables. `docker compose -f deploy/dev/docker-compose.yml down -v` removes the
development database with its data. A development database of an earlier version keeps the demo Connections under
their earlier names ("Dev Mattermost", "Dev Telegram", "Dev Bridge", "Dev Slack") and the OIDC demo as "Dev IdP";
`muster dev` renames them at start.

The screenshots of the documentation, under `docs/assets/screenshots/`, are taken by `make docs-screenshots`: the
Playwright suite `web/e2e/screenshots/` walks the guides on a `muster dev` of its own, inside the Playwright image that
the Makefile pins by digest, so that every run has the same fonts. It runs only on Linux with Docker, such as the VM
muster-lab, and refuses anywhere else; `GUIDES=telegram` runs one spec. A spec that moves the development clock is
named `*.clock.spec.ts`, and one whose images must not show what other specs made, such as the first alert's Alert
Group #1, `*.alone.spec.ts`: each of them runs on a fresh `muster dev` of its own. Under `muster dev` a Telegram
Connection on `https://api.telegram.org`, a Mattermost Connection on `https://chat.example.org` and a Bridge
Connection on `https://bridge.example.org` call the fake servers when their token is one of the published tokens above,
so that the screenshots show no loopback address. Only when every spec passed does the target replace the images of the
pages it took; review them and commit them by hand, as no CI run commits them. The nightly job `docs-screenshots` runs
the suite without committing, so that a broken screenshot spec shows the next night.

In CI, the `ci` workflow runs the jobs `lint`, `lint-arch`, `test`, `build`, `generate` (`make generate-check`),
`licenses`, `vulncheck`, `helm-check` (`make helm-check rules-test`), `compose-check` (`make compose-check`, then the
example's PostgreSQL settings) and `image-scan` (a snapshot release whose images are checked and scanned with Trivy) on
every pull request, with `make test-race` in `test`, and on every push to `master`, with `make test`. When `test`
fails, it keeps the screenshots of the failed component tests, which Vitest saves under `bin/vitest-attachments/`,
as the artifact `vitest-attachments`. A pull request also runs the integration tests in three shards by test name,
the jobs `test-integration (i/3)` (`make test-integration TEST_SHARD=i/3`), which the `test-integration` job requires
to pass, and the end-to-end suites
side by side: the Go suite in two shards, the jobs `e2e-go (i/2)` (`make e2e-go TEST_SHARD=i/2`), and the Playwright
specs in three shards, the jobs `e2e-web (i/3)` (`make e2e-web E2E_WEB_SHARD=i/3`), which the `e2e-web` job requires
to pass; the `e2e` job requires both suites to pass. It also gets the non-blocking `oasdiff` report of breaking
changes to the API spec, and the `codeql` workflow analyses the Go and TypeScript code. The `nightly` workflow runs
`mutation` (`make mutation`: one job per core package, `internal/groups` and `internal/delivery` in two halves with
`MUTATION_SHARD=i/2`, each report kept as an artifact), `vulncheck`, `e2e-two-replicas` (`make e2e-go E2E_REPLICAS=2`),
`e2e-web (i/3)` (`make e2e-web E2E_WEB_SHARD=i/3`) and `load-test`: the load test against `muster dev`, then against
the compose example started with the build under test, with the peak memory of its Muster and PostgreSQL containers in
the job summary.
The weekly `compose-dataset` workflow runs `scripts/ci/compose-dataset.sh`: the compose example on the newest release
whose schema is older than the build's, with 50,000 Alert Groups built by the load test's `dataset` scenario, then 30
minutes of its `light` scenario with an upgrade to the build under test, which migrates; it fails when PostgreSQL loses
a process to the OOM killer, the migrations do not run or a request fails outside the restart, and the job summary
shows the dataset and PostgreSQL's peak memory.
Pushes to other branches run nothing: open a pull request, a draft one if the work is not ready, to get the checks.

## Releases

release-please keeps a release pull request open, with the changelog written from the conventional commits on
`master`. Merging it creates a draft release and the `vX.Y.Z` tag. The tag starts the `release` workflow: goreleaser
builds the binaries, the archives with their SBOMs and the checksums, and the multi-arch image
`ghcr.io/muster-io/muster`, signed keylessly with cosign; the workflow then pushes the chart to
`oci://ghcr.io/muster-io/charts/muster` and publishes the release.

The version follows [Version numbers](docs/install/versions.md#version-numbers): while it is `0.x`, a `feat` or a `fix`
raises the patch, and a breaking change raises the minor, so it waits for the next layer, which starts with a
`release-as` of its `0.N.0`. The release pull request also sets the version in `api/openapi.yaml` (`info.version`), in
the compose example and in the Quick start; the generated code does not carry it.

## Working a story

1. Every story in its `depends_on` is merged.
2. Branch from `master` as `s-NNN-<slug>`, with the slug of the story file name.
3. Read the contract in full, and the capability files and ADRs it cites. An open question is settled by the
   maintainers before the code that depends on it is written.
4. Stay within `files_touched`. If the contract is wrong or incomplete, correct the story file in the same pull request
   and say why.
5. Give evidence for every `acceptance` statement and run `verify` until it passes.

### Live verification

Unit tests alone never prove a story. Check the behaviour on the running binary, as the story's Verification section
says, and put the commands and their output in the pull request. Never wait for real time: tests use a manual clock,
and live checks advance the development clock.

## Commits and pull requests

- Commit messages are [conventional commits](https://www.conventionalcommits.org/) on one line:
  `<type>(<scope>): <description>`, with `feat`, `fix`, `docs`, `build`, `ci`, `test`, `refactor`, `perf` or `chore`.
  Say what changed; leave out story and phase IDs. `build` means a change of a dependency that ships, the type Renovate
  uses for those: like `feat` and `fix` it is user-facing, the changelog lists it under "Dependencies", and on its own it
  opens or updates the release pull request for a patch release; nothing is released until a maintainer merges that
  pull request. Work on the build system or the tooling uses `chore` or `ci`.
- Pull requests are squash-merged, so the title becomes the commit message, and the changelog is written from it.
- The pull request template asks for the issue it closes, the story ID, a table with every acceptance statement and its
  evidence, the output of `verify`, every change to the story file with its reason, and a dependency statement.

## Licence header

Every source file — `*.go`, `*.sql`, `*.ts`, `*.tsx`, `*.js`, `*.mjs`, `*.css`, `*.sh`, `*.py`, `Makefile`,
`Dockerfile`, chart templates, workflow files and any script that starts with a shebang line — starts with these two
lines in its own comment syntax, after the shebang line if it has one:

```go
// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors
```

Markdown, JSON, lock files, generated files (marked `Code generated … DO NOT EDIT.`, or under a generated path that
AGENTS.md lists) and test fixtures under `testdata` are exempt. A file copied from another project under a permissive
licence keeps its own header, and its path is added to the list in [`NOTICE`](NOTICE), which the check reads.
`make lint` names every file that lacks the header.

## Dependencies and third-party code

- Everything Muster ships — the binary, the image, the web UI bundle and the chart — may depend only on code under MIT,
  MIT-0, BSD-2-Clause, BSD-3-Clause, Apache-2.0, ISC, 0BSD, Unlicense, CC0-1.0 or unmodified MPL-2.0. Anything else
  needs an architecture decision first. Build tooling may use any OSI-approved licence
  ([ADR-0001](design/adr/0001-agpl-license-cla-and-dependency-policy.md)).
- A pull request that adds a dependency states its **licence**, its **latest release date** and its **maintenance
  status**.
- Never copy code from copyleft projects, Grafana OnCall included; read them for ideas only. Permissively licensed code
  may be ported with attribution in `NOTICE`.

## Contributor License Agreement

Contributions are accepted under the [Contributor License Agreement](CLA.md). It is a licence grant, modelled on the
Apache Individual Contributor License Agreement; you keep the copyright in your work. You sign it once, through the
cla-assistant check that appears on your first pull request; a pull request without a signature cannot be merged.

The agreement lets the project offer Muster under terms other than the AGPL in the future. The same reason is behind
the rules on copied code and dependencies above.
