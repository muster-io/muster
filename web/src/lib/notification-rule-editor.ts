// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The editor of whole Notification rule sequences (C-41.FR-2 to FR-5): the draft of the normal and the important rule
// as rows of actions, its conversion to and from NotificationRuleSet, the operations of the editor (add after, remove,
// change kind, move, merge two waits), the checks of notification_rule.limits as the API makes them, the warnings about
// a wait at the end and two waits in a row, the problems of a 422 by their pointers, and the moments of the preview.
// A call is checked against the Notification gateways and the owner's confirmed contacts, except that as many calls
// through a gateway as the owner's stored rules have pass, across both rules, as the API keeps them.

import type {
  AccountLink,
  EntityRef,
  NotificationRuleAction,
  NotificationRuleActionKind,
  NotificationRuleSet,
  NotificationRuleUnavailableReason,
} from "../api/gen/model";
import { callGatewayId } from "./notification-rules";

/** notification_rule.limits, built in: at most 10 actions, waits included, each wait 1 to 60 whole minutes. */
export const MAX_ACTIONS = 10;
export const MIN_WAIT_MINUTES = 1;
export const MAX_WAIT_MINUTES = 60;
/** The minutes of a wait the editor adds. */
export const NEW_WAIT_MINUTES = 5;

/**
 * Whose rules an editor edits: the signed-in person's in the profile, a User's on their page, or the Organization's
 * default rules on Organization → Alert handling.
 */
export type RulesOwner =
  | { kind: "me" }
  | { kind: "user"; id: string; name: string }
  | { kind: "organization" };

export type RuleName = "normal" | "important";
export const RULE_NAMES: readonly RuleName[] = ["normal", "important"];
export type ActionKind = NotificationRuleActionKind;
export const ACTION_KINDS: readonly ActionKind[] = ["mention", "call", "direct_message", "wait"];

/** One action as the editor holds it: a call's gateway, "" for none, and a wait's minutes as typed. */
export interface ActionDraft {
  key: string;
  kind: ActionKind;
  gatewayId: string;
  minutes: string;
  /** Keep the id even when the Account link was deleted. Only a new action may use the sole link implicitly. */
  accountLinkId?: string;
  link?:
    | (Pick<AccountLink, "id" | "messenger" | "connection"> &
        Partial<Pick<AccountLink, "direct_messages">>)
    | null;
  implicit?: boolean;
  unavailableReason?: NotificationRuleUnavailableReason | null;
}

export type Draft = Record<RuleName, ActionDraft[]>;

let lastKey = 0;

function newKey(): string {
  lastKey += 1;
  return `a${lastKey}`;
}

/** A new action of the kind: a call through gatewayId, a wait of NEW_WAIT_MINUTES. */
export function newAction(kind: ActionKind, gatewayId = ""): ActionDraft {
  return {
    key: newKey(),
    kind,
    gatewayId: kind === "call" ? gatewayId : "",
    minutes: kind === "wait" ? String(NEW_WAIT_MINUTES) : "",
  };
}

/** An action of a read, or of the Organization's rules, as the editor holds it. */
export function actionDraft(action: NotificationRuleAction): ActionDraft {
  return {
    key: newKey(),
    kind: action.kind,
    ...(action.kind === "direct_message" && {
      accountLinkId: action.account_link_id ?? action.account_link?.id,
      link: action.account_link,
      unavailableReason: action.unavailable_reason,
    }),
    gatewayId: action.kind === "call" ? (callGatewayId(action) ?? "") : "",
    minutes:
      action.kind === "wait" && action.wait_seconds !== undefined
        ? String(action.wait_seconds / 60)
        : "",
  };
}

/** Both rules of a read as the editor holds them. */
export function draftOf(set: NotificationRuleSet): Draft {
  return { normal: set.normal.map(actionDraft), important: set.important.map(actionDraft) };
}

/** The minutes of a wait, NaN for anything but a number. */
export function waitMinutes(action: ActionDraft): number {
  const text = action.minutes.trim();
  return text === "" ? Number.NaN : Number(text);
}

