// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A stub of the Notification rules API for the component tests: the rules of one person in the four states as
// internal/notificationrules computes them from the Organization's default rules, their confirmed contacts, and the
// Notification gateways, a call through a deleted gateway read as unavailable, the Organization's settings with its
// default rules and its "Managed by" mark as getOrganization reads them and updateOrganization changes them, 412 for an
// If-Match of another version and 422 with the field errors a test scripts; and builders of actions, contacts and
// stored states. A test sets what it cares about and reads `calls`.

import { vi } from "vitest";

import type {
  AccountLink,
  AccountLinkDirectMessagesReason,
  GatewayContact,
  NotificationRuleAction,
  NotificationRules,
  NotificationRulesUpdate,
  Organization,
  OrganizationInput,
  Weekday,
} from "../../api/gen/model";
import { bridgeConnection } from "./connections";
import { problem, reply } from "./schedules";

export const GATEWAY = bridgeConnection({
  id: "CN00000000GW01",
  name: "Example Gateway",
  roles: ["gateway"],
});
export const SECOND_GATEWAY = bridgeConnection({
  id: "CN00000000GW02",
  name: "Backup Gateway",
  roles: ["gateway"],
});

export function accountLink(
  messenger: AccountLink["messenger"] = "telegram",
  reason: AccountLinkDirectMessagesReason | null = null,
  id = "AK0000000000A1",
): AccountLink {
  const active = reason === null;
  const unreachable =
    reason === "bot_blocked" ||
    reason === "account_unavailable" ||
    reason === "direct_messages_not_accepted";
  const now = "2026-11-17T10:00:00Z";
  return {
    messenger,
    id,
    connection: { id: "CN" + id.slice(2), name: "Example " + messenger },
    external_id: "u-ivan",
    created_at: now,
    direct_messages: {
      state: active ? "available" : unreachable ? "unreachable" : "unsupported",
      reason,
      since: unreachable ? now : null,
    },
  };
}

function readLink(api: RulesApi, link: AccountLink): AccountLink {
  return api.directMessages
    ? link
    : {
        ...link,
        direct_messages: { state: "unsupported", reason: "direct_messages_disabled", since: null },
      };
}

export function directAt(link: AccountLink): NotificationRuleAction {
  const reason = link.direct_messages.reason;
  const unavailable =
    reason === "bridge_no_direct_messages" ||
    reason === "connection_deleted" ||
    reason === "direct_messages_disabled"
      ? reason
      : null;
  return {
    kind: "direct_message",
    account_link_id: link.id,
    account_link: link.connection
      ? {
          id: link.id,
          messenger: link.messenger,
          connection: { ...link.connection, type: link.messenger },
          direct_messages: link.direct_messages,
        }
      : null,
    available: unavailable === null,
    unavailable_reason: unavailable,
  };
}

export const mention: NotificationRuleAction = { kind: "mention" };
export const wait = (minutes: number): NotificationRuleAction => ({
  kind: "wait",
  wait_seconds: minutes * 60,
});

export function callAt(gateway: { id: string; name: string }): NotificationRuleAction {
  return {
    kind: "call",
    gateway_id: gateway.id,
    gateway: { id: gateway.id, name: gateway.name },
    available: true,
    unavailable_reason: null,
  };
}

export function contactAt(
  gateway: { id: string; name: string },
  contact: string,
  overrides: Partial<GatewayContact> = {},
): GatewayContact {
  return {
    id: `GC0000000${gateway.id.slice(-5)}`,
    connection: { id: gateway.id, name: gateway.name },
    contact,
    confirmed: true,
    confirmed_at: "2026-11-17T10:01:00Z",
    replaces: null,
    created_at: "2026-11-17T10:00:00Z",
    ...overrides,
  };
}

export interface RulesApi {
  /** The path of the rules, "/api/v1/me/notification-rules" or the User's. */
  path: string;
  /** The path of the contacts. */
  contactsPath: string;
  gateways: (typeof GATEWAY)[];
  /** The Connections that were Notification gateways and were deleted, which a read still names. */
  deletedGateways: { id: string; name: string }[];
  contacts: GatewayContact[];
  links: AccountLink[];
  directMessages: boolean;
  /** The Organization's rules, which the state `organization` shows and getOrganization reads. */
  organization: { normal: NotificationRuleAction[]; important: NotificationRuleAction[] };
  stored: NotificationRules;
  version: number;
  /** The status the next update answers instead of the change. */
  updateStatus?: number;
  /** The status a read of the rules answers instead of them, such as 403 for someone without users:read. */
  readStatus?: number;
  linksStatus?: number;
  waitForLinks?: Promise<void>;
  waitForRules?: Promise<void>;
  /** The status the list of Connections answers instead of the gateways. */
  connectionsStatus?: number;
  /** The field errors the next update answers with a 422 instead of the change. */
  updateErrors?: { pointer: string; code: string }[];
  /** The version of the Organization's settings, which every change of them raises. */
  organizationVersion: number;
  /** The "Managed by" mark of the Organization's settings, which an update from the web UI leaves out and keeps. */
  managedBy: string | null;
  /** The field errors the next update of the Organization answers with a 422 instead of the change. */
  organizationErrors?: { pointer: string; code: string }[];
  calls: { method: string; url: string; body: unknown; ifMatch: string | null }[];
}

