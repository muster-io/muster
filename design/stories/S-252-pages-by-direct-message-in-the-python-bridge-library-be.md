---
id: S-252
title: Pages by direct message in the Python bridge library (BE)
capability: C-43
kind: be
layer: L2
repository: muster-io/muster-bridge-python
depends_on: [S-250, S-147, S-214]
covers: [C-43.FR-13, C-43.AC-10]
files_touched:
  - api/bridge.yaml
  - Makefile
  - examples/memory_bridge.py
  - src/muster_bridge/__init__.py
  - src/muster_bridge/config.py
  - src/muster_bridge/messenger.py
  - src/muster_bridge/app.py
  - src/muster_bridge/events.py
  - src/muster_bridge/problems.py
  - README.md
  - tests/test_spec.py
  - tests/test_config.py
  - tests/test_app.py
  - tests/test_events.py
  - tests/test_problems.py
acceptance:
  - "[C-43.FR-13] `api/bridge.yaml` is Muster's copy from `master` byte for byte, the copy check passes, and the generated models are current with `pages`, the `layout`, `buttons` and `chat_id` of a direct message, `editDirectMessage`, the problem's new reasons and `direct_chat_id` of a press."
  - "[C-43.FR-13, C-43.AC-10] The edit is a separate runtime-checkable protocol, `DirectMessageEditor` with `edit_direct_message`, so `DirectMessenger` and the type-checker contract of every bridge that sends only the codes of Account links stay as they are; the configuration takes `pages` under `direct_messages` and refuses it unless the messenger implements both, naming the reason; `info` declares `pages` only when set; `send_direct_message` receives the `layout` and the buttons Muster sent, each with its action data, which the bridge reports back in `press()` when a person presses; `editDirectMessage` reaches `edit_direct_message`, whose `Gone` answers `gone` (`tests/test_config.py`, `tests/test_app.py`, `tests/test_spec.py`)."
  - "[C-43.FR-13] `press()` on a button of a direct message queues a `press` with `direct_chat_id` and the message id, delivered by polling and by push; `Forbidden` takes an optional `reason`, and `Forbidden(..., reason=\"bot_blocked\")` or `reason=\"account_unavailable\"` raised by `send_direct_message` becomes `forbidden` with that `reason`, any other refusal `forbidden` without a reason (`tests/test_events.py`, `tests/test_problems.py`)."
  - "[C-43.FR-13, C-43.AC-10] README.md says what `pages` promises, that an edit should not notify where the messenger allows it, and how a press in a direct message is reported; the library's CI, the conformance check from `ghcr.io/muster-io/muster:edge` with `--handle` included, passes, and the exact PASS and SKIP sets include `direct_message_page` (the maintainer handles release)."
verify: "make ci conformance"
operator_attention: true
issue: 937
---

# S-252. Pages by direct message in the Python bridge library (BE)

## Scope

**IN**

- The library's copy of `api/bridge.yaml` with S-250's parts, the regenerated models, `pages`, the edit, the
  problem's reasons, presses in a direct message and their documentation, as S-251 does for Go.

**OUT**

- Muster's side: S-250. The Go library: S-251. The guide on Muster's documentation site: S-256.

## Contracts

- **Repository** `muster-io/muster-bridge-python` (MIT, no CLA, ADR-0017), its AGENTS.md and Makefile; the pull
  request says `Part of muster-io/muster#<issue>` and `Story: S-252`, and the issue here is closed by hand once it
  merges.
- **Specification copy** (`api/bridge.yaml`): replaced by Muster's from `master`; the models regenerated (never listed).
- **Package** (`src/muster_bridge/`): `config.py` — `pages`, refused without both protocols; `messenger.py` — a new
  `@runtime_checkable` protocol `DirectMessageEditor` with `edit_direct_message(bot, message_id, message)`, `DirectMessenger`
  unchanged; `app.py` — the route of `editDirectMessage` and the `layout` and buttons passed
  on; `events.py` — the press of a direct message with `direct_chat_id`; `problems.py` — the optional `reason` of
  `Forbidden`; `__init__.py` exports `DirectMessageEditor`.
- **Tests**: `tests/test_spec.py`, `test_config.py`, `test_app.py`, `test_events.py`, `test_problems.py`.

- **Compatibility and checks**: accept a code response without `chat_id`. Require a non-empty chat id for a
  Page. Use `DirectMessageProblem` only for the 403 of a direct message. Send the new reasons only for Pages.
  Validate both response forms and return the first chat and message ids on replay. Test two identical edit bodies with different URL ids,
  a missing chat, a legacy code-only messenger and a direct press in both modes. A press on a direct message
  always gets a private answer when answered. If an ephemeral answer or pop-up is unavailable, use the
  direct chat with the person who pressed and report `shown_as: direct`. Keep the Thread fallback for other messages. Extend `examples/memory_bridge.py`
  to send and edit Pages. In the Makefile add `direct_message_page` to `STEPS` and `RUN2_SKIP`. The full
  memory example passes this step unattended and interactively. Gateway and thread-only checks skip it.

## Steps

1. Take the copy and regenerate. Check: the copy check and the models check of `make ci`.
2. Write `pages`, the edit, the reasons and the press with their tests. Check: `make ci`.
3. Update the example and the exact conformance sets. Write README.md and run the conformance check. Check: `make conformance`.

## Verification

Before integration, compare the candidate spec via `MUSTER_SPEC_URL` and run conformance with the candidate
binary or a pullable image. Repeat with published master and edge after S-250 merges, recording both results.

In the repository: `make ci conformance` passes. Against Muster: with `make dev` running from Muster's `master`, the
`examples/memory_bridge.py` with `pages` set receives a Page of a person whose rule is "Direct message" through its link, with its
`layout` and buttons, and its edit after an Acknowledge.

## Open questions

None.

## Notes

- Suggested commit: `feat: support pages by direct message`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases.
- **Maintainer** (operator attention): merges the release pull request that release-please opens, which releases a new
  `0.x` minor version on PyPI with the feature (ADR-0017); an agent never merges a release pull request.
- The copy check fails on the library's `master` from S-250's merge until this story merges; that failure is expected.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-13 | partial | the Python library; Muster's side S-250, Go S-251 |
| C-43.AC-10 | partial | a bridge built on the library declares and serves the Page support |
