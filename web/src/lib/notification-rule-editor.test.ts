// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { describe, expect, test } from "vitest";

import { accountLink, directAt } from "../test/fixtures/notification-rules";
import type { NotificationRuleAction } from "../api/gen/model";
import {
  type ActionDraft,
  type CallContext,
  type Draft,
  MAX_ACTIONS,
  actionDraft,
  actionOf,
  addAfter,
  canMerge,
  changeAction,
  changeKind,
  checkDraft,
  directOffers,
  directState,
  draftOf,
  issuesOf,
  keptCalls,
  liveGateways,
  maskContact,
  mergeWaits,
  momentsOf,
  move,
  newAction,
  removeAt,
  sameMoment,
  sameSet,
  setOf,
} from "./notification-rule-editor";

const GW = { id: "CN00000000GW01", name: "Example Gateway" };
const GW2 = { id: "CN00000000GW02", name: "Backup Gateway" };

const mention = (): ActionDraft => newAction("mention");
const wait = (minutes: number | string): ActionDraft => ({
  ...newAction("wait"),
  minutes: String(minutes),
});
const call = (gatewayId = GW.id): ActionDraft => newAction("call", gatewayId);

const ctx = (over: Partial<CallContext> = {}): CallContext => ({
  gateways: [GW],
  callable: new Set([GW.id]),
  kept: new Map(),
  ...over,
});

const draft = (normal: ActionDraft[], important: ActionDraft[] = [mention()]): Draft => ({
  normal,
  important,
});

const kinds = (rule: readonly ActionDraft[]) =>
  rule.map((a) => (a.kind === "wait" ? `wait ${a.minutes}` : a.kind));