/** A messenger can reject a Page without disqualifying the link for the API's automatic choice. */
export function directOffers(
  items: readonly AccountLink[] | undefined,
  enabled: boolean,
  rules?: NotificationRuleSet,
) {
  const links = items ?? [];
  const qualifying = links.filter((link) => link.direct_messages.state !== "unsupported");
  return {
    enabled,
    linksKnown: items !== undefined,
    saved: items === undefined && rules ? [...rules.normal, ...rules.important] : [],
    links,
    first: enabled
      ? qualifying.find((link) => link.direct_messages.state === "available")
      : undefined,
    soleId: qualifying.length === 1 ? qualifying[0]?.id : undefined,
  };
}

export type DirectOffers = ReturnType<typeof directOffers>;

/** Resolve visibility from the latest owner read without replacing the draft or changing its chosen id.
 * Unreachable links still run, while unsupported links are skipped. */
export function directState(action: ActionDraft, direct: DirectOffers) {
  const selected = direct.links.find((link) => link.id === action.accountLinkId);
  // The latest rules may have refreshed while a link read failed or is still pending. Match by
  // id across both rules because the draft may already have moved or replaced this action.
  const saved = direct.saved.find(
    (a) =>
      a.kind === "direct_message" &&
      action.accountLinkId !== undefined &&
      (a.account_link_id ?? a.account_link?.id) === action.accountLinkId,
  );
  const current = saved ? saved.account_link : (selected ?? action.link);
  if (!direct.enabled)
    return { selected, current, unavailableReason: "direct_messages_disabled" as const };
  if (!direct.linksKnown)
    return {
      selected,
      current,
      unavailableReason: saved ? saved.unavailable_reason : action.unavailableReason,
    };
  if (!selected) return { selected, current, unavailableReason: "account_link_deleted" as const };
  const { reason } = selected.direct_messages;
  const unavailableReason =
    reason === "bridge_no_direct_messages" ||
    reason === "connection_deleted" ||
    reason === "direct_messages_disabled"
      ? reason
      : null;
  return { selected, current, unavailableReason };
}

/** Send only editable fields. Compare and preview by id even for a new action that can omit it on save. */
export function actionOf(action: ActionDraft, soleId?: string): NotificationRuleAction {
  switch (action.kind) {
    case "call":
      return action.gatewayId === ""
        ? { kind: "call" }
        : { kind: "call", gateway_id: action.gatewayId };
    case "wait":
      return { kind: "wait", wait_seconds: Math.round(waitMinutes(action) * 60) };
    case "direct_message":
      return action.implicit && action.accountLinkId === soleId
        ? { kind: action.kind }
        : { kind: action.kind, account_link_id: action.accountLinkId };
    default:
      return { kind: action.kind };
  }
}

/** Both rules as a request sends them. */
export function setOf(draft: Draft, soleId?: string): NotificationRuleSet {
  const send = (action: ActionDraft) => actionOf(action, soleId);
  return { normal: draft.normal.map(send), important: draft.important.map(send) };
}

function signature(action: NotificationRuleAction): string {
  switch (action.kind) {
    case "call":
      return `call:${callGatewayId(action) ?? ""}`;
    case "wait":
      return `wait:${action.wait_seconds ?? ""}`;
    case "direct_message":
      return `direct_message:${action.account_link_id ?? action.account_link?.id ?? ""}`;
    default:
      return action.kind;
  }
}

function sameRule(a: readonly NotificationRuleAction[], b: readonly NotificationRuleAction[]) {
  return a.map(signature).join("|") === b.map(signature).join("|");
}

/** Whether two sets have the same sequences, whatever a read adds to their actions. */
export function sameSet(a: NotificationRuleSet, b: NotificationRuleSet): boolean {
  return sameRule(a.normal, b.normal) && sameRule(a.important, b.important);
}

/** The rule with action added after the action at index; index -1 adds it first, the last index at the end. */
export function addAfter(
  rule: readonly ActionDraft[],
  index: number,
  action: ActionDraft,
): ActionDraft[] {
  return [...rule.slice(0, index + 1), action, ...rule.slice(index + 1)];
}

export function removeAt(rule: readonly ActionDraft[], index: number): ActionDraft[] {
  return rule.filter((_, i) => i !== index);
}

/** The rule with the action at index of another kind: a call through gatewayId, a wait of NEW_WAIT_MINUTES. */
export function changeKind(
  rule: readonly ActionDraft[],
  index: number,
  kind: ActionKind,
  gatewayId = "",
  offers?: DirectOffers,
): ActionDraft[] {
  return rule.map((a, i) => {
    if (i !== index || a.kind === kind) return a;
    const next = { ...newAction(kind, gatewayId), key: a.key };
    if (kind !== "direct_message") return next;
    const link = offers?.first;
    if (!link) return a;
    return { ...next, link, accountLinkId: link.id, implicit: link.id === offers?.soleId };
  });
}

