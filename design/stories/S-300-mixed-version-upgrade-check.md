---
id: S-300
title: "Exercise a rolling update with two different Muster binaries"
capability: C-44
kind: infra
layer: L2
depends_on: [S-261, S-004, S-006]
covers: [C-44.FR-6, C-44.FR-32, C-44.AC-6]
files_touched:
  - Makefile
  - internal/db/upgrade_integration.go
  - test/e2e/harness.go
  - test/upgrade/identity.go
  - test/upgrade/identity_test.go
  - test/upgrade/harness.go
  - test/upgrade/rolling_test.go
  - test/upgrade/migrations_test.go
  - test/upgrade/testdata/**
acceptance:
  - "[C-44.FR-6, C-44.AC-6] On PostgreSQL 14 and 17 the check starts 0.2.5 before expansion, pauses its Route write, starts the candidate and observes the late transaction and fake requests on a shared data set."
  - "[C-44.FR-32, C-44.AC-6] The check refuses identical binary revisions. It can interrupt and resume a batch without recreating the database. A separate disposable database completes up, down and up of the new migrations."
verify: "make ci upgrade-check"
operator_attention: false
issue: 1029
---

# S-300. Exercise a rolling update with two different Muster binaries

## Scope

**IN**

- An upgrade must tolerate a retiring replica whose last write finishes after its registration disappears. The release check must use two distinct binary revisions against one database and retain evidence of their identities and outstanding work.

**OUT**

- S-262 supplies profile backfill. S-276, S-302 and S-295 add their activation assertions. This check does not authorize a product downgrade.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-6, C-44.FR-32, C-44.AC-6.
- `make upgrade-check`, `PREVIOUS_MUSTER`, `CANDIDATE_MUSTER`, `replicas`, `delivery leases`, `test/e2e`, `NFR-11`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Record binary identities and schema versions. Check that the fixture can observe a waiting database writer before releasing it.
2. Add an isolated Make target with explicit binary inputs, deterministic database barriers and captured readiness, lease and request counts. Demonstrate both sides of a late commit, preserve fixture data on restart and prove the existing same-binary suite still works.
3. Prove the successful and refused or degraded cases in `test/upgrade/rolling_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci upgrade-check`.

## Verification

Use disposable databases and fakes, with the old binary running before expansion. Record the two different executable SHAs.

Run make upgrade-check with 0.2.5 and the candidate on each PostgreSQL version. Capture both version outputs and a blocked write followed by its release. Repeat with identical inputs and require refusal before touching the database.

**Failure check.** The check refuses identical binary revisions. It can interrupt and resume a batch without recreating the database. A separate disposable database completes up, down and up of the new migrations.

## Open questions

None.

## Notes

- Keep executable identity checks independently testable without PostgreSQL or a running Muster. Use
  both the integration and e2e build tags for the mixed suite, including the test-only entry to the
  embedded migration driver. Only the separate disposable database runs down migrations.
- Interrupt a real open Alert Group update after its first checkpoint. The profile backfill and its
  activation guard join this fixture in S-262.
- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the 0.2.5 baseline. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `test(e2e): exercise a rolling update with two different Muster binaries`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-6 | full | — |
| C-44.FR-32 | partial | S-262, S-301, S-268, S-276 |
| C-44.AC-6 | full | — |