describe("the draft and its conversion", () => {
  test("keeps stored ids even for deleted links, distinguishes the links and counts each as a Page", () => {
    const first: NotificationRuleAction = {
      kind: "direct_message",
      account_link_id: "AK0000000000A1",
      account_link: null,
      available: false,
      unavailable_reason: "account_link_deleted",
    };
    const second: NotificationRuleAction = {
      kind: "direct_message",
      account_link_id: "AK0000000000A2",
    };
    const read = { normal: [first], important: [first, second] };
    const d = draftOf(read);
    expect(checkDraft(d, ctx()).ok).toBe(true);
    const saved = { kind: first.kind, account_link_id: first.account_link_id };
    expect(setOf(d, first.account_link_id)).toEqual({
      normal: [saved],
      important: [saved, second],
    });
    const reordered = setOf({ ...d, important: move(d.important, 1, -1) });
    expect(reordered.important).toEqual([second, saved]);
    expect(sameSet(read, reordered)).toBe(false);
  });

  test("omits the sole link only on addition and counts unreachable links for the API", () => {
    const live = accountLink();
    const blocked = accountLink("slack", "direct_messages_not_accepted", "AK0000000000A2");
    const unsupported = accountLink("bridge", "bridge_no_direct_messages", "AK0000000000A3");
    const only = directOffers([live, unsupported], true);
    const multiple = directOffers([blocked, live], true);
    const added = draft(changeKind([mention()], 0, "direct_message", "", only));
    expect(setOf(added, only.soleId).normal).toEqual([{ kind: "direct_message" }]);
    expect(setOf(added, multiple.soleId).normal).toEqual([
      { kind: "direct_message", account_link_id: live.id },
    ]);
    const explicit = draft(changeKind([mention()], 0, "direct_message", "", multiple));
    expect(setOf(explicit, multiple.soleId).normal).toEqual([
      { kind: "direct_message", account_link_id: live.id },
    ]);
    expect(checkDraft(explicit, ctx()).ok).toBe(true);
    expect(checkDraft(explicit, ctx({ callable: null })).normal.problems).toEqual(["needs_page"]);
    expect(directOffers([live], false).first).toBeUndefined();
  });

  test("a refreshed link distinguishes removal, unsupported Pages and an unreachable account for saved and new actions", () => {
    const link = accountLink("bridge");
    const saved = draftOf({
      normal: [
        {
          kind: "direct_message",
          account_link_id: link.id,
          available: false,
          unavailable_reason: "direct_messages_disabled",
        },
      ],
      important: [],
    });
    const added = changeKind([mention()], 0, "direct_message", "", directOffers([link], true));
    for (const action of [...saved.normal, ...added]) {
      const unknown = directOffers(undefined, true);
      expect(unknown.first).toBeUndefined();
      expect(unknown.soleId).toBeUndefined();
      expect(directState(action, unknown).unavailableReason).toBe(action.unavailableReason);
      expect(directState(action, directOffers([], true)).unavailableReason).toBe(
        "account_link_deleted",
      );
      expect(
        directState(
          action,
          directOffers([accountLink("bridge", "bridge_no_direct_messages")], true),
        ).unavailableReason,
      ).toBe("bridge_no_direct_messages");
      expect(
        directState(action, directOffers([accountLink("bridge", "connection_deleted")], true))
          .unavailableReason,
      ).toBe("connection_deleted");
      expect(
        directState(action, directOffers([accountLink("bridge", "bot_blocked")], true))
          .unavailableReason,
      ).toBeNull();
      expect(directState(action, directOffers([link], false)).unavailableReason).toBe(
        "direct_messages_disabled",
      );
      expect(directState(action, directOffers([link], true)).unavailableReason).toBeNull();
      expect(actionOf(action)).toEqual({ kind: "direct_message", account_link_id: link.id });
    }
  });

  test("a missing list uses only the latest matching saved link and cannot create new offers", () => {
    const original = accountLink("bridge", "direct_messages_disabled");
    const action = actionDraft(directAt(original));
    const other = directAt(accountLink("slack", null, "AK0000000000A2"));
    const unmatched = directOffers(undefined, true, { normal: [other], important: [] });
    expect(directState(action, unmatched)).toMatchObject({
      current: action.link,
      unavailableReason: "direct_messages_disabled",
    });
    const changed = directAt({
      ...accountLink("bridge", "connection_deleted"),
      connection: { id: "CN0000000000A1", name: "Renamed" },
    });
    const matching = directOffers(undefined, true, { normal: [other], important: [changed] });
    expect(matching.first).toBeUndefined();
    expect(directState(action, matching)).toMatchObject({
      current: changed.account_link,
      unavailableReason: "connection_deleted",
    });
    const deleted = directOffers(undefined, true, {
      normal: [{ ...changed, account_link: null, unavailable_reason: "account_link_deleted" }],
      important: [],
    });
    expect(directState(action, deleted)).toMatchObject({
      current: null,
      unavailableReason: "account_link_deleted",
    });
    expect(
      directState(
        action,
        directOffers([accountLink("bridge")], true, { normal: [changed], important: [] }),
      ).unavailableReason,
    ).toBeNull();
  });

  test("maps direct message problems to their action, including default rules", () => {
    expect(
      issuesOf([
        { pointer: "/important/1/account_link_id", code: "required" },
        { pointer: "/normal/0", code: "account_link_required" },
        { pointer: "/important/2", code: "direct_messages_disabled" },
      ]).issues,
    ).toEqual([
      { rule: "important", index: 1, problem: "account_link_choice" },
      { rule: "normal", index: 0, problem: "account_link_required" },
      { rule: "important", index: 2, problem: "direct_messages_disabled" },
    ]);
    expect(
      issuesOf(
        [{ pointer: "/notification_rules/important/0", code: "direct_message_not_allowed" }],
        "/notification_rules",
      ).issues,
    ).toEqual([{ rule: "important", index: 0, problem: "direct_message_not_allowed" }]);
  });

  test("a read becomes a draft and goes back as only kind, gateway_id and wait_seconds", () => {
    const read: NotificationRuleAction[] = [
      { kind: "mention", available: true, gateway: null, unavailable_reason: null },
      { kind: "wait", wait_seconds: 180, available: true, gateway: null, unavailable_reason: null },
      {
        kind: "call",
        gateway_id: GW.id,
        gateway: GW,
        available: false,
        unavailable_reason: "no_confirmed_contact",
      },
    ];
    const d = draftOf({ normal: read, important: [] });
    expect(kinds(d.normal)).toEqual(["mention", "wait 3", "call"]);
    expect(d.normal[2]?.gatewayId).toBe(GW.id);
    expect(new Set(d.normal.map((a) => a.key)).size).toBe(3);
    expect(setOf(d)).toEqual({
      normal: [
        { kind: "mention" },
        { kind: "wait", wait_seconds: 180 },
        { kind: "call", gateway_id: GW.id },
      ],
      important: [],
    });
  });

  test("a call without a gateway goes without gateway_id; a wait as typed goes in seconds", () => {
    expect(actionOf({ ...call(), gatewayId: "" })).toEqual({ kind: "call" });
    expect(actionOf(wait("61"))).toEqual({ kind: "wait", wait_seconds: 3660 });
    expect(actionOf(newAction("wait"))).toEqual({ kind: "wait", wait_seconds: 300 });
  });

  test("two sets are the same whatever a read adds to their actions", () => {
    const read = {
      normal: [{ kind: "mention" as const, available: true }],
      important: [{ kind: "call" as const, gateway: GW, gateway_id: GW.id, available: true }],
    };
    const sent = { normal: [{ kind: "mention" as const }], important: [actionOf(call())] };
    const other = { normal: sent.normal, important: [actionOf(call(GW2.id))] };
    expect(sameSet(read, sent)).toBe(true);
    expect(sameSet(read, other)).toBe(false);
    expect(sameSet(read, { normal: [], important: read.important })).toBe(false);
    const minute = { normal: [actionOf(wait(1))], important: [] };
    const twoMinutes = { normal: [actionOf(wait(2))], important: [] };
    expect(sameSet(minute, twoMinutes)).toBe(false);
  });
});