/** The rule with one field of the action at index changed. */
export function changeAction(
  rule: readonly ActionDraft[],
  index: number,
  change: Partial<Pick<ActionDraft, "gatewayId" | "minutes">>,
): ActionDraft[] {
  return rule.map((a, i) => (i === index ? { ...a, ...change } : a));
}

/** A deliberate choice always names the Account link. */
export function chooseLink(
  rule: readonly ActionDraft[],
  index: number,
  link: AccountLink,
): ActionDraft[] {
  return rule.map((action, i) =>
    i === index
      ? { ...action, link, accountLinkId: link.id, implicit: false, unavailableReason: null }
      : action,
  );
}

/** The rule with the action at index moved up (-1) or down (1); unchanged at either end. */
export function move(rule: readonly ActionDraft[], index: number, by: -1 | 1): ActionDraft[] {
  const own = rule[index];
  const other = rule[index + by];
  if (own === undefined || other === undefined) {
    return [...rule];
  }
  const next = [...rule];
  next[index + by] = own;
  next[index] = other;
  return next;
}

/** Whether a wait is a whole number of minutes within notification_rule.limits. */
export function validWait(action: ActionDraft): boolean {
  const minutes = waitMinutes(action);
  return Number.isInteger(minutes) && minutes >= MIN_WAIT_MINUTES && minutes <= MAX_WAIT_MINUTES;
}

/** Whether the waits at index - 1 and index can be one wait within notification_rule.limits. */
export function canMerge(rule: readonly ActionDraft[], index: number): boolean {
  const first = rule[index - 1];
  const second = rule[index];
  return (
    first?.kind === "wait" &&
    second?.kind === "wait" &&
    validWait(first) &&
    validWait(second) &&
    waitMinutes(first) + waitMinutes(second) <= MAX_WAIT_MINUTES
  );
}

/** "Merge the waits": the waits at index - 1 and index become one wait of their sum, when canMerge. */
export function mergeWaits(rule: readonly ActionDraft[], index: number): ActionDraft[] {
  const first = rule[index - 1];
  const second = rule[index];
  if (first === undefined || second === undefined || !canMerge(rule, index)) {
    return [...rule];
  }
  const merged = { ...first, minutes: String(waitMinutes(first) + waitMinutes(second)) };
  return [...rule.slice(0, index - 1), merged, ...rule.slice(index + 1)];
}

/** The calls of a set per gateway, across both rules. */
export function keptCalls(set: NotificationRuleSet | null): Map<string, number> {
  const out = new Map<string, number>();
  for (const action of set === null ? [] : [...set.normal, ...set.important]) {
    const id = action.kind === "call" ? callGatewayId(action) : undefined;
    if (id !== undefined) {
      out.set(id, (out.get(id) ?? 0) + 1);
    }
  }
  return out;
}

/**
 * The Notification gateways that exist: those known, without any a read names for a call that it reads as deleted, and
 * with those it names for a call that it does not read as deleted, which a person who cannot list Connections still
 * knows.
 */
export function liveGateways(known: readonly EntityRef[], read: NotificationRuleSet): EntityRef[] {
  const all = [...read.normal, ...read.important];
  const deleted = new Set(
    all.flatMap((a) =>
      a.kind === "call" && a.unavailable_reason === "gateway_deleted" ? [callGatewayId(a)] : [],
    ),
  );
  const out = known.filter((g) => !deleted.has(g.id));
  for (const action of all) {
    const gateway = action.kind === "call" ? action.gateway : null;
    if (
      gateway !== null &&
      gateway !== undefined &&
      action.unavailable_reason !== "gateway_deleted" &&
      !out.some((g) => g.id === gateway.id)
    ) {
      out.push({ id: gateway.id, name: gateway.name });
    }
  }
  return out;
}

/** What a call is checked against. */
export interface CallContext {
  /** The Notification gateways that exist. */
  gateways: readonly EntityRef[];
  /** The gateways at which the owner has a confirmed contact; null for an owner without contacts, the Organization. */
  callable: ReadonlySet<string> | null;
  /** The calls of the owner's stored rules per gateway, which pass without the checks (keptCalls). */
  kept: ReadonlyMap<string, number>;
}