export function newRulesApi(path = "/api/v1/me/notification-rules"): RulesApi {
  const api: RulesApi = {
    path,
    contactsPath: path.startsWith("/api/v1/me/")
      ? "/api/v1/me/gateway-contacts"
      : path.replace("/notification-rules", "/gateway-contacts"),
    gateways: [GATEWAY],
    deletedGateways: [],
    contacts: [],
    links: [],
    directMessages: true,
    organization: { normal: [mention], important: [mention, wait(5), mention] },
    stored: {
      state: "organization",
      gateway: null,
      normal: [],
      important: [],
      etag: '"1"',
    },
    version: 1,
    organizationVersion: 1,
    managedBy: null,
    calls: [],
  };
  return api;
}

/** The Organization's rules as getOrganization reads them: a call through a deleted gateway unavailable, no contacts. */
function markOrganization(
  api: RulesApi,
  actions: NotificationRuleAction[],
): NotificationRuleAction[] {
  return actions.map((a) => {
    if (a.kind !== "call") {
      return a;
    }
    const live = api.gateways.find((g) => g.id === a.gateway_id);
    const gone = api.deletedGateways.find((g) => g.id === a.gateway_id);
    const named = live ?? gone;
    return {
      ...a,
      gateway: named === undefined ? null : { id: named.id, name: named.name },
      available: live !== undefined,
      unavailable_reason: live === undefined ? ("gateway_deleted" as const) : null,
    };
  });
}

/** The Organization's settings as getOrganization reads them, with its default rules and its mark. */
export function organizationOf(api: RulesApi): Organization {
  const days: Weekday[] = ["monday", "tuesday", "wednesday", "thursday", "friday"];
  return {
    id: "RG0000000000AA",
    name: "Example",
    time_zone: "Europe/Berlin",
    workday_start: "09:00",
    workday_end: "18:00",
    week_start: "monday",
    working_days: days,
    working_hours: { days, start: "09:00", end: "18:00", time_zone: "Europe/Berlin" },
    buttons: { all: true },
    team_label: "team",
    severity_label: "severity",
    severity_mapping: [],
    severity_styles: [],
    critical_is_urgent: true,
    direct_messages: api.directMessages,
    instance_labels: ["pod"],
    retention: {
      stored_snapshots_days: 14,
      alert_details_days: 90,
      alert_group_summaries_days: 730,
      audit_log_days: 365,
    },
    totp_required: "nobody",
    oidc_token_grace_seconds: 604_800,
    notification_rules: {
      normal: markOrganization(api, api.organization.normal),
      important: markOrganization(api, api.organization.important),
    },
    managed_by: api.managedBy,
    outgoing_heartbeat: { url_status: { set: false }, proxy: { enabled: false } },
    etag: `"${api.organizationVersion}"`,
  };
}

/** A call through a gateway as stored, without what a read adds: the form of a request. */
export function callThrough(gateway: { id: string }): NotificationRuleAction {
  return { kind: "call", gateway_id: gateway.id };
}

/** Stores the person's rules in a state with the sequences, the Organization's by default; organization stores none. */
export function storeRules(
  api: RulesApi,
  state: NotificationRules["state"],
  rules: {
    normal: NotificationRuleAction[];
    important: NotificationRuleAction[];
  } = api.organization,
): void {
  api.stored = {
    ...api.stored,
    state,
    gateway: null,
    normal: state === "organization" ? [] : rules.normal,
    important: state === "organization" ? [] : rules.important,
  };
  api.version += 1;
}

/** The rules a person reads, from their stored state and the Organization's. */
export function reading(api: RulesApi): NotificationRules {
  const rules = api.stored;
  const org = rules.state === "organization";
  const mark = (actions: NotificationRuleAction[]) =>
    actions.map((a) => {
      if (a.kind === "direct_message") {
        const link = api.links.find((l) => l.id === a.account_link_id);
        if (link) return directAt(readLink(api, link));
        return {
          ...a,
          account_link: null,
          available: false,
          unavailable_reason: api.directMessages
            ? ("account_link_deleted" as const)
            : ("direct_messages_disabled" as const),
        };
      }
      if (a.kind !== "call") {
        return a;
      }
      const live = api.gateways.find((g) => g.id === a.gateway_id);
      if (live === undefined) {
        const gone = api.deletedGateways.find((g) => g.id === a.gateway_id);
        return {
          ...a,
          gateway: gone === undefined ? null : { id: gone.id, name: gone.name },
          available: false,
          unavailable_reason: "gateway_deleted" as const,
        };
      }
      const confirmed = api.contacts.some((c) => c.confirmed && c.connection.id === a.gateway_id);
      return {
        ...a,
        gateway: { id: live.id, name: live.name },
        available: confirmed,
        unavailable_reason: confirmed ? null : ("no_confirmed_contact" as const),
      };
    });
  return {
    ...rules,
    normal: mark(org ? api.organization.normal : rules.normal),
    important: mark(org ? api.organization.important : rules.important),
    etag: `"${api.version}"`,
  };
}

