// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { describe, expect, test } from "vitest";

import type { MessageProfileDraft, Permission } from "../api/gen/model";
import { testDraft, tester } from "../test/fixtures/message-tests";
import { blankProfile, messageTestAccess, needsLinkRules, profileUsage } from "./message-profiles";

test("editor tests require readiness for this active User and every referenced read", () => {
  const permissions: Permission[] = [
    ...tester.permissions,
    "routes:read",
    "link-rules:read",
    "alerts:read",
    "alert-groups:read",
  ];
  const me = { ...tester, permissions };
  const session = { ...me, state: "active" as const };
  const real: MessageProfileDraft = {
    ...testDraft,
    route_id: "RT000000000001",
    route_channels: {
      slack: { changes: [{ id: "MB000000000001", settings: { rules: ["KR000000000001"] } }] },
    },
    source: { alert_group_id: "AG000000000001" },
  };
  expect(messageTestAccess(session, me, real)).toBe(true);
  for (const missing of permissions) {
    const rest = permissions.filter((p) => p !== missing);
    expect(messageTestAccess({ ...session, permissions: rest }, me, real)).toBe(false);
    expect(messageTestAccess(session, { ...me, permissions: rest }, real)).toBe(false);
  }
  expect(messageTestAccess(session, undefined, real)).toBe(false);
  expect(messageTestAccess(null, me, real)).toBe(false);
  for (const ready of [false, undefined])
    expect(messageTestAccess(session, { ...me, message_tests_ready: ready }, real)).toBe(false);
  expect(
    messageTestAccess(session, { ...me, user: { ...me.user, id: "SR000000000002" } }, real),
  ).toBe(false);
  const snapshot = { channel: real.channel, stored_snapshot_id: "SS000000000001" };
  expect(messageTestAccess(session, me, snapshot)).toBe(false);
  permissions.push("stored-snapshots:read");
  expect(messageTestAccess(session, me, snapshot)).toBe(true);
});

test("Link rule references include channel additions and sparse edits except reset rules", () => {
  const id = "MB000000000005";
  const settings = { rules: ["KR0000000000AA"] };
  const blocks = [{ id, kind: "links", settings: { rules: [] } }];
  const change = { id, settings };
  expect(needsLinkRules({ blocks })).toBe(false);
  expect(
    needsLinkRules({
      blocks,
      profile_channels: { slack: { changes: [change] } },
    }),
  ).toBe(true);
  expect(
    needsLinkRules({
      blocks,
      profile_channels: { slack: { changes: [{ ...change, reset: ["rules"] }] } },
    }),
  ).toBe(false);
  expect(
    needsLinkRules({
      blocks: [],
      profile_channels: { telegram: { blocks: [{ id, kind: "links", settings }] } },
    }),
  ).toBe(true);
});

describe("a blank profile", () => {
  test("starts with one Heading with a fresh canonical Message block ID", () => {
    const first = blankProfile();
    expect(first.blocks).toEqual([
      { id: expect.stringMatching(/^MB[0-9A-HJKMNP-TV-Z]{12}$/), kind: "heading", settings: {} },
    ]);
    expect(blankProfile().blocks[0]?.id).not.toBe(first.blocks[0]?.id);
  });
});

describe("profile usage", () => {
  test("keeps explicit choices separate from inheritance including the Default route", () => {
    const routes = [
      { name: "Infrastructure", message_profile: { profile_id: "A" } },
      { name: "Billing", message_profile: { profile_id: "B" } },
      { name: "Default", message_profile: { profile_id: null } },
    ];
    expect(profileUsage(routes, "A")?.get("A")).toEqual({
      explicit: ["Infrastructure"],
      inherited: ["Default"],
    });
    expect(profileUsage(routes, "B")?.get("A")).toEqual({
      explicit: ["Infrastructure"],
      inherited: [],
    });
    expect(profileUsage(routes, "B")?.get("B")).toEqual({
      explicit: ["Billing"],
      inherited: ["Default"],
    });
  });

  test("a missing presentation does not count as inheritance or zero usage", () => {
    expect(profileUsage([{ name: "Default" }], "A")).toBeUndefined();
  });
});
