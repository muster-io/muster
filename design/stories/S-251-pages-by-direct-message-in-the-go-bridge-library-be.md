---
id: S-251
title: Pages by direct message in the Go bridge library (BE)
capability: C-43
kind: be
layer: L2
repository: muster-io/muster-bridge-go
depends_on: [S-250, S-146, S-213]
covers: [C-43.FR-13, C-43.AC-10]
files_touched:
  - api/bridge.yaml
  - Makefile
  - examples/minimal/main.go
  - bridge.go
  - bridge_test.go
  - server.go
  - server_test.go
  - events.go
  - events_test.go
  - problem.go
  - problem_test.go
  - spec_test.go
  - example_test.go
  - doc.go
  - README.md
acceptance:
  - "[C-43.FR-13] `api/bridge.yaml` is Muster's copy from `master` byte for byte, `make spec-check` passes, and `make generate-check` finds `models.gen.go` current with `pages`, the `layout`, `buttons` and `chat_id` of a direct message, `editDirectMessage`, the problem's new reasons and `direct_chat_id` of a press."
  - "[C-43.FR-13, C-43.AC-10] `Capabilities.DirectMessages` takes `Pages`; the edit is a separate optional interface, `DirectMessageEditor` with `EditDirectMessage`, which the library detects as it detects `Deleter`, so `DirectMessenger` is unchanged and a bridge that sends only the codes of Account links builds and starts as before; `bridge.New` refuses `Pages` without a Messenger that implements both, naming the reason, and `info` declares `pages` only when it is set; `SendDirectMessage` receives the `layout` and the buttons Muster sent, each with its action data, which the bridge reports back as `Press.Data` when a person presses, as for a Root message's buttons; `editDirectMessage` reaches `EditDirectMessage`, whose `GoneError` answers `gone` (`bridge_test.go`, `server_test.go`, `spec_test.go`)."
  - "[C-43.FR-13] `Bridge.Press` of a button of a direct message queues a `press` with `direct_chat_id` and the message id, delivered by polling and by push like the other events; `ForbiddenError` takes an optional reason as `GoneError` does, and `ForbiddenError(detail, ReasonBotBlocked)` or `ReasonAccountUnavailable` returned by `SendDirectMessage` becomes `forbidden` with the `reason` `bot_blocked` or `account_unavailable`, any other refusal `forbidden` without a reason (`events_test.go`, `problem_test.go`)."
  - "[C-43.FR-13, C-43.AC-10] `Example_directMessagePage` renders a direct message from its `layout` with its buttons and edits it, its output checked; README.md and `doc.go` say what `pages` promises, that an edit should not notify where the messenger allows it, and how a press in a direct message is reported; `make ci conformance` passes, the conformance check from `ghcr.io/muster-io/muster:edge` with `--handle` included, and the exact PASS and SKIP sets include `direct_message_page` (the maintainer handles release)."
verify: "make ci conformance"
operator_attention: true
issue: 936
---

# S-251. Pages by direct message in the Go bridge library (BE)

## Scope

**IN**

- The library's copy of `api/bridge.yaml` with S-250's parts, the regenerated types, the configuration of `pages`,
  the edit, the problem's reasons, presses in a direct message, an example and their documentation ("the bridge
  libraries support the Page in releases of their own", C-43 What changes elsewhere).

**OUT**

- Muster's side: S-250. The Python library: S-252. The guide on Muster's documentation site: S-256.

## Contracts

- **Repository** `muster-io/muster-bridge-go` (MIT, no CLA, ADR-0017), its AGENTS.md and Makefile; the pull request says
  `Part of muster-io/muster#<issue>` and `Story: S-251`, and the issue here is closed by hand once it merges.
- **Specification copy** (`api/bridge.yaml`): replaced by Muster's from `master`; `models.gen.go` regenerated (never
  listed).
- **Package** (`bridge.go`, `server.go`, `events.go`, `problem.go`, `doc.go`): `Capabilities.DirectMessages.Pages`;
  a new optional interface `DirectMessageEditor` with `EditDirectMessage(ctx context.Context, bot, messageID string, in EditDirectMessageInput) error`,
  required with `Pages` and detected by a type assertion — adding the method to `DirectMessenger` would stop every
  bridge that declares `direct_messages` today from starting, since `bridge.New` refuses it without a full
  `DirectMessenger`; `DirectMessageInput` carries `Layout` and `Buttons`; the route of `editDirectMessage`; the press of a button of a
  direct message reported with `DirectChatId`; `ForbiddenError` with the reasons `ReasonBotBlocked` and
  `ReasonAccountUnavailable`, mapped to the problem's reasons.
- **Tests**: `spec_test.go` validates the requests and answers against the copy; `server_test.go` and `bridge_test.go`
  the calls of the messenger; `events_test.go` the press; `problem_test.go` the reasons; `example_test.go` the example.

- **Compatibility and checks**: accept a code response without `chat_id`. Require a non-empty chat id for a
  Page. Use `DirectMessageProblem` only for the 403 of a direct message. Send the new reasons only for Pages.
  Validate both response forms and return the first chat and message ids on replay. Test two identical edit bodies with different URL ids,
  a missing chat, a legacy code-only messenger and a direct press in both modes. A press on a direct message
  always gets a private answer when answered. If an ephemeral answer or pop-up is unavailable, use the
  direct chat with the person who pressed and report `shown_as: direct`. Keep the Thread fallback for other messages. Extend `examples/minimal/main.go`
  to send and edit Pages. In the Makefile add `direct_message_page` to `STEPS` and `RUN2_SKIP`. The full
  minimal example passes this step unattended and interactively. Gateway and thread-only checks skip it.
  The chat example remains code-only. Give its full runs separate expected sets skipping this step.

## Steps

1. Take the copy and regenerate. Check: `make spec-check generate-check`.
2. Write `Pages`, the edit, the reasons and the press with their tests. Check: `make ci`.
3. Update the example and the exact conformance sets. Write the example, README.md and `doc.go`, and run the conformance check. Check: `make conformance`.

## Verification

Before integration, compare the candidate spec via `MUSTER_SPEC_URL` and run conformance with the candidate
binary or a pullable image. Repeat with published master and edge after S-250 merges, recording both results.

In the repository: `make ci conformance` passes; `go doc github.com/muster-io/muster-bridge-go DirectMessageEditor`
shows `EditDirectMessage`, and a bridge with a `DirectMessenger` alone still starts; `go test -run Example_directMessagePage -v` prints the example. Against Muster: with `make dev`
running from Muster's `master`, a bridge built on this branch with `examples/minimal` and `Pages` set receives a Page of
a person whose rule is "Direct message" through its link, with its `layout` and buttons, and its edit after an
Acknowledge.

## Open questions

None.

## Notes

- Suggested commit: `feat: support pages by direct message`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases.
- **Maintainer** (operator attention): merges the release pull request that release-please opens, which releases a new
  `0.x` minor version with the feature (ADR-0017); an agent never merges a release pull request.
- The copy check fails on the library's `master` from S-250's merge until this story merges; that failure is expected.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-13 | partial | the Go library; Muster's side S-250, Python S-252 |
| C-43.AC-10 | partial | a bridge built on the library declares and serves the Page support |