export type ActionProblem =
  | "wait_range"
  | "gateway_required"
  | "gateway_choice"
  | "gateway_deleted"
  | "contact_required"
  | "account_link_choice"
  | "account_link_required"
  | "direct_messages_disabled"
  | "direct_message_not_allowed"
  | "invalid";
export type RuleProblem = "too_many" | "needs_page" | "invalid";
export type Warning = "wait_at_end" | "waits_in_row";

/** Whether a call can run, and why not: a kept call whose gateway was deleted or whose contact is gone. */
export type CallState =
  | { available: true }
  | { available: false; reason: NotificationRuleUnavailableReason };

export interface ActionCheck {
  problems: ActionProblem[];
  warnings: Warning[];
  /** With waits_in_row: whether "Merge the waits" makes one wait within the limits. */
  mergeable: boolean;
  /** For a call: whether it can run; null for the other kinds and for a call that is a problem. */
  call: CallState | null;
}

export interface RuleCheck {
  problems: RuleProblem[];
  actions: ActionCheck[];
}

export interface Checks {
  normal: RuleCheck;
  important: RuleCheck;
  /** No problem in either rule; warnings never count. */
  ok: boolean;
}

function checkCall(
  action: ActionDraft,
  ctx: CallContext,
  kept: Map<string, number>,
): Pick<ActionCheck, "problems" | "call"> {
  const live = ctx.gateways.some((g) => g.id === action.gatewayId);
  if (action.gatewayId === "") {
    return {
      problems: [ctx.gateways.length === 0 ? "gateway_required" : "gateway_choice"],
      call: null,
    };
  }
  if (live && (ctx.callable === null || ctx.callable.has(action.gatewayId))) {
    return { problems: [], call: { available: true } };
  }
  const reason: NotificationRuleUnavailableReason = live
    ? "no_confirmed_contact"
    : "gateway_deleted";
  const left = kept.get(action.gatewayId) ?? 0;
  if (left > 0) {
    kept.set(action.gatewayId, left - 1);
    return { problems: [], call: { available: false, reason } };
  }
  if (live) {
    return { problems: ["contact_required"], call: null };
  }
  return {
    problems: [ctx.gateways.length === 0 ? "gateway_required" : "gateway_deleted"],
    call: null,
  };
}

function checkRule(
  rule: readonly ActionDraft[],
  ctx: CallContext,
  kept: Map<string, number>,
): RuleCheck {
  const problems: RuleProblem[] = [];
  if (rule.length > MAX_ACTIONS) {
    problems.push("too_many");
  }
  if (
    !rule.some(
      (a) =>
        a.kind === "call" ||
        a.kind === "mention" ||
        (a.kind === "direct_message" && ctx.callable !== null),
    )
  ) {
    problems.push("needs_page");
  }
  const actions = rule.map((action, index): ActionCheck => {
    if (action.kind === "call") {
      return { ...checkCall(action, ctx, kept), warnings: [], mergeable: false };
    }
    if (action.kind !== "wait") {
      const forbidden = action.kind === "direct_message" && ctx.callable === null;
      return {
        problems: forbidden ? ["direct_message_not_allowed"] : [],
        warnings: [],
        mergeable: false,
        call: null,
      };
    }
    const warnings: Warning[] = [];
    if (index === rule.length - 1) {
      warnings.push("wait_at_end");
    }
    if (rule[index - 1]?.kind === "wait") {
      warnings.push("waits_in_row");
    }
    return {
      problems: validWait(action) ? [] : ["wait_range"],
      warnings,
      mergeable: canMerge(rule, index),
      call: null,
    };
  });
  return { problems, actions };
}

function clean(r: RuleCheck): boolean {
  return r.problems.length === 0 && r.actions.every((a) => a.problems.length === 0);
}

/** The checks of both rules as the API makes them, the normal rule first as its kept calls are counted. */
export function checkDraft(draft: Draft, ctx: CallContext): Checks {
  const kept = new Map(ctx.kept);
  const normal = checkRule(draft.normal, ctx, kept);
  const important = checkRule(draft.important, ctx, kept);
  return { normal, important, ok: clean(normal) && clean(important) };
}

