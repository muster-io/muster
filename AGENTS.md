# AGENTS.md

The guide for coding agents, and for humans, who implement Muster: a self-hosted alert grouping and on-call service
that sits after Alertmanager, an open alternative to Grafana IRM. Read it before every task. It summarises the rules
and points to the documents that define them; when a detail matters, read the document, not this summary.

## Precedence

- This file and the documents it points to **override** any instructions from directories above this repository or
  from global agent configuration about code style, frameworks or architecture.
- Do **not** use Gin, GORM or layered "clean architecture" templates (domain/application/infrastructure/interface
  directories, use cases, ports and adapters everywhere). The layout is
  [ADR-0016](design/adr/0016-flat-domain-packages-command-layer-and-architecture-lints.md): flat domain packages, flat
  CRUD, and one command layer for Alert Groups.
- Where these documents are silent, ask in the pull request instead of importing conventions from elsewhere.

## Sources of truth

In this order; an earlier source wins over a later one. A contradiction is a defect: fix the later document in the
same pull request, or raise it there when the fix belongs in an ADR or the PRD.

1. [`CONTEXT.md`](CONTEXT.md), the glossary. Its vocabulary is binding in identifiers, API fields, UI texts, log
   events, docs and commit messages; never use the words it lists under _Avoid_.
2. The [ADRs](design/adr/README.md): every technical decision and its reasons.
3. The PRD: [`L1.md`](design/prd/L1.md) (conventions, non-functional requirements, open questions), one capability
   file per `C-NN` in [`design/prd/l1/`](design/prd/l1/) with its `C-NN.FR-n` and `C-NN.AC-n`,
   [`reference.md`](design/prd/l1/reference.md) (shared tables), [`defaults.md`](design/prd/l1/defaults.md) (every
   setting, cited as `area.setting` or `MUSTER_*`) and [`facts.md`](design/facts.md) (verified behaviour of
   Alertmanager, Mattermost and Telegram, `F-NNN`).
4. The story contracts in [`design/stories/`](design/stories/README.md); [`coverage.md`](design/stories/coverage.md)
   maps every FR and AC to its stories.
5. [`api/openapi.yaml`](api/openapi.yaml), **spec-first**: the API changes in the spec, then code is generated from it.
   Conventions and the `public_id` format are in [`api/README.md`](api/README.md).
6. The migrations in [`internal/db/migrations/`](internal/db/migrations/), starting with
   [`0001_init`](internal/db/migrations/0001_init.up.sql), explained in [`schema.md`](design/db/schema.md).

[`architecture.md`](design/architecture.md) draws the system from these documents and adds no decisions; read it for
the flows and state machines.

## Working a story

A story is one pull request that delivers one observable behaviour and proves it on the running binary. Format,
lifecycle and story map: [`design/stories/README.md`](design/stories/README.md).

1. **Pick** a story by its ID or its issue (`S-NNN: <title>`). Every story in `depends_on` must be merged.
2. **Branch** from `master` as `s-NNN-<slug>`, with the slug of the story file name.
3. **Read the contract in full.** Frontmatter: `capability`, `kind` (`be`, `fe`, `infra`, `docs`), `depends_on`,
   `covers`, `files_touched`, `acceptance`, `verify`, `operator_attention`, `issue`. Body: **Scope** (IN, and OUT with
   the stories that own it), **Contracts** (operations, tables, metrics, log events, settings, CLI commands and pages,
   referenced by name and defined in the spec, the schema and the PRD), **Steps**, **Verification**, **Open
   questions**, **Notes**, **Coverage**. Then read the capability file for every ID in `covers` and the ADRs it cites.
4. **Stop on open questions.** An unresolved Open question is settled by the maintainer before the code depending on
   it is written. With `operator_attention: true` the Notes say what the maintainer does (accounts, repository
   settings, product values); do not attempt those steps; list them in the pull request.
5. **Stay within `files_touched`.** It lists every hand-written file, tests included; generated files are never listed.
   If the contract is wrong or incomplete, correct the story file in the same pull request, before the code that
   relies on the correction, and say why. Past about 30–40 files, propose a split instead.