describe("the operations", () => {
  test("add at the end or after any action, remove, move up and down", () => {
    const [a, b, c] = [mention(), wait(3), call()];
    const rule = [a, b];
    expect(kinds(addAfter(rule, rule.length - 1, c))).toEqual(["mention", "wait 3", "call"]);
    expect(kinds(addAfter(rule, 0, c))).toEqual(["mention", "call", "wait 3"]);
    expect(kinds(addAfter(rule, -1, c))).toEqual(["call", "mention", "wait 3"]);
    expect(kinds(removeAt([a, b, c], 1))).toEqual(["mention", "call"]);
    expect(move([a, b, c], 2, -1).map((x) => x.key)).toEqual([a.key, c.key, b.key]);
    expect(move([a, b, c], 0, 1).map((x) => x.key)).toEqual([b.key, a.key, c.key]);
    expect(move([a, b, c], 0, -1).map((x) => x.key)).toEqual([a.key, b.key, c.key]);
    expect(move([a, b, c], 2, 1).map((x) => x.key)).toEqual([a.key, b.key, c.key]);
  });

  test("changing the kind keeps the key: a call takes its gateway, a wait 5 minutes", () => {
    const a = mention();
    const toCall = changeKind([a], 0, "call", GW.id);
    expect(toCall[0]).toEqual({ key: a.key, kind: "call", gatewayId: GW.id, minutes: "" });
    const toWait = changeKind(toCall, 0, "wait");
    expect(toWait[0]).toEqual({ key: a.key, kind: "wait", gatewayId: "", minutes: "5" });
    expect(changeKind(toWait, 0, "wait")[0]).toBe(toWait[0]);
    expect(changeAction(toWait, 0, { minutes: "12" })[0]?.minutes).toBe("12");
  });

  test("Merge the waits makes one wait of their sum, 20 and 30 one of 50, never past 60", () => {
    const rule = [mention(), wait(20), wait(30), mention()];
    expect(canMerge(rule, 2)).toBe(true);
    expect(kinds(mergeWaits(rule, 2))).toEqual(["mention", "wait 50", "mention"]);
    expect(mergeWaits(rule, 2)[1]?.key).toBe(rule[1]?.key);
    const over = [mention(), wait(40), wait(30)];
    expect(canMerge(over, 2)).toBe(false);
    expect(kinds(mergeWaits(over, 2))).toEqual(["mention", "wait 40", "wait 30"]);
    expect(canMerge([mention(), wait(30), wait(30)], 2)).toBe(true);
    expect(canMerge([mention(), wait(0), wait(30)], 2)).toBe(false);
    expect(canMerge(rule, 1)).toBe(false);
  });
});