/** A refusal of the server at a rule (index null) or at one of its actions. */
export type ServerIssue =
  | { rule: RuleName; index: null; problem: RuleProblem }
  | { rule: RuleName; index: number; problem: ActionProblem };

const RULE_POINTER = /^\/(normal|important)(?:\/(\d+)(?:\/(\w+))?)?$/;

function ruleName(text: string | undefined): RuleName | undefined {
  return RULE_NAMES.find((r) => r === text);
}

function actionProblem(field: string | undefined, code: string): ActionProblem {
  if (field === "account_link_id") {
    return code === "required" ? "account_link_choice" : "account_link_required";
  }
  if (
    field === undefined &&
    (code === "account_link_required" ||
      code === "direct_messages_disabled" ||
      code === "direct_message_not_allowed")
  ) {
    return code;
  }
  if (field === "wait_seconds") {
    return "wait_range";
  }
  if (field === "gateway_id") {
    if (code === "required") {
      return "gateway_choice";
    }
    return code === "unknown_id" ? "gateway_deleted" : "invalid";
  }
  if (field === undefined && code === "gateway_required") {
    return "gateway_required";
  }
  if (field === undefined && code === "contact_required") {
    return "contact_required";
  }
  return "invalid";
}

/**
 * The field errors of a 422 at the places the editor shows them: /normal and /important at the rule, out_of_range for
 * too many actions and required for one without a Page; /{rule}/{i}/wait_seconds, /{rule}/{i}/gateway_id, /{rule}/{i}/account_link_id
 * and /{rule}/{i} at the action. The pointers of the Organization's rules carry the prefix "/notification_rules". The
 * errors at any other pointer are returned as they are.
 */
export function issuesOf(
  errors: readonly { pointer: string; code: string }[],
  prefix = "",
): {
  issues: ServerIssue[];
  rest: { pointer: string; code: string }[];
} {
  const issues: ServerIssue[] = [];
  const rest: { pointer: string; code: string }[] = [];
  for (const e of errors) {
    const under = prefix === "" || e.pointer.startsWith(`${prefix}/`);
    const match = under ? RULE_POINTER.exec(e.pointer.slice(prefix.length)) : null;
    const rule = ruleName(match?.[1]);
    if (match === null || rule === undefined) {
      rest.push(e);
      continue;
    }
    if (match[2] === undefined) {
      const problem: RuleProblem =
        e.code === "out_of_range" ? "too_many" : e.code === "required" ? "needs_page" : "invalid";
      issues.push({ rule, index: null, problem });
      continue;
    }
    issues.push({ rule, index: Number(match[2]), problem: actionProblem(match[3], e.code) });
  }
  return { issues, rest };
}

/** The actions that happen together, minutes after the Page, and the index of the first of them in the rule. */
export interface Moment {
  minutes: number;
  first: number;
  actions: ActionDraft[];
}

/**
 * The moments of a rule: actions without a wait between them happen at once; a wait counts as written, and 0 when it
 * is not a positive number.
 */
export function momentsOf(rule: readonly ActionDraft[]): Moment[] {
  const out: Moment[] = [];
  let minutes = 0;
  let open: Moment | null = null;
  for (const [index, action] of rule.entries()) {
    if (action.kind === "wait") {
      const wait = waitMinutes(action);
      minutes += Number.isFinite(wait) && wait > 0 ? wait : 0;
      open = null;
      continue;
    }
    if (open === null) {
      open = { minutes, first: index, actions: [] };
      out.push(open);
    }
    open.actions.push(action);
  }
  return out;
}

function momentSignature(m: Moment): string {
  return m.actions
    .map((a) => signature(actionOf(a)))
    .toSorted()
    .join(",");
}

/** Whether a moment makes what the one before it made. */
export function sameMoment(a: Moment, b: Moment): boolean {
  return momentSignature(a) === momentSignature(b);
}

/**
 * A contact as the preview shows it: its first four and last two digits, the others as "*", the rest as written, so
 * that "+7 900 123 45 00" reads "+7 900 *** ** 00". A contact of fewer than seven digits is shown as it is.
 */
export function maskContact(contact: string): string {
  const digits = contact.replace(/\D/g, "").length;
  if (digits < 7) {
    return contact;
  }
  let seen = 0;
  return contact.replace(/\d/g, (d) => {
    seen += 1;
    return seen <= 4 || seen > digits - 2 ? d : "*";
  });
}