function apply(api: RulesApi, change: NotificationRulesUpdate): NotificationRules | Response {
  const stored = (action: NotificationRuleAction) => {
    if (action.kind !== "direct_message" || action.account_link_id) return action;
    const eligible = api.links.filter((link) => link.direct_messages.state !== "unsupported");
    return { ...action, account_link_id: eligible[0]?.id };
  };
  switch (change.state) {
    case "organization":
      api.stored = {
        ...api.stored,
        state: "organization",
        gateway: null,
        normal: [],
        important: [],
      };
      break;
    case "no_call":
      api.stored = {
        ...api.stored,
        state: "no_call",
        gateway: null,
        normal: api.organization.normal,
        important: api.organization.important,
      };
      break;
    case "call": {
      const gateway = api.gateways.find((g) => g.id === change.gateway_id);
      if (gateway === undefined) {
        return reply(422, problem(422, { errors: [{ pointer: "/gateway_id", code: "required" }] }));
      }
      const [first, ...rest] = api.organization.important;
      api.stored = {
        ...api.stored,
        state: "call",
        gateway: { id: gateway.id, name: gateway.name },
        normal: api.organization.normal,
        important: [callAt(gateway), ...(first === undefined ? [] : [first]), ...rest],
      };
      break;
    }
    default:
      api.stored = {
        ...api.stored,
        state: "custom",
        gateway: null,
        normal: change.normal?.map(stored) ?? [],
        important: change.important?.map(stored) ?? [],
      };
  }
  api.version += 1;
  return reading(api);
}

/** Answers the rules, their contacts and the gateways; anything else is 404. */
export function installRulesApi(api: RulesApi): void {
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const method = init?.method ?? "GET";
    const headers = new Headers(init?.headers);
    const body: NotificationRulesUpdate | undefined =
      typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    api.calls.push({ method, url, body, ifMatch: headers.get("If-Match") });
    if (url.startsWith("/api/v1/connections")) {
      const status = api.connectionsStatus;
      return Promise.resolve(
        status === undefined
          ? reply(200, { items: api.gateways, next_cursor: null })
          : reply(status, problem(status)),
      );
    }
    if (url === "/api/v1/organization" && method === "GET") {
      return Promise.resolve(reply(200, organizationOf(api)));
    }
    if (url === "/api/v1/organization" && method === "PUT") {
      if (headers.get("If-Match") !== `"${api.organizationVersion}"`) {
        return Promise.resolve(reply(412, problem(412)));
      }
      const errors = api.organizationErrors;
      if (errors !== undefined) {
        api.organizationErrors = undefined;
        return Promise.resolve(reply(422, problem(422, { errors })));
      }
      const update: Partial<OrganizationInput> =
        typeof init?.body === "string" ? JSON.parse(init.body) : {};
      api.directMessages = update.direct_messages ?? api.directMessages;
      if (update.notification_rules !== undefined) {
        api.organization = update.notification_rules;
      }
      api.organizationVersion += 1;
      return Promise.resolve(reply(200, organizationOf(api)));
    }
    if (url === api.path.replace("/notification-rules", "/account-links") && method === "GET") {
      const status = api.linksStatus;
      return Promise.resolve(api.waitForLinks).then(() =>
        status === undefined
          ? reply(200, { items: api.links.map((link) => readLink(api, link)) })
          : reply(status, problem(status)),
      );
    }
    if (url === api.contactsPath && method === "GET") {
      return Promise.resolve(reply(200, { items: api.contacts }));
    }
    if (url === api.path && method === "GET") {
      const status = api.readStatus;
      const snapshot =
        status === undefined ? reply(200, reading(api)) : reply(status, problem(status));
      return api.waitForRules ? api.waitForRules.then(() => snapshot) : Promise.resolve(snapshot);
    }
    if (url === `${api.path}/reset` && method === "POST") {
      return Promise.resolve(reply(200, apply(api, { state: "organization" })));
    }
    if (url === api.path && method === "PUT") {
      if (api.updateStatus !== undefined) {
        return Promise.resolve(reply(api.updateStatus, problem(api.updateStatus)));
      }
      if (headers.get("If-Match") !== `"${api.version}"`) {
        return Promise.resolve(reply(412, problem(412)));
      }
      const errors = api.updateErrors;
      if (errors !== undefined) {
        api.updateErrors = undefined;
        return Promise.resolve(reply(422, problem(422, { errors })));
      }
      const result = body === undefined ? reply(400, problem(400)) : apply(api, body);
      return Promise.resolve(result instanceof Response ? result : reply(200, result));
    }
    return Promise.resolve(reply(404, problem(404)));
  });
}