describe("the checks of notification_rule.limits", () => {
  test("at most 10 actions, waits included", () => {
    const ten = [mention(), ...Array.from({ length: MAX_ACTIONS - 1 }, () => wait(1))];
    expect(checkDraft(draft(ten), ctx()).normal.problems).toEqual([]);
    const eleven = [...ten, mention()];
    const checks = checkDraft(draft(eleven), ctx());
    expect(checks.normal.problems).toEqual(["too_many"]);
    expect(checks.ok).toBe(false);
  });

  test("each wait a whole number of minutes from 1 to 60", () => {
    for (const ok of [1, 60, "7"]) {
      expect(checkDraft(draft([mention(), wait(ok), mention()]), ctx()).ok).toBe(true);
    }
    for (const bad of [0, 61, "1.5", "", "-3", "x"]) {
      const checks = checkDraft(draft([mention(), wait(bad), mention()]), ctx());
      expect(checks.normal.actions[1]?.problems).toEqual(["wait_range"]);
      expect(checks.ok).toBe(false);
    }
  });

  test("a rule needs a Mention, a direct message or a call", () => {
    const checks = checkDraft(draft([wait(3)], []), ctx());
    expect(checks.normal.problems).toEqual(["needs_page"]);
    expect(checks.important.problems).toEqual(["needs_page"]);
    expect(checkDraft(draft([call()], [call()]), ctx()).ok).toBe(true);
  });

  test("a wait at the end and two waits in a row are warnings that keep the rules savable", () => {
    const checks = checkDraft(draft([mention(), wait(20), wait(30), mention(), wait(5)]), ctx());
    expect(checks.ok).toBe(true);
    expect(checks.normal.actions.map((a) => a.warnings)).toEqual([
      [],
      [],
      ["waits_in_row"],
      [],
      ["wait_at_end"],
    ]);
    expect(checks.normal.actions[2]?.mergeable).toBe(true);
    const over = checkDraft(draft([mention(), wait(40), wait(30)]), ctx());
    expect(over.normal.actions[2]?.warnings).toEqual(["wait_at_end", "waits_in_row"]);
    expect(over.normal.actions[2]?.mergeable).toBe(false);
    expect(over.ok).toBe(true);
  });
});