6. **Work the Steps in order**; each ends with a check, so run it.
7. **Give evidence for every `acceptance` statement**: a named test, or a live check with its output.
8. **Verify live** against the running binary as the Verification section says: `curl`, `psql` and the CLI for the
   backend; Playwright with the expected visible text for the frontend, at 360 px wide where the story asks. Unit tests
   alone never count. Trigger the path that creates the data (a webhook, a command, a scan) and advance the development
   clock for anything time-based; never wait for a timer. S-009, S-034 and S-035 (and parts of S-036), which have no API
   or messenger of their own, use `go test -tags integration` against the development database as their live check.
9. **Run `verify`** (it always starts with `make`) until it passes.
10. **Open the pull request** as described under [Commits and pull requests](#commits-and-pull-requests).

In the same pull request as the code: register the story's log events, metrics and Internal alerts and regenerate
their reference pages; extend the fake server of every external system the story talks to; a changed setting or a
confirmed provisional value updates `defaults.md` and its `P-NN` in [L1 §5.3](design/prd/L1.md#53-provisional-values-and-behaviours);
a schema change is a new expand/contract migration plus an update of `schema.md`; a wrong API contract is fixed in
`api/openapi.yaml`.

A story whose frontmatter names a `repository` — the bridge libraries `muster-io/muster-bridge-go` and
`muster-io/muster-bridge-python`, and the Terraform provider `muster-io/terraform-provider-muster` — is worked in that
repository: its branch, `files_touched`, `verify` and pull request are there, that repository's own AGENTS.md and
licence (MIT, no CLA) apply, and the pull request says `Part of muster-io/muster#<issue>`: a pull request in another
repository does not close an issue here, so the issue is closed by hand once that pull request merges. Its contract and
its issue stay here.

Issues are generated from the story files by `scripts/stories-sync`. Edit the files, never the issues, and never edit
the `issue:` field by hand.

## Stack

- **Go 1.27**, module `github.com/muster-io/muster`, one binary `muster`: the server and its CLI subcommands.
- **HTTP**: the standard library `net/http` `ServeMux` with the oapi-codegen v2.8 `std-http-server` + `strict-server`
  (ADR-0008); request validation by `oapi-codegen/nethttp-middleware`; middleware are plain
  `func(http.Handler) http.Handler`. No router or web framework.
- **Data**: PostgreSQL 14 or newer, nothing else stateful (ADR-0006). `pgx` + `sqlc`, with hand-written SQL in
  `internal/<domain>/query.sql`; golang-migrate migrations embedded in the binary. No ORM, no Redis, no queue library:
  ingestion, delivery and timers are rows claimed with `FOR UPDATE SKIP LOCKED` and a lease, woken by `LISTEN/NOTIFY`.
- **Logs** through the domain logger over `log/slog`; **metrics** with VictoriaMetrics/metrics (ADR-0014).
- **Bootstrap settings** with `caarlos0/env` + `go-playground/validator`, for `MUSTER_*` variables only (ADR-0010).
- **Templates**: Go templates in the sprout sandbox with explicitly registered functions only (ADR-0012).
- **SPA** in `web/` (ADR-0009): TypeScript 7, Vite 8, pnpm, React 19, TanStack Router (file-based routes), TanStack
  Query 5, TanStack Table 9, shadcn/ui on Base UI, Tailwind CSS 4, the orval client (fetch, Query hooks, Zod schemas,
  MSW mocks), React Hook Form 7 with Zod 4, i18next, date-fns 4, oxlint and oxfmt, Vitest browser mode and Playwright.
  `make build` builds it and embeds it in the binary with `go:embed`.

## Layout

| Path | Content |
|---|---|
| `cmd/muster/` | the binary; `main.go` only calls `internal/cli` |
| `cmd/muster-archlint/`, `internal/archlint/` | the architecture lints and their fixtures (build tag `lint`) |
| `internal/<domain>/` | one flat package per domain (`groups`, `routing`, `ingest`, `delivery`, `destinations`, …) with its `query.sql` |
| `internal/api/` | hand-written API handlers, one file per OpenAPI tag, and the middleware |
| `internal/{logging,metrics,outbound,keyring,db,clock,runtime,cli,devmode,…}/` | shared infrastructure |
| `internal/db/migrations/` | the migrations, also the schema `sqlc` reads |
| `internal/fakes/<name>/` | fake Alertmanager, Mattermost, Telegram, bridge, OIDC and proxy servers |
| `api/`, `web/`, `deploy/`, `docs/`, `test/` | the spec; the SPA; chart, compose and dev database; the docs site; e2e, load and docs checks |

The full table, with every domain package and the list of generated paths, is
[§2 of the stories README](design/stories/README.md#2-repository-layout). The bridge libraries for Go and Python and
the example bridge are not in this repository: they live in `muster-io/muster-bridge-go` and
`muster-io/muster-bridge-python` under MIT (ADR-0017); nor is the Terraform provider, which lives in
`muster-io/terraform-provider-muster` under MIT (ADR-0001).

## Architecture rules

- **Flat CRUD.** A handler in `internal/api` calls its domain package, which validates, writes through its generated
  queries and records the Audit log with a before/after diff; nothing sits in between. An interface is declared by its
  consumer, and only where a second implementation exists or is planned.
- **Alert Groups change only through the dispatcher in `internal/groups`**: permission → precondition → transition →
  Audit log → Timeline → re-render. Transports (UI, API, Mattermost, Telegram) are thin adapters that build a Command;
  system transitions use the same dispatcher with Muster as the actor and the Transport `system`.
- **Messenger messages change only through delivery** (ADR-0005): the delivery worker reconciles Root messages to the
  Desired state and sends Pages by direct message and edits each once. The interactive path answers people. Nothing else sends or edits,
  with one exception: the CLI
  command `muster bridge check` runs the Bridge protocol against a bridge that a person names, outside any installation
  and without a database, calling the protocol client directly (ADR-0017); lint 3 checks the adapters' calls, not the
  clients beneath them, so it needs no entry for it.
- **Configuration lives in the database and changes only through the API** (ADR-0010). Never add an environment
  variable for a product setting; `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` are never read. Data needed at first start
  (the Organization and its built-ins, the Keyring state, the bootstrap Admin) comes from idempotent start-up steps,
  never from a migration.
- **`org_id` in every query** on a table that has it, worker claims, Leader scans and retention included. The only
  exemption is an `-- archlint:org-exempt <reason>` comment on the lookups by hash or by Connection that `schema.md`
  names.
- **Two clocks** in `internal/clock`, always injected: never `time.Now()` in domain code, never SQL `now()`. The
  **business clock** is domain time (timestamps, timers, windows, retention, sessions) and follows the development
  clock; the **real clock** is for what must agree with the outside world (TOTP, ID-token times, webhook signatures,
  row and Leader leases, clock skew, replica records). Which consumer takes which clock is the table in S-020.
- **Outbound HTTP only through `internal/outbound`** (ADR-0015): clients per client class, the outbound address policy
  checked after name resolution, no redirects, per-client proxies, secrets redacted from logs and errors.
- **Secrets only through `internal/keyring`** (ADR-0011): AES-256-GCM with a key id, write-only in the API. Tokens
  Muster issues are hashed, not encrypted. A secret in a log line is a `logging.Secret`, written as `[redacted]`; new
  code paths that carry secrets get probes in the lint-5 harness.
- **Log events, metrics and Internal alerts come only from their closed registries**: `internal/logging/events.go`,
  `internal/metrics/catalogue.go`, `internal/internalalerts`. Metric labels name entities by `public_id`, never by
  alert labels, users, Alert Group numbers or the Organization.
- **Leader work** is a closed list, and every Leader task is safe to run twice (ADR-0007).
- **API conventions**: `public_id` in URLs, RFC 9457 problems with catalogued codes, cursor pagination with no `OFFSET`,
  ETag with `If-Match` on configuration, durations in `*_seconds`, snake_case enums; details in
  [`api/README.md`](api/README.md). An operation that no story has implemented answers `501`.

### Architecture lints (`make lint-arch`)

| # | Fails when |
|---|---|
| 1 | a query on a table with `org_id` does not filter by it, at every query level, with a value from a parameter or an outer query |
| 2 | `alert_groups`, `alert_group_alerts`, `alert_group_teams`, `alert_group_assignees`, `timeline_entries`, `notes` or `alert_group_counters` is written outside `internal/groups`, or `internal/groups/dbgen` is imported outside it |
| 3 | a messenger send or edit through `delivery.Adapter` (`Publish`, `Update`, `Reply`) is called outside the delivery worker and the interactive path, or a notification through `delivery.Gateway.Notify` outside the interactive path and the gateway sender, or a direct message through `delivery.DirectMessenger.SendDirect` or `EditDirect` outside `internal/delivery/directmessages.go`; the messenger clients beneath the adapters, which `muster bridge check` calls directly, are not checked |
| 4 | an `http.Client` or `http.Transport`, `http.DefaultClient` or `http.Get`/`Post`/`Head`/`PostForm` is used, or a WebSocket is dialled with `websocket.Dial` of `github.com/coder/websocket`, outside `internal/outbound` (fakes, dev mode, the load test, the generated client and tests excepted) |
| 5 | a known secret value reaches a log line or a returned error |
| 6 | `context.Background()` or `context.TODO()` is used outside `cmd/`, `internal/runtime`, `internal/cli`, `test/load/main.go` and tests |
| 7 | `log` and its subpackages, a third-party logger, `fmt.Print*`, `print`, `println` or direct writes to stdout and stderr appear outside `internal/logging` (`internal/cli`, `internal/devmode`, `test/load` and the build tooling `cmd/muster-archlint` and `internal/tools` may print) |
| 8 | a VictoriaMetrics `vmrange` histogram is constructed; only Prometheus `le` histograms are allowed |

A false positive is fixed in the lint, never worked around in the code.

## Make targets

The Makefile is the only entry point. Targets appear as the stories that define them land; the Makefile is
authoritative, and `make help`, its default goal, lists them. Pinned tools — golangci-lint, go-test-coverage, go-licenses,
govulncheck, gremlins, helm, kubeconform, oras, promtool and sqlc — are built with the project's Go toolchain into
`bin/tools/` on first use.
Go version (go.mod), Node version (`.node-version`) and pnpm version (`packageManager` in `web/package.json`) are pinned.

| Target | Does | From |
|---|---|---|
| `make help` | list the targets | S-001 |
| `make fmt` | gofmt and goimports through `golangci-lint fmt` and oxfmt on the SPA | S-001, S-002 |
| `make lint` | the licence headers (`internal/tools/licensecheck`, skipping the paths listed in `NOTICE`), the Go module lists in `.github/renovate.json5` against `go.mod` and the binary (`internal/tools/renovatecheck`), golangci-lint, Redocly on the spec, the TypeScript type check, oxlint and the oxfmt check, and the translations (i18next-cli) | S-001, S-002, S-014 |
| `make lint-arch` | the architecture lints | S-001 |
| `make test`, `make test-race` | unit tests with the coverage gate of `.testcoverage.yml`, and `make test-web`; the same with the race detector | S-001, S-014 |
| `make test-web` | the SPA's component tests, Vitest in browser mode on Chromium | S-014 |
| `make generate`, `make generate-check` | run the code generators (the sqlc queries, the OpenAPI server and clients, the Bridge protocol models in `internal/bridge/gen/`, the route tree); fail on stale generated files, naming them | S-001, S-002, S-007, S-073 |
| `make build` | the SPA, then `bin/muster` with version and commit | S-001, S-002 |
| `make ci` | the pull-request tier, locally: `lint`, `lint-arch`, `generate-check`, `licenses`, `test-race`, `build`, and what later stories add | S-001, S-002 |
| `make clean` | remove `bin/`: the binary, the coverage profile and the installed tools | S-001 |
| `make licenses` | check dependency licences for shipped artifacts (binary, SPA bundle) and report tooling licences | S-002 |
| `make vulncheck` | find vulnerable Go code that is called (govulncheck) and high and critical advisories in the SPA's production dependencies (pnpm audit) | S-002 |
| `make mutation` | run mutation testing over the core packages; the nightly workflow runs it per package, `internal/groups` and `internal/delivery` in two halves (`MUTATION_SHARD=i/n`), and uploads each report as an artifact | S-002 |
| `make helm-check`, `make compose-check` | render and validate the chart and check its rules and dashboard against reference.md and the metric catalogue (`chartcheck`); check the compose example | S-003, S-059 |
| `make rules-test` | render the chart's alert rules and run their unit tests (`deploy/helm/muster/tests/rules/`) with promtool | S-059 |
| `make dev-db`, `make dev` | the development PostgreSQL; PostgreSQL, build and `muster dev` | S-004 |
| `make e2e` | the end-to-end suites, Go and then Playwright (`web/e2e`); `E2E_REPLICAS=2` runs the Go suite with two replicas | S-004, S-014 |
| `make e2e-go`, `make e2e-web` | one of the two suites, as the CI jobs `e2e-go (i/2)` and `e2e-web (i/3)` run them side by side; `TEST_SHARD=i/n` runs shard i of n of the Go suite and `E2E_WEB_SHARD=i/n` shard i of n of the Playwright specs, as CI does | S-004, S-014 |
| `make quickstart-check` | run the commands of Quick start in an empty directory with Docker, wait for `/health/ready` and sign in as the bootstrap Admin; `MUSTER_IMAGE` and `QUICKSTART_REF` replace the image and the Git ref of the download | S-060 |
| `make load-test` | the load test against `muster dev` | S-004 |
| `make demo` | record the README demo (`web/e2e/demo.spec.ts`) on `muster dev` and convert it with ffmpeg into `docs/assets/demo.gif`; run by hand, never in CI | S-058 |
| `make docs-screenshots` | take the documentation screenshots: the Playwright suite `web/e2e/screenshots/` on `muster dev`, only on Linux with Docker, in the Playwright image pinned by digest; only when every spec passed, the images replace those of their pages under `docs/assets/screenshots/` (`GUIDES=telegram` runs one spec); run by hand and committed by hand, never in the CI of pull requests; the nightly job runs it without committing | S-106 |
| `make test-integration` | integration tests on PostgreSQL 14 and 17; `TEST_SHARD=i/n` runs shard i of n, as CI does | S-006 |
| `make docs`, `make docs-serve` | generate, render the API reference and build the documentation site strictly into `site/` with the pinned toolchain in `bin/docs-venv/`, then write `llms.txt`, the full text (the guide `llms-full-guide.txt`, one `llms-full-<section>.txt` per top-level section of the navigation and `llms-full-home.txt` for the pages outside any, each under 1 MiB, and `llms-full.txt`, which lists them) and the Markdown version of every page for AI agents into `site/`, with links into `DOCS_VERSION` (`latest` by default); the same pages, served on `localhost:8000`, without those outputs, which only `make docs` writes | S-057, S-091 |
| `make docs-check` | `generate-check`, then `tablecheck` and `imagecheck`, then `docs`: fail on a stale generated page, on a table under `docs/` with inline code longer than 24 characters in a cell (lay it out as a definition list, or put `<!-- tablecheck: allow <reason> -->` before a table that must stay one), on an image that does not exist, has no alternative text or comes from another site, on a screenshot under `docs/assets/screenshots/` that no page references, on runbook pages that do not match the Internal alerts, the chart rules and the rendered chart rules, on a broken link or anchor, on a page or an anchor of the web UI's documentation links (`web/src/lib/docs-links.json`, checked by `docslinkcheck` against the built site) that the site lacks, naming the entry, when `docs/llms.txt.tmpl` names a value, a page or an anchor that its source no longer has, and when a file of the full text reaches 1 MiB, naming the section to split | S-057, S-058, S-059, S-091, S-106, S-108 |

### Development mode

- `make dev` starts PostgreSQL on `127.0.0.1:55432` with Docker Compose, builds the binary and runs `muster dev`: app
  on `:8080`, ingest on `:8081`, internal on `:8082` (health, `/metrics`, `/_dev/`) from S-006, which adds the runtime.
  The fake Alertmanager, Mattermost, Telegram and Slack servers and the fake bridge listen on `127.0.0.1:19093`,
  `:18065`, `:18081`, `:18097` and `:18094`, and a second fake Mattermost server on `:18066`; each records requests at
  `/_fake/requests` and takes scripted faults at `/_fake/faults`. The fake OIDC server, on `127.0.0.1:18090`, is the
  identity provider of the demo OIDC configuration; `/_fake/next-user` scripts the person it approves next. Its flavor
  `keycloak`, the default, puts the claims in the ID token and userinfo; `/_fake/config` `{"flavor":"gitlab"}` makes it
  behave as GitLab: `groups_direct` in the ID token, and `groups` and GitLab's role claims
  `https://gitlab.org/claims/groups/owner`, `…/maintainer` and `…/developer` in userinfo only, the role claims of a
  scripted person from its `role_claims`, the direct groups of each role they hold. The fake Mattermost server has,
  beside `ch-alerts` and `ch-alerts-prod`, the channels `ch-infra-critical`, `ch-infra-notice`, `ch-payments-critical`,
  `ch-payments-notice` and `ch-search-notice` for routing to Teams by Severity, with the bot a member of each. Both
  Mattermost servers serve the custom groups `payments_team` (alice) and `devops_team` (bob) at `GET /api/v4/groups`,
  with `member_count` only when asked for, and `/_fake/config` `{"groups_forbidden":true}` makes them refuse that read
  with `403`. Both Mattermost servers and the Telegram server also serve a second bot, with the published tokens
  `muster-dev-mattermost-token-b` and `234567:dev-telegram-token-b`, for which `muster dev` creates no Connection. In a
  supergroup, such as the discussion group, the fake Telegram server's `getChatMember` answers a person who is not one
  of its bots and has no membership there with `400` `Bad Request: PARTICIPANT_ID_INVALID`, as Telegram answers a
  subscriber of the channel never in the group (F-128); a channel answers such a person `left`, and its bots keep the
  answers of F-003. `PUT /_fake/chats/{chat}/members/{user}` sets a membership, which `getChatMember` answers at once:
  a `status` (`creator`, `administrator`, `member`, `restricted` with `is_member`, `left` or `kicked`, an admin with
  `is_anonymous`), or an `error_code` and a `description` to answer instead, which `/_fake/faults` cannot aim at one
  person.
  The fake Mattermost server takes `PUT /_fake/config` with `{"delete_at":{"u-alice":123}}` to mark Alice
  deactivated for `GET /api/v4/users/u-alice` (an empty map clears all). `GET /_fake/dms` shows direct posts
  with their actions and edits. On the fake Slack server use `GET /_fake/dms?user=U0FAKEALICE&app=a`.
  Both take `POST /_fake/press` on these messages just as on channel messages.
  For a private Telegram chat, `PUT /_fake/people/{user}` with `{"started":false}` or `{"blocked":true}`
  makes the bot answer that the person never started it or has blocked it. Use `{"started":true}` to undo
  either. An optional `bot` selects the bot by id. To press a direct message's button, send
  `POST /_fake/press` with `chat`, `message_id`, `button` and `from` (a Sender). `GET /_fake/answers` lists the
  private answers and `GET /_fake/messages` lists the edits. On every fake, a fault with `body_contains` matches
  only requests whose body contains that text as well as matching the path. For Telegram, a `429` with
  `retry_after_seconds` sets the Bot API answer's `parameters.retry_after`.
  The fake bridge serves three bots: `muster-dev-bridge-token`, which the demo Connection "Example Bridge" uses in poll
  mode, `muster-dev-bridge-token-b`, for which `muster dev` creates no Connection, and the Notification gateway
  `muster-dev-gateway-token`, whose `info` declares only the role `gateway`, which the demo Connection "Example Gateway"
  uses in poll mode under the path prefix `/gateway`, checked at start; `/_fake/config` changes what its `info` says,
  the roles of each bot included, and its `capabilities` `group_mentions` and `everyone_mentions`, which it declares
  neither of by default, `/_fake/messages` lists every message and edit with the `layout` Muster sent, from
  which the fake renders nothing, and the `kind` of each Mention, none for a person. With
  `capabilities.direct_messages.pages` (off by default), `/_fake/direct-messages` lists a Page's `id`, `key`,
  `chat_id`, `layout`, buttons and edits. Use its `id` as the `message_id` at `POST /_fake/press`. Script a 403
  `application/problem+json` with class `forbidden` and reason `bot_blocked` or `account_unavailable` at
  `/_fake/faults`. `/_fake/notifications` lists the
  notifications the bots sent, and `POST /_fake/acknowledge` acknowledges one. The fake Slack server serves two Slack
  apps, each a workspace with a bot: the bot token `xoxb-muster-dev-slack-token` with the app-level token
  `xapp-muster-dev-slack-token`, which the demo Connection "Example Slack" uses in `socket` mode, and
  `xoxb-muster-dev-slack-token-b` with `xapp-muster-dev-slack-token-b`, for which `muster dev` creates no Connection;
  their Slack signing secrets are `muster-dev-slack-signing-secret` and `muster-dev-slack-signing-secret-b`. Under
  `muster dev` a Slack Connection whose bot token is one of these calls the fake server instead of `slack.com`;
  `/_fake/config` sets the scopes of each app, the revoked tokens, the tokens answered as a person's, the app of each
  token, the channels and the user groups of each app, each merged by id, a page size for `conversations.list` and the
  `request_url` of each app; both apps have the user group `S0FAKEPAYTEAM` "payments-team" with `U0FAKEALICE`, which
  `usergroups.list` answers to a bot token whose scopes include `usergroups:read`, which the default scopes lack; both
  apps have the channel `C0FAKEALERTS` "alerts", with the bot, and `C0FAKEOTHER` "other", without it, and the people
  `U0FAKEALICE`, `U0FAKEBOB`, `U0FAKECAROL` and `U0FAKEDORA` are in every channel with the bot.
  `POST /_fake/press` presses a button of a message as one of them and sends the app's `request_url` the press signed
  with its Slack signing secret; `/_fake/ephemeral` and `/_fake/responses` list what Muster answered.
- Development defaults: the bootstrap Admin `admin@example.org` with the password `muster-dev-password`, and a fixed,
  published master key that the server refuses outside development mode. A `MUSTER_*` variable that is set, even
  empty, replaces its default; the database default also yields to any field of the main connection, and the key and
  the Admin password to their `_FILE` variables.
- `muster dev <subcommand>` runs any CLI subcommand with the same defaults, for example `./bin/muster dev doctor`. A
  bare `muster <subcommand>` has no development defaults. `muster dev --replica` adds a replica on `:9080`, `:9081` and
  `:9082` without fakes.
- The development clock (from S-020): `curl -s -X POST localhost:8082/_dev/clock -d '{"advance_seconds": 600}'`, and
  `GET` to read it. It moves the business clock of every replica of the database, never the real clock. An advance
  past `auth.session_idle_timeout` ends sessions, so create a Personal access token before it.
- The hook of calls through Notification gateways (from S-148): `curl -s -X POST localhost:8082/_dev/gateway-calls -d
  '{"user_id": "SR…", "connection_id": "CN…", "alert_group_ids": ["AG…"]}'` queues a Page of each Alert Group to the
  User through the gateway by hand, as a Notification rule's call would, with the stop check of the Alert Group no
  longer firing; Escalation chains and Notification rules make their calls themselves (S-157); like the clock it is
  served only under `muster dev`. The fake bridge lists the calls at `/_fake/notifications`.

## Quality bar

- `make fmt` and `golangci-lint` are clean; every `//nolint` states its reason.
- Coverage of at least 95 % in `internal/groups`, `routing`, `delivery` and `timers`, and 80 % elsewhere; pull requests
  run the race detector.
- Generated code (`internal/*/dbgen/`, `internal/api/gen/`, `internal/bridge/gen/`, `pkg/apiclient/`,
  `web/src/api/gen/`, `web/src/routeTree.gen.ts`, `docs/reference/`, lock files) is checked in and current: change the
  input, run `make generate`, commit the output. So are the documentation screenshots, `docs/assets/screenshots/`, the
  output of `make docs-screenshots`.
- Shipped artifacts (binary, image, SPA bundle, chart) depend only on MIT, MIT-0, BSD-2-Clause, BSD-3-Clause,
  Apache-2.0, ISC, 0BSD, Unlicense, CC0-1.0 or unmodified MPL-2.0 code; anything else needs an ADR first. Build tooling
  may use any OSI-approved licence. A pull request that adds a dependency states its licence, latest release date and
  maintenance status (ADR-0001).
- Never copy code from copyleft projects, Grafana OnCall included; read them for ideas only. Permissively licensed
  code may be ported with attribution in `NOTICE`.
- Every source file starts with the licence header in its own comment syntax, after a shebang line if it has one:

  ```go
  // SPDX-License-Identifier: AGPL-3.0-only
  // Copyright The Muster Authors
  ```

  Markdown, JSON, lock files, generated files and fixtures are exempt; copied third-party files keep their own header
  and are listed in `NOTICE`.
- Every user-facing text goes through i18n, in English and Russian (`web/src/locales/`), Russian plurals included; a
  missing key fails CI. Built-in message texts exist in both languages.
- The Alert Group list and page work 360 px wide without horizontal scrolling (NFR-15).
- GitHub Actions are pinned by commit SHA.

## Commits and pull requests

- Conventional commits on one line, `<type>(<scope>): <description>`, with `feat`, `fix`, `docs`, `build`, `ci`,
  `test`, `refactor`, `perf` or `chore`. Say what changed; no story or phase IDs. The story's Notes suggest a message.
  `build` is only for a dependency that ships, listed under "Dependencies" in the changelog; build-system and tooling
  work is `chore` or `ci`.
- No AI attribution: no `Co-Authored-By` trailers for tools, no "Generated with" lines, in commits or pull requests.
- Pull requests are squash-merged, so the title is the commit message, and release-please writes the changelog from it.
  Only the maintainer merges a release pull request: an agent never merges one. Each commit on `master` is published
  as the development image `ghcr.io/muster-io/muster:sha-<7 hex digits>` (and `edge` for the newest). The bridge
  libraries' repositories release their own `0.x` versions, as their stories say (ADR-0017).
- The pull request body has `Closes #<issue>`, `Story: S-NNN`, a table with every `acceptance` statement and its
  evidence (test name, command with output, Playwright trace or screenshot), the output of `verify`, and every change
  to the story file with its reason.
- Contributions are accepted under the CLA in `CLA.md`, signed once through the cla-assistant check on the pull
  request; a pull request without a signature cannot be merged.

## Don't

- Edit generated files by hand.
- Widen the scope beyond the story: no drive-by refactors or extra features. Propose a new story instead.
- Change an ADR, the PRD, the spec or the schema silently. The spec and the schema change in the story's pull request
  when the contract is wrong (the schema through a new migration, never by editing an applied one); a change to an ADR
  or to the PRD is proposed in the pull request for the maintainer to decide.
- Add telemetry, analytics or email: Muster sends none except the opt-in telemetry of ADR-0019, and never email (NFR-7).
- Add a dependency without the licence statement above, or any web framework, router, ORM, cache or message queue.
- Log, return or print a secret, a token or a URL that carries one.
- Wait for real time in tests or checks: use a manual clock in tests and the development clock live.
- Call a story done on unit tests alone, or report a check that was not run.
- Edit the `issue:` field of a story file, or edit the generated issues on GitHub.
