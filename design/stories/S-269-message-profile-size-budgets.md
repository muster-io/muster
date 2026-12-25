---
id: S-269
title: "Keep a protected minimum when blocks fail or a message is too long (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-268, S-211]
covers: [C-44.FR-15, C-44.FR-33, C-44.AC-15, C-12.FR-6, C-12.FR-11]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/messageprofiles/validate.go
  - internal/messageprofiles/validate_test.go
  - internal/messages/profilebudget.go
  - internal/messages/profilebudget_test.go
  - internal/messages/profilemeasure.go
  - internal/messages/profilemeasure_test.go
  - internal/messages/profilepreview.go
  - internal/messages/profileheading_test.go
  - internal/messages/profilelabels_test.go
  - internal/messages/profilelinks_test.go
  - internal/messages/profiletemplates.go
  - internal/messages/profilethread.go
  - internal/messages/profilethread_test.go
  - internal/messages/profilealerts.go
  - internal/messages/profilelinks.go
  - internal/messages/profileservice.go
  - internal/messages/safe.go
  - internal/messages/safe_test.go
  - internal/messages/shorten.go
  - internal/messages/shorten_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - test/e2e/message_profile_size_budgets_test.go
acceptance:
  - "[C-44.FR-15, C-44.AC-15] At each channel boundary, one unit below and above it, the preview explains every discarded block. Overflow counts and surviving links describe exactly the visible rows. A failed profile still produces the protected minimum. The final overflow link carries separate counts of omitted firing and resolved Alerts, excluding hidden rows."
  - "[C-44.FR-33, C-44.AC-15] No split grapheme, open markup, broken link, accidental mention or partial strike survives. Never restore hidden buttons, disclose excluded labels or emit a second message to fit content."
verify: "make ci e2e-go"
operator_attention: false
issue: 998
---

# S-269. Keep a protected minimum when blocks fail or a message is too long (BE)

## Scope

**IN**

- Fit a single message to each channel. Reserve the protected minimum first. Drop optional blocks by priority, remaining extra links, additional assignees and verbose notices in order before shortening the Alert name and finally using the minimum.

**OUT**

- S-270 through S-273 verify native payloads. S-276 proves live failure recovery.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-15, C-44.FR-33, C-44.AC-15.
- `previewMessageProfile`, `ProfileRenderBudget`, `BlockDiagnostic`, `message.value_cap`, `delivery limits`, `ADR-0005`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Use a single monotonic reduction pass with stable ties. Test the six steps, fallback body and JSON overhead. Recompute consumers of removed pairs, never re-add a discarded block. Verify failure accounting for two unrelated templates.
3. Prove the successful and refused or degraded cases in `test/e2e/message_profile_size_budgets_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST a Unicode draft to `previewMessageProfile` with a real group and with the example. Check the existing source and Destination permissions, an invalid priority and a previously valid request. Check one below, exactly at and one above 16,383 Mattermost code points, 4096 Telegram UTF-16 units after HTML parsing, 3000 Slack section characters and 50 blocks. Check the Bridge cached limit and the 500-character floor without cached information, the independent 512-character title and the complete JSON request at 4 MiB minus one byte, exactly 4 MiB and 4 MiB plus one byte, including escaping, fallback and envelope overhead. Verify that a valid 100,000-code-point body repeated in `layout` still fits when JSON escaping pushes the request above 1 MiB. Lower `max_body_length` by one and check that the body alone now exceeds its limit. Record the basis of each measurement. S-270 through S-273 compare actual requests, test markers, Mentions, actions, Slack fields and notification text and the final Bridge envelopes with the fakes.

Verify all six reductions, stable ties, the first fit, an omitted or disabled Service, assignment and warning protection, Thread event text and button restrictions. Compare diagnostics by occurrence, released label and annotation pairs, original Alert ownership, remaining links and both eligible counts after each cut in English and Russian. Exercise composite emoji, combining marks, markup and the 4 KiB value cap. Check that two faulty templates execute once per occurrence, survive shortening as independent causes and never mutate live state from preview. Run `TestMessageProfileTemplateRecovery` alongside `TestMessageProfileSizeBudgets`. Corrupt the pinned fixture on an isolated test database and verify one independent minimum without filtered values, unrelated actions or extra sends.

Keep the earlier byte-cap and original-pair regression checks on Telegram with three-byte characters. This crosses the 4 KiB input cap while keeping the combined output within Telegram's limit. Test the corresponding whole-message overflow separately.

Under tight budgets check that a Page still identifies failed Mentions and an Alerts added reply still names the previous Owner and explains acknowledgement removal, in both languages. Keep recipients and the Page Lead unchanged. First check the original individual warning with an oversized schedule. When the warnings themselves overflow, check the shared reason with every login, then a shorter prefix of whole logins and the exact number omitted. Verify a long single assignment with and without Service, a two-unit Telegram title and a final escaped character on an attached line.

Once optional content has been reduced, dropping a link must not revive its suppressed annotation. Test the longest fitting prefix and the next candidate with 1000 Alerts carrying three distinct URLs each. Bound the number of full measurements, check visible rows and both exact remainders, and run `go test ./internal/messages -run '^$' -bench '^BenchmarkProfileBudgetSharedLinks1000x3$' -benchmem` in the lab.

**Failure check.** No split grapheme, open markup, broken link, accidental mention or partial strike survives. Never restore hidden buttons, disclose excluded labels or emit a second message to fit content.

## Open questions

None.

## Notes

- The API handler owns the authorized Bridge cache lookup and result mapping. The validator owns per-occurrence priority. Measure effective sections and the available JSON representation in this story. Only an adapter knows the complete native payload and Destination-specific additions, so it supplies that final measurement in S-270 through S-273. Delivery renders a shared Desired state per markup. Never shorten it to an arbitrary Destination's cached limit.
- Reuse the existing extended grapheme implementation for byte and character caps. Keep the existing production reader and the C-38 shortening order through S-276.
- For S-273, supply the selected Connection's `limits.max_body_length` and build the real request for each candidate through `messages.ProfileRequest.NativePayload`. Pass the uncut CommonMark body, plain title without the separate emoji and complete encoded request to `messages.MeasureProfile`. The [Go SDK](https://github.com/muster-io/muster-bridge-go/blob/e589823cbc391c5ba1203f1ffae58d90faef871e/server.go#L51-L55) and [Python SDK](https://github.com/muster-io/muster-bridge-python/blob/041a4b815ffdf6665c6cb36d2764706cf843cb55/src/muster_bridge/app.py#L248-L254) accept up to 4,194,304 bytes inclusive for that entire JSON body, including addressing, fallback text, blocks, actions, Mentions and escaping. The body range is 500 to 100,000 code points. Measure the shared Desired state against the protocol ceiling before selecting a particular Connection.
- Keep a separate ASCII regression at and above the 4 KiB cap alongside the multibyte Telegram examples.
- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): keep a protected minimum when blocks fail or a message is too long`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-15 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-267, S-268, S-279 |
| C-44.AC-15 | full | — |
| C-12.FR-6 | partial | S-266, S-276 |
| C-12.FR-11 | full | L2 revision only |