describe("the checks of a call", () => {
  test("a call through a gateway with a confirmed contact can run", () => {
    const checks = checkDraft(draft([call()]), ctx());
    expect(checks.normal.actions[0]).toEqual({
      problems: [],
      warnings: [],
      mergeable: false,
      call: { available: true },
    });
  });

  test("without a confirmed contact it is contact_required, unless a stored call through it is kept", () => {
    const none = ctx({ callable: new Set() });
    expect(checkDraft(draft([call()]), none).normal.actions[0]?.problems).toEqual([
      "contact_required",
    ]);
    const kept = ctx({ callable: new Set(), kept: new Map([[GW.id, 1]]) });
    const checks = checkDraft(draft([call()], [mention(), call()]), kept);
    expect(checks.normal.actions[0]?.call).toEqual({
      available: false,
      reason: "no_confirmed_contact",
    });
    expect(checks.normal.actions[0]?.problems).toEqual([]);
    // The one kept call is spent by the normal rule; a second one is checked.
    expect(checks.important.actions[1]?.problems).toEqual(["contact_required"]);
    expect(checks.ok).toBe(false);
  });

  test("a call whose gateway was deleted passes only as a kept call", () => {
    const gone = ctx({ gateways: [GW2], callable: new Set([GW2.id]) });
    expect(checkDraft(draft([call()]), gone).normal.actions[0]?.problems).toEqual([
      "gateway_deleted",
    ]);
    const kept = { ...gone, kept: new Map([[GW.id, 1]]) };
    expect(checkDraft(draft([call()]), kept).normal.actions[0]?.call).toEqual({
      available: false,
      reason: "gateway_deleted",
    });
    const nothing = ctx({ gateways: [], callable: new Set() });
    expect(checkDraft(draft([call()]), nothing).normal.actions[0]?.problems).toEqual([
      "gateway_required",
    ]);
  });

  test("a call without a gateway needs one chosen, or a gateway to exist", () => {
    const blank = { ...call(), gatewayId: "" };
    expect(checkDraft(draft([blank]), ctx()).normal.actions[0]?.problems).toEqual([
      "gateway_choice",
    ]);
    const none = checkDraft(draft([blank]), ctx({ gateways: [] }));
    expect(none.normal.actions[0]?.problems).toEqual(["gateway_required"]);
  });

  test("an owner without contacts, the Organization, needs only a gateway", () => {
    const org = ctx({ gateways: [GW, GW2], callable: null });
    expect(checkDraft(draft([call(GW2.id)]), org).ok).toBe(true);
  });

  test("the kept calls count each gateway across both rules; the gateways a read names count as existing", () => {
    expect(
      keptCalls({
        normal: [{ kind: "call", gateway_id: GW.id }, { kind: "mention" }],
        important: [
          { kind: "call", gateway_id: GW.id },
          { kind: "call", gateway: GW2, gateway_id: GW2.id },
        ],
      }),
    ).toEqual(
      new Map([
        [GW.id, 2],
        [GW2.id, 1],
      ]),
    );
    expect(keptCalls(null)).toEqual(new Map());
    const read: { normal: NotificationRuleAction[]; important: NotificationRuleAction[] } = {
      normal: [
        {
          kind: "call",
          gateway_id: GW2.id,
          gateway: GW2,
          unavailable_reason: "no_confirmed_contact",
        },
      ],
      important: [
        {
          kind: "call",
          gateway_id: "CN00000000GW03",
          gateway: { id: "CN00000000GW03", name: "Gone" },
          unavailable_reason: "gateway_deleted",
        },
        { kind: "call", gateway_id: "CN00000000GW04", gateway: null },
      ],
    };
    expect(liveGateways([GW], read)).toEqual([GW, GW2]);
    expect(liveGateways([GW, GW2], read)).toEqual([GW, GW2]);
    // A gateway known from a contact that outlived it, which the read names as deleted, does not exist.
    const gone = { id: "CN00000000GW03", name: "Gone" };
    expect(liveGateways([GW, gone], read)).toEqual([GW, GW2]);
  });
});

