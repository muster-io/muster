// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { describe, expect, test } from "vitest";

import { blankProfile, profileUsage } from "./message-profiles";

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