describe("the problems of a 422", () => {
  test("go to the rule or the action by their pointers", () => {
    const { issues, rest } = issuesOf([
      { pointer: "/normal/0/wait_seconds", code: "out_of_range" },
      { pointer: "/important/1/wait_seconds", code: "required" },
      { pointer: "/important/2/gateway_id", code: "required" },
      { pointer: "/important/3/gateway_id", code: "unknown_id" },
      { pointer: "/important/4", code: "contact_required" },
      { pointer: "/normal/5", code: "gateway_required" },
      { pointer: "/normal/6/kind", code: "invalid_format" },
      { pointer: "/normal", code: "required" },
      { pointer: "/important", code: "out_of_range" },
      { pointer: "/important", code: "something" },
      { pointer: "/state", code: "invalid_format" },
      { pointer: "/notification_rules/normal", code: "required" },
    ]);
    expect(issues).toEqual([
      { rule: "normal", index: 0, problem: "wait_range" },
      { rule: "important", index: 1, problem: "wait_range" },
      { rule: "important", index: 2, problem: "gateway_choice" },
      { rule: "important", index: 3, problem: "gateway_deleted" },
      { rule: "important", index: 4, problem: "contact_required" },
      { rule: "normal", index: 5, problem: "gateway_required" },
      { rule: "normal", index: 6, problem: "invalid" },
      { rule: "normal", index: null, problem: "needs_page" },
      { rule: "important", index: null, problem: "too_many" },
      { rule: "important", index: null, problem: "invalid" },
    ]);
    expect(rest).toEqual([
      { pointer: "/state", code: "invalid_format" },
      { pointer: "/notification_rules/normal", code: "required" },
    ]);
    const format = issuesOf([{ pointer: "/important/0/gateway_id", code: "invalid_format" }]);
    expect(format.issues).toEqual([{ rule: "important", index: 0, problem: "invalid" }]);
  });

  test("of the Organization's rules come under /notification_rules", () => {
    const { issues, rest } = issuesOf(
      [
        { pointer: "/notification_rules/important/1/wait_seconds", code: "out_of_range" },
        { pointer: "/notification_rules/normal", code: "required" },
        { pointer: "/notification_rules/important/2/gateway_id", code: "unknown_id" },
        { pointer: "/important/0/wait_seconds", code: "out_of_range" },
        { pointer: "/name", code: "required" },
      ],
      "/notification_rules",
    );
    expect(issues).toEqual([
      { rule: "important", index: 1, problem: "wait_range" },
      { rule: "normal", index: null, problem: "needs_page" },
      { rule: "important", index: 2, problem: "gateway_deleted" },
    ]);
    expect(rest).toEqual([
      { pointer: "/important/0/wait_seconds", code: "out_of_range" },
      { pointer: "/name", code: "required" },
    ]);
  });

  test("an owner without contacts keeps the calls of its own stored rules through a deleted gateway", () => {
    // The Organization: every gateway that exists is offered; its stored calls through a deleted one are kept.
    const org = ctx({ gateways: [GW2], callable: null, kept: new Map([[GW.id, 1]]) });
    const checks = checkDraft(draft([call(GW2.id)], [call(GW.id), call(GW.id)]), org);
    expect(checks.normal.actions[0]?.call).toEqual({ available: true });
    expect(checks.important.actions[0]?.call).toEqual({
      available: false,
      reason: "gateway_deleted",
    });
    expect(checks.important.actions[1]?.problems).toEqual(["gateway_deleted"]);
  });
});

describe("the moments of the preview", () => {
  test("Mention, wait 3, call, wait 10, call are three moments at 0, 3 and 13 minutes", () => {
    const rule = [mention(), wait(3), call(), wait(10), call()];
    const moments = momentsOf(rule);
    expect(moments.map((m) => [m.minutes, m.first, kinds(m.actions)])).toEqual([
      [0, 0, ["mention"]],
      [3, 2, ["call"]],
      [13, 4, ["call"]],
    ]);
    expect(sameMoment(moments[1]!, moments[2]!)).toBe(true);
    expect(sameMoment(moments[0]!, moments[1]!)).toBe(false);
  });

  test("actions without a wait between them are one moment; waits in a row add up; a trailing wait makes none", () => {
    const rule = [wait(2), mention(), call(), wait(20), wait(30), mention(), wait(5)];
    expect(momentsOf(rule).map((m) => [m.minutes, kinds(m.actions)])).toEqual([
      [2, ["mention", "call"]],
      [52, ["mention"]],
    ]);
    expect(momentsOf([mention(), wait("x"), mention()]).map((m) => m.minutes)).toEqual([0, 0]);
    expect(momentsOf([])).toEqual([]);
  });

  test("moments with the same actions in another order are the same", () => {
    const [a, b] = momentsOf([mention(), call(), wait(1), call(), mention()]);
    expect(sameMoment(a!, b!)).toBe(true);
    const [c, d] = momentsOf([call(GW.id), wait(1), call(GW2.id)]);
    expect(sameMoment(c!, d!)).toBe(false);
  });
});

test("a contact is masked but for its first four and last two digits", () => {
  expect(maskContact("+7 900 123 45 00")).toBe("+7 900 *** ** 00");
  expect(maskContact("+10000000005")).toBe("+1000*****05");
  expect(maskContact("+123456")).toBe("+123456");
});
