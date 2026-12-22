// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Timeline in a real browser, against a stubbed API: a text for every event and system entry (the timer entries of
// C-17 among them), the actor with the Transport, the Loud or Quiet mark and the Mentions, the details, a Note with
// markup shown as text, Russian plurals, the kind filter and the order sent to the API. maintenance_started and
// maintenance_ended name their Maintenance window and every cause of a release (C-34.FR-13), an Attach and a Detach
// among them (C-37.FR-7, FR-8). The entries of Attach and Detach link the other Alert Group they name (C-37.FR-12). A
// delivery entry names its Destination and, with destinations:read, carries the Destination's full label as its
// tooltip and description.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import {
  type Connection,
  type DeliveryEventKind,
  type Destination,
  type LifecycleEvent,
  MaintenanceEndedCause,
  type MaintenanceWindowRef,
  type Permission,
  type Session,
  type TimelineAlertsEntry,
  type TimelineDeliveryEntry,
  type TimelineEntry,
  type TimelineEscalationEntry,
  type TimelineNoteEntry,
  type TimelineStatusEntry,
  type TimelineSystemEntry,
  type TimelineSystemEntrySystemEvent,
  type TimelineTimersEntry,
} from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { formatDateTime } from "../lib/time";
import { telegramConnection } from "../test/fixtures/connections";
import { assignee } from "../test/fixtures/alert-groups";
import { telegramDestination } from "../test/fixtures/destinations";
import { Timeline, actorText, entryText, kindLabel } from "./timeline";

const AT = "2026-10-07T09:00:00Z";
const ZONE = "Europe/Berlin";
const SYSTEM = { kind: "system", transport: "system", reason: "ingestion" } as const;
const ALICE = {
  kind: "user",
  id: "US0000000000AL",
  name: "Alice Smith",
  transport: "mattermost",
} as const;
const SEARCH_NOTICE = {
  id: "DS0000000000SN",
  name: "search-notice",
  type: "mattermost",
  health: { state: "healthy" },
} as const;
const BOB = { id: "US0000000000BB", name: "Bob", deactivated: false };
/** The Maintenance window of the Team payments that a maintenance_started or maintenance_ended names. */
const WINDOW: MaintenanceWindowRef = {
  id: "MW0000000000AA",
  object: { type: "team", id: "TM0000000000PA", name: "payments" },
  start: "2026-10-07T08:30:00Z",
  end: "2026-10-07T09:00:00Z",
};
const MARKUP = "<img src=x onerror=alert(1)> {{count}} $t(errors.generic)";

function status(event: LifecycleEvent, extra: Partial<TimelineStatusEntry> = {}): TimelineEntry {
  const entry: TimelineStatusEntry = {
    id: `TE${event}`,
    at: AT,
    kind: "status",
    actor: SYSTEM,
    event,
    loudness: "quiet",
    mentions: [],
    ...extra,
  };
  return entry;
}

function alerts(event: LifecycleEvent, extra: Partial<TimelineAlertsEntry> = {}): TimelineEntry {
  const entry: TimelineAlertsEntry = {
    id: `TA${event}`,
    at: AT,
    kind: "alerts",
    actor: SYSTEM,
    event,
    loudness: "quiet",
    mentions: [],
    ...extra,
  };
  return entry;
}

function timers(event: LifecycleEvent, extra: Partial<TimelineTimersEntry> = {}): TimelineEntry {
  const entry: TimelineTimersEntry = {
    id: `TT${event}`,
    at: AT,
    kind: "timers",
    actor: SYSTEM,
    event,
    loudness: "loud",
    mentions: ["owner"],
    ...extra,
  };
  return entry;
}

function system(
  systemEvent: TimelineSystemEntrySystemEvent,
  extra: Partial<TimelineSystemEntry> = {},
): TimelineEntry {
  const entry: TimelineSystemEntry = {
    id: "TS",
    at: AT,
    kind: "system",
    actor: SYSTEM,
    system_event: systemEvent,
    ...extra,
  };
  return entry;
}

function delivery(event: DeliveryEventKind): TimelineEntry {
  const entry: TimelineDeliveryEntry = {
    id: "DE",
    at: AT,
    kind: "delivery",
    actor: SYSTEM,
    delivery_event: event,
    destination: { id: "DS0000000000OP", name: "ops" },
    loudness: "quiet",
    mentions: [],
  };
  return entry;
}

/** A "Mention not delivered" in the bridge with the undelivered Mention. */
function mentionNotDelivered(
  id: string,
  mention: TimelineDeliveryEntry["mention"],
): TimelineDeliveryEntry {
  return {
    id,
    at: AT,
    kind: "delivery",
    actor: SYSTEM,
    delivery_event: "mention_not_delivered",
    destination: { id: "DS0000000000OP", name: "bridge" },
    loudness: "quiet",
    mentions: [],
    mention,
  };
}

const PETR = { id: "SR0000000PETR", name: "Petr", login: "petr", deactivated: false };
const IVAN = { id: "SR0000000IVAN", name: "Ivan", login: "ivan", deactivated: false };
const GATEWAY = { id: "CN0000000000GW", name: "Example Gateway" };
const PAYMENTS_CHAIN = { id: "EC0000000PAYM1", name: "payments", owning_team: null };

/** An entry of the kind "Escalation chains" of the event, with the fields a test names. */
function escalation(
  event: LifecycleEvent,
  extra: Partial<TimelineEscalationEntry> = {},
): TimelineEscalationEntry {
  return {
    id: `TE${event}`,
    at: AT,
    kind: "escalation",
    actor: SYSTEM,
    event,
    loudness: "quiet",
    mentions: [],
    paged_users: [],
    ...extra,
  };
}

function noteEntry(body: string): TimelineEntry {
  const entry: TimelineNoteEntry = {
    id: "NE1",
    at: AT,
    kind: "notes",
    actor: ALICE,
    event: "note_added",
    loudness: "quiet",
    mentions: [],
    note: {
      id: "NE1",
      body,
      author: { kind: "user", ...BOB },
      transport: "mattermost",
      created_at: AT,
    },
  };
  return entry;
}

const dateTime = (iso: string) => formatDateTime(iso, ZONE, "en");
const text = (entry: TimelineEntry) => entryText(i18n.t, entry, dateTime, i18n.language);

/** The alerts_added of n new Alerts that removed the acknowledgement where the Route says so (C-36.FR-6). */
const removal = (n: number) =>
  alerts("alerts_added", {
    fingerprints: Array.from({ length: n }, (_, i) => `f${i}`),
    from_status: "acknowledged",
    to_status: "firing",
    reason: "New Alerts arrived",
    reason_code: "new_alerts",
  });

let entries: TimelineEntry[] = [];
let requests: URL[] = [];
// The Destinations and Connections lists the labels of delivery entries come from.
let lists: { destinations: Destination[]; connections: Connection[] } = {
  destinations: [],
  connections: [],
};

beforeEach(async () => {
  entries = [];
  requests = [];
  lists = { destinations: [], connections: [] };
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    requests.push(url);
    if (url.pathname === "/api/v1/destinations" || url.pathname === "/api/v1/connections") {
      const items =
        url.pathname === "/api/v1/destinations" ? lists.destinations : lists.connections;
      return Promise.resolve(
        new Response(JSON.stringify({ items, next_cursor: null }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      );
    }
    const kinds = url.searchParams.getAll("kind");
    const items = entries.filter((e) => kinds.length === 0 || kinds.includes(e.kind));
    return Promise.resolve(
      new Response(JSON.stringify({ items, next_cursor: null }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
  });
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("entryText", () => {
  test("has a text for every lifecycle event of each kind", () => {
    const cases: [TimelineEntry, string][] = [
      [status("created"), "Alert Group created"],
      [status("urgency_raised"), "Became Urgent"],
      [status("reopened"), "Reopened"],
      [status("snooze_ended"), "Snooze ended while alerts still fire"],
      [
        status("resolved", { reason: "resolved", reason_code: "resolved" }),
        "Resolved: Resolved by Alertmanager",
      ],
      [status("resolved", { reason: "gone", reason_code: "gone" }), "Resolved: Gone"],
      [status("resolved"), "Resolved"],
      [status("acknowledged"), "Acknowledged"],
      [status("takeover", { previous_owner: BOB }), "Taken over from Bob"],
      [
        status("unacknowledged", { reason: "owner_disabled", reason_code: "owner_disabled" }),
        "Unacknowledged: the owner was disabled",
      ],
      [
        status("unacknowledged", { reason: "A reason without a code", reason_code: null }),
        "Unacknowledged: A reason without a code",
      ],
      [status("unresolved"), "Unresolved"],
      [status("snoozed", { snooze_until: AT }), `Snoozed until ${dateTime(AT)}`],
      [status("snoozed", { snooze_until: null }), "Snoozed with no end"],
      [status("unsnoozed"), "Unsnoozed"],
      [status("auto_unacknowledged"), "Unacknowledged automatically"],
      [
        status("auto_unacknowledged", {
          reason: "No answer to the last two Reminders",
          reason_code: "reminders_unanswered",
        }),
        "Unacknowledged automatically: No answer to the last two Reminders",
      ],
      [alerts("alerts_added", { fingerprints: ["a"] }), "1 alert added"],
      [alerts("alerts_added", { fingerprints: ["a", "b"] }), "2 alerts added"],
      [
        alerts("alerts_added", {
          fingerprints: ["a"],
          from_status: "acknowledged",
          to_status: "firing",
          previous_owner: BOB,
          reason: "New Alerts arrived",
          reason_code: "new_alerts",
        }),
        "1 alert added, the acknowledgement removed: New Alerts arrived",
      ],
      [alerts("alert_replaced", { replaced_label: "pod" }), "Alert replaced"],
      [alerts("alert_resolved", { fingerprints: ["a"] }), "1 alert resolved"],
      [
        alerts("alert_continued", { fingerprints: ["a"] }),
        "1 alert continued with a new start time",
      ],
      [alerts("annotations_changed"), "Annotations changed"],
      [alerts("severity_raised"), "Severity raised"],
      [
        alerts("severity_raised", { reason: "x", reason_code: "minimum_severity" }),
        "Severity raised: Minimum severity of the Route",
      ],
      [
        status("urgency_raised", { reason: "x", reason_code: "minimum_severity" }),
        "Became Urgent: Minimum severity of the Route",
      ],
      [
        alerts("team_joined", {
          team: { id: "TM0000000000PA", name: "payments", slug: "payments", deleted: false },
          team_rule: "label",
          team_matcher: null,
        }),
        "payments joined — by the Team label",
      ],
      [
        alerts("team_joined", {
          team: { id: "TM0000000000SE", name: "search", slug: "search", deleted: false },
          team_rule: "matcher",
          team_matcher: 'namespace=~"checkout|billing"',
        }),
        'search joined — by the matcher namespace=~"checkout|billing"',
      ],
      [
        alerts("team_joined", {
          team: { id: "TM0000000000GO", name: "legacy", slug: "legacy", deleted: true },
          team_rule: "label",
        }),
        "legacy (deleted) joined — by the Team label",
      ],
      [timers("ack_timeout", { notice_number: 2 }), "Ack timeout notice 2 of 3"],
      [timers("unclaimed"), "Unclaimed"],
      [timers("reminder", { notice_number: 1 }), "Reminder 1"],
      [timers("reminder_answered"), "Still on it"],
      [timers("notices_missed", { missed_count: 1 }), "1 notice missed"],
      [timers("notices_missed", { missed_count: 3 }), "3 notices missed"],
    ];
    for (const [entry, expected] of cases) {
      expect(text(entry), entry.kind).toBe(expected);
    }
  });

  test("reads the same direct Page outcome on both events and distinguishes a stop from pending", async () => {
    const direct = {
      page_kind: "direct_message",
      paged_users: [PETR],
      direct_connection: { id: "CN0000000000TG", type: "telegram" as const, name: "Example bot" },
    } satisfies Partial<TimelineEscalationEntry>;
    const failed = { ...direct, outcome: "not_delivered", reason: "bot_blocked" } as const;
    for (const event of ["paged", "page_not_delivered"] as const) {
      expect(text(escalation(event, failed))).toBe(
        "Direct message to Petr in Telegram: not delivered: the bot is blocked in Telegram",
      );
    }
    expect(text(escalation("paged", { ...direct, outcome: "not_delivered" }))).toBe(
      "Direct message to Petr in Telegram: not made",
    );
    expect(text(escalation("paged", { ...direct, outcome: "pending" }))).toBe(
      "Direct message to Petr in Telegram: pending",
    );
    expect(text(escalation("paged", { ...direct, outcome: "delivered" }))).toBe(
      "Direct message to Petr in Telegram: delivered",
    );
    expect(
      text(
        escalation("escalation_step_skipped", { step: 2, skip_reason: "direct_messages_disabled" }),
      ),
    ).toBe("Direct message skipped: direct messages are turned off");
    await i18n.changeLanguage("ru");
    expect(text(escalation("page_not_delivered", failed))).toBe(
      "Личное сообщение Petr в Telegram: не доставлено: бот заблокирован в Telegram",
    );
  });

  test("a skipped direct message names the person and leaves the step's other Pages intact", async () => {
    const step = { step: 1, chain: PAYMENTS_CHAIN, paged_users: [PETR] };
    const skipped = escalation("escalation_step_skipped", {
      ...step,
      skip_reason: "account_link_deleted",
    });
    const delivered = escalation("paged", {
      ...step,
      page_kind: "direct_message",
      direct_connection: { id: "CN0000000000TG", type: "telegram", name: "Example Telegram" },
      outcome: "delivered",
    });
    expect(text(skipped)).toBe(
      "Step 1 · payments: Direct message to Petr skipped: the account link was deleted",
    );
    expect(text(delivered)).toBe(
      "Step 1 · payments: Direct message to Petr in Telegram: delivered",
    );
    expect(
      text(escalation("escalation_step_skipped", { ...step, skip_reason: "connection_deleted" })),
    ).toBe("Step 1 · payments: Direct message to Petr skipped: the Connection was deleted");
    expect(
      text(
        escalation("escalation_step_skipped", { ...step, skip_reason: "direct_messages_disabled" }),
      ),
    ).toBe("Step 1 · payments: Direct message to Petr skipped: direct messages are turned off");
    await i18n.changeLanguage("ru");
    expect(text(skipped)).toBe(
      "Шаг 1 · payments: Личное сообщение Petr пропущено: привязка аккаунта удалена",
    );
    expect(text(delivered)).toBe("Шаг 1 · payments: Личное сообщение Petr в Telegram: доставлено");
  });

  test("says each Page of a chain with its step, its people and how they were Paged, in English and Russian", async () => {
    const petr = escalation("paged", {
      chain: PAYMENTS_CHAIN,
      chain_name: "payments",
      step: 1,
      paged_users: [PETR],
      importance: "normal",
    });
    expect(text(petr)).toBe("Step 1 · payments: Paged @petr, normal");
    expect(
      text(escalation("paged", { ...petr, paged_users: [PETR, IVAN], importance: "important" })),
    ).toBe("Step 1 · payments: Paged @petr, @ivan, important");
    expect(
      text(
        escalation("paged", {
          chain: PAYMENTS_CHAIN,
          chain_name: "payments",
          step: 6,
          team: { id: "TM0000000000PA", name: "payments", slug: "payments", deleted: false },
        }),
      ),
    ).toBe("Step 6 · payments: Paged the whole Team payments");
    expect(
      text(
        escalation("paged", {
          chain: PAYMENTS_CHAIN,
          chain_name: "payments",
          step: 6,
          everyone: "here",
        }),
      ),
    ).toBe("Step 6 · payments: Paged everyone in the chat (@here)");
    // A chain deleted since still has the name it had.
    expect(text(escalation("paged", { ...petr, chain: null }))).toBe(
      "Step 1 · payments: Paged @petr, normal",
    );
    await i18n.changeLanguage("ru");
    expect(text(petr)).toBe("Шаг 1 · payments: Позвала @petr, обычно");
    expect(kindLabel(i18n.t, "escalation")).toBe("Цепочки эскалации");
  });

  test("says a call through a Notification gateway with the gateway's name, and a call that was not delivered with its reason", async () => {
    const call = escalation("paged", {
      chain: PAYMENTS_CHAIN,
      chain_name: "payments",
      step: 2,
      paged_users: [PETR],
      gateway: GATEWAY,
    });
    expect(text(call)).toBe("Step 2 · payments: Call through Example Gateway: @petr");
    const refused = escalation("page_not_delivered", {
      chain: PAYMENTS_CHAIN,
      chain_name: "payments",
      step: 2,
      paged_users: [PETR],
      gateway: GATEWAY,
      reason: "call_refused",
    });
    expect(text(refused)).toBe("Step 2 · payments: Call not delivered: the gateway refused it");
    expect(kindLabel(i18n.t, "escalation")).toBe("Escalation chains");
    await i18n.changeLanguage("ru");
    expect(text(call)).toBe("Шаг 2 · payments: Звонок через Example Gateway: @petr");
    expect(text(refused)).toBe("Шаг 2 · payments: Звонок не доставлен: шлюз отказал");
  });

  test("says a Page that was not delivered with its reason, naming the messengers its Page wrote in", async () => {
    const undelivered = escalation("page_not_delivered", {
      chain: PAYMENTS_CHAIN,
      chain_name: "payments",
      step: 1,
      paged_users: [PETR],
      reason: "no_account_link",
    });
    expect(text(undelivered)).toBe(
      "Step 1 · payments: Page not delivered: @petr has no linked account",
    );
    const mattermost = escalation("page_not_delivered", {
      ...undelivered,
      destination_types: ["mattermost"],
    });
    expect(text(mattermost)).toBe(
      "Step 1 · payments: Page not delivered: @petr has no linked Mattermost account",
    );
    const mixed = escalation("page_not_delivered", {
      ...undelivered,
      destination_types: ["mattermost", "telegram"],
    });
    expect(text(mixed)).toBe(
      "Step 1 · payments: Page not delivered: @petr has no linked Mattermost or Telegram account",
    );
    expect(
      text(escalation("page_not_delivered", { ...undelivered, reason: "no_root_message" })),
    ).toBe("Step 1 · payments: Page not delivered: no Root message in the chain's Destinations");
    await i18n.changeLanguage("ru");
    expect(text(mattermost)).toBe(
      "Шаг 1 · payments: Призыв не доставлен: у @petr нет привязки к Mattermost",
    );
    expect(text(mixed)).toBe(
      "Шаг 1 · payments: Призыв не доставлен: у @petr нет привязки к Mattermost или Telegram",
    );
  });

  test("says a step that was skipped with its reason, the condition its run's copy of the step had", async () => {
    const skipped = escalation("escalation_step_skipped", {
      chain: PAYMENTS_CHAIN,
      chain_name: "payments",
      step: 3,
      skip_reason: "severity",
    });
    expect(text(skipped)).toBe("Step 3 skipped: its Severity condition was not met");
    const critical = escalation("escalation_step_skipped", {
      ...skipped,
      severity_condition: "critical",
      working_hours_only: false,
    });
    expect(text(critical)).toBe("Step 3 skipped: only for critical");
    expect(
      text(
        escalation("escalation_step_skipped", { ...skipped, skip_reason: "outside_working_hours" }),
      ),
    ).toBe("Step 3 skipped: outside the working hours");
    expect(
      text(escalation("escalation_step_skipped", { ...skipped, skip_reason: "schedule_gap" })),
    ).toBe("Step 3 skipped: the Schedule has a gap");
    await i18n.changeLanguage("ru");
    expect(text(critical)).toBe("Шаг 3 пропущен: только для critical");
  });

  test("says a skipped step without a number when the entry has none", async () => {
    const unnumbered = escalation("escalation_step_skipped", {
      chain: PAYMENTS_CHAIN,
      chain_name: "payments",
      step: null,
      skip_reason: "schedule_gap",
    });
    expect(text(unnumbered)).toBe("A step skipped: the Schedule has a gap");
    expect(text(escalation("escalation_step_skipped", { ...unnumbered, skip_reason: null }))).toBe(
      "A step skipped",
    );
    await i18n.changeLanguage("ru");
    expect(text(escalation("escalation_step_skipped", { ...unnumbered, skip_reason: null }))).toBe(
      "Шаг пропущен",
    );
  });

  test("says the Assignees' changes and a step that sent to an outgoing webhook", async () => {
    const changed = escalation("assignees_changed", {
      assignees: [assignee("ivan", "devops"), assignee("petr", "payments")],
    });
    expect(text(changed)).toBe("Assignees: @ivan (devops), @petr (payments)");
    expect(text(escalation("assignees_changed", { assignees: [] }))).toBe("No Assignees any more");
    expect(
      text(
        escalation("escalation_webhook", {
          chain: PAYMENTS_CHAIN,
          chain_name: "payments",
          step: 4,
          destination: {
            id: "DS0000000000WH",
            name: "ops-hook",
            type: "webhook",
            health: { state: "healthy" },
          },
        }),
      ),
    ).toBe("Step 4 · payments: Sent to the outgoing webhook ops-hook");
    await i18n.changeLanguage("ru");
    expect(text(changed)).toBe("Назначенные: @ivan (devops), @petr (payments)");
    expect(text(escalation("assignees_changed", { assignees: [] }))).toBe("Назначенных больше нет");
  });

  test("has a text for system entries and delivery events", () => {
    const from = "2026-10-07T08:00:00Z";
    const to = "2026-10-07T08:10:00Z";
    expect(text(system("muster_unavailable", { period_from: from, period_to: to }))).toBe(
      `Muster was unavailable from ${dateTime(from)} to ${dateTime(to)}`,
    );
    expect(text(system("moved_to_default_route", { event: "moved_to_default_route" }))).toBe(
      "Moved to the Default route",
    );
    expect(text(system("fallback_template_used"))).toBe("Messages used the fallback template");
    expect(
      text(
        system("fallback_template_used", {
          detail: 'line template failed: map has no entry for key "pod"',
        }),
      ),
    ).toBe('Fallback template used: Alert line failed — map has no entry for key "pod"');
    expect(
      text(
        system("fallback_template_used", {
          detail: "root_message template failed: line 4, column 7: <b>x</b>",
        }),
      ),
    ).toBe("Fallback template used: Root message failed — line 4, column 7: <b>x</b>");
    expect(text(system("template_value_missing"))).toBe("A template value was missing");
    expect(
      text(system("unknown_team_value", { event: "unknown_team_value", team_value: "Payments" })),
    ).toBe("No Team has the value Payments of the Team label");
    expect(
      text(
        system("destination_joined", {
          destination: SEARCH_NOTICE,
        }),
      ),
    ).toBe("Joined search-notice");
    expect(text(delivery("publication"))).toBe("Published in ops");
    expect(text(delivery("not_delivered"))).toBe("Not delivered to ops");
    expect(text(delivery("final_edit"))).toBe("No longer updated in ops");
    expect(text(delivery("republished_past_edit_window"))).toBe(
      "Published again in ops: past the edit window",
    );
  });

  test("says that a Maintenance window kept the Alert Group back, and why it stopped for every cause, in English and Russian", async () => {
    const ended = (cause: MaintenanceEndedCause | null, extra: Partial<TimelineSystemEntry> = {}) =>
      text(system("maintenance_ended", { event: "maintenance_ended", cause, ...extra }));
    const started = system("maintenance_started", {
      event: "maintenance_started",
      maintenance_window: WINDOW,
      cause: null,
    });
    const team = { id: "TM0000000000AN", name: "analytics", slug: "analytics", deleted: false };
    expect(text(started)).toBe("Kept back by a Maintenance window");
    const english: [MaintenanceEndedCause, string][] = [
      ["window_ended", "No longer kept back: the Maintenance window ended"],
      ["window_closed", "No longer kept back: the Maintenance window was closed early"],
      [
        "window_changed",
        "No longer kept back: the Maintenance window now lets Urgent Alert Groups through",
      ],
      [
        "window_deleted",
        "No longer kept back: the Maintenance window was closed with its deleted object",
      ],
      [
        "urgent",
        "No longer kept back: it became Urgent, and every window that kept it back lets Urgent Alert Groups through",
      ],
      ["team_joined", "No longer kept back: analytics joined, which is in no Maintenance window"],
      [
        "integration_joined",
        "No longer kept back: an Alert joined from an Integration that is in no Maintenance window",
      ],
      ["moved", "No longer kept back: it moved to another Route"],
      [
        "attached",
        "No longer kept back: it was attached to a main Alert Group that no Maintenance window keeps back",
      ],
      [
        "detached",
        "No longer kept back: it was detached, and no Maintenance window of its own keeps it back",
      ],
    ];
    // Every cause of the API has its text.
    expect(english.map(([c]) => c)).toEqual(
      Object.values(MaintenanceEndedCause).filter((c) => c !== null),
    );
    for (const [cause, words] of english) {
      expect(ended(cause, cause === "team_joined" ? { team } : {})).toBe(words);
    }
    expect(ended("team_joined", { team: null })).toBe(
      "No longer kept back: a Team that is in no Maintenance window joined",
    );
    expect(ended(null)).toBe("No longer kept back by a Maintenance window");
    // A cause of a later version of the server shows as it is.
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- a value the generated type does not have yet
    expect(ended("merged" as string as MaintenanceEndedCause)).toBe("No longer kept back: merged");

    await i18n.changeLanguage("ru");
    expect(text(started)).toBe("Удержана окном обслуживания");
    const russian: [MaintenanceEndedCause, string][] = [
      ["window_ended", "Больше не удерживается: окно обслуживания закончилось"],
      ["window_closed", "Больше не удерживается: окно обслуживания закрыто досрочно"],
      [
        "window_changed",
        "Больше не удерживается: окно обслуживания теперь пропускает срочные группы алертов",
      ],
      [
        "window_deleted",
        "Больше не удерживается: окно обслуживания закрыто вместе с удалённым объектом",
      ],
      [
        "urgent",
        "Больше не удерживается: группа стала срочной, а все окна, которые её удерживали, пропускают срочные группы алертов",
      ],
      [
        "team_joined",
        "Больше не удерживается: добавлена команда analytics, которая не в окне обслуживания",
      ],
      [
        "integration_joined",
        "Больше не удерживается: пришёл алерт интеграции, которая не в окне обслуживания",
      ],
      ["moved", "Больше не удерживается: группа перенесена в другой маршрут"],
      [
        "attached",
        "Больше не удерживается: группа присоединена к основной, которую не удерживает ни одно окно обслуживания",
      ],
      [
        "detached",
        "Больше не удерживается: группа отсоединена, и её не удерживает ни одно её окно обслуживания",
      ],
    ];
    expect(russian.map(([c]) => c)).toEqual(english.map(([c]) => c));
    for (const [cause, words] of russian) {
      expect(ended(cause, cause === "team_joined" ? { team } : {})).toBe(words);
    }
    expect(ended("team_joined", { team: null })).toBe(
      "Больше не удерживается: добавлена команда, которая не в окне обслуживания",
    );
    expect(ended(null)).toBe("Больше не удерживается окном обслуживания");
  });

  test("says that an Alert Group was attached, took its main Alert Group's status and was detached, in English and Russian", async () => {
    const main = { id: "AG000000001287", number: 1287, title: "PostgresPrimaryDown" };
    const attached = { id: "AG000000001288", number: 1288, title: "CheckoutLatencyHigh" };
    const cases: [TimelineEntry, string, string][] = [
      [status("attached", { main_alert_group: main }), "Attached to #1287", "Присоединена к #1287"],
      [
        status("attached", { main_alert_group: null }),
        "Attached to a main Alert Group",
        "Присоединена к основной группе алертов",
      ],
      [
        status("status_followed", { main_alert_group: main, to_status: "acknowledged" }),
        "Took the status of #1287: Acknowledged",
        "Приняла статус #1287: Подтверждена",
      ],
      [
        status("status_followed", {
          main_alert_group: main,
          to_status: "firing",
          reason_code: "snooze_ended",
          reason: "Snooze ended",
        }),
        "Took the status of #1287: Firing (Snooze ended while alerts still fire)",
        "Приняла статус #1287: Горит (Откладывание закончилось, а алерты ещё горят)",
      ],
      [
        status("status_followed", {
          main_alert_group: main,
          to_status: "firing",
          reason_code: "urgency_raised",
        }),
        "Took the status of #1287: Firing (Became Urgent)",
        "Приняла статус #1287: Горит (Стала срочной)",
      ],
      [
        status("status_followed", { to_status: "firing", reason_code: "new_alerts" }),
        "Took the status of its main Alert Group: Firing (New Alerts arrived)",
        "Приняла статус основной группы алертов: Горит (Пришли новые алерты)",
      ],
      [
        status("status_followed", { to_status: "snoozed" }),
        "Took the status of its main Alert Group: Snoozed",
        "Приняла статус основной группы алертов: Отложена",
      ],
      [
        status("detached", { main_alert_group: main }),
        "Detached from #1287",
        "Отсоединена от #1287",
      ],
      [
        status("detached"),
        "Detached from its main Alert Group",
        "Отсоединена от основной группы алертов",
      ],
      // The person whose Command on the main Alert Group it followed (C-37.FR-5), a deleted one marked.
      [
        status("status_followed", {
          main_alert_group: main,
          to_status: "acknowledged",
          caused_by: { kind: "user", id: "SR0000000IVAN", name: "Ivan Petrov", deactivated: false },
        }),
        "Took the status of #1287: Acknowledged · by Ivan Petrov",
        "Приняла статус #1287: Подтверждена · по команде Ivan Petrov",
      ],
      [
        status("status_followed", {
          to_status: "resolved",
          caused_by: { kind: "user", id: "SR0000000IVAN", name: "Ivan Petrov", deactivated: true },
        }),
        "Took the status of its main Alert Group: Resolved · by Ivan Petrov (deactivated)",
        "Приняла статус основной группы алертов: Закрыта · по команде Ivan Petrov (деактивирован)",
      ],
      // Detached by the system when its main Alert Group resolved by itself (C-37.FR-6), as the Thread reply says.
      [
        status("detached", { main_alert_group: main, reason: "#1287 resolved by itself" }),
        "Detached from #1287: #1287 resolved by itself",
        "Отсоединена от #1287: #1287 закрылась сама",
      ],
      [
        status("detached", { main_alert_group: null, reason: "#1287 resolved by itself" }),
        "Detached from its main Alert Group, which resolved by itself",
        "Отсоединена от основной группы алертов, которая закрылась сама",
      ],
      // Detached by a person: no reason.
      [
        status("detached", { main_alert_group: main, actor: ALICE }),
        "Detached from #1287",
        "Отсоединена от #1287",
      ],
      [
        system("alert_group_attached", {
          event: "alert_group_attached",
          attached_alert_group: attached,
        }),
        "#1288 was attached to this Alert Group",
        "К этой группе алертов присоединена #1288",
      ],
      [
        system("alert_group_attached", {
          event: "alert_group_attached",
          attached_alert_group: null,
        }),
        "An Alert Group was attached to this one",
        "К этой группе алертов присоединена другая",
      ],
      [
        system("alert_group_detached", {
          event: "alert_group_detached",
          attached_alert_group: attached,
        }),
        "#1288 was detached from this Alert Group",
        "От этой группы алертов отсоединена #1288",
      ],
      [
        system("alert_group_detached", { event: "alert_group_detached" }),
        "An Alert Group was detached from this one",
        "От этой группы алертов отсоединена другая",
      ],
    ];
    for (const [entry, english] of cases) {
      expect(text(entry)).toBe(english);
    }
    await i18n.changeLanguage("ru");
    for (const [entry, , russian] of cases) {
      expect(text(entry)).toBe(russian);
    }
  });

  test("names a Mention not delivered, in English and Russian", async () => {
    expect(text(delivery("mention_not_delivered"))).toBe("Mention not delivered in ops");
    await i18n.changeLanguage("ru");
    expect(text(delivery("mention_not_delivered"))).toBe("Упоминание не доставлено в ops");
  });

  test("has the Team texts in Russian", async () => {
    await i18n.changeLanguage("ru");
    expect(
      text(
        alerts("team_joined", {
          team: { id: "TM0000000000PA", name: "payments", slug: "payments", deleted: false },
          team_rule: "matcher",
          team_matcher: 'pod=~"api-.*"',
        }),
      ),
    ).toBe('payments добавлена — по матчеру pod=~"api-.*"');
    expect(text(system("unknown_team_value", { team_value: "Payments" }))).toBe(
      "Нет команды со значением Payments метки команды",
    );
    expect(
      text(
        system("destination_joined", {
          destination: SEARCH_NOTICE,
        }),
      ),
    ).toBe("Группа пришла в search-notice");
  });

  test("names the actor with the Transport, and Muster for the system", () => {
    expect(actorText(i18n.t, SYSTEM)).toBe("Muster");
    expect(actorText(i18n.t, ALICE)).toBe("Alice Smith via Mattermost");
    expect(actorText(i18n.t, { ...ALICE, transport: "api", token_name: "ci" })).toBe(
      "Alice Smith via the API, token ci",
    );
  });

  test("names the Transport slack Slack, in English and Russian", async () => {
    expect(actorText(i18n.t, { ...ALICE, transport: "slack" })).toBe("Alice Smith via Slack");
    await i18n.changeLanguage("ru");
    expect(actorText(i18n.t, { ...ALICE, transport: "slack" })).toBe("Alice Smith через Slack");
  });

  test("names the Transport bridge Bridge, and Мост in Russian", async () => {
    expect(actorText(i18n.t, { ...ALICE, transport: "bridge" })).toBe("Alice Smith via Bridge");
    await i18n.changeLanguage("ru");
    expect(actorText(i18n.t, { ...ALICE, transport: "bridge" })).toBe("Alice Smith через Мост");
    expect(text(delivery("republished_past_edit_window"))).toBe(
      "Опубликована заново в ops: окно правки истекло",
    );
  });

  test("names the gateway of a call, and a Notification gateway without one, in English and Russian", async () => {
    expect(actorText(i18n.t, { ...ALICE, transport: "gateway" }, "Example Gateway")).toBe(
      "Alice Smith from a call through Example Gateway",
    );
    expect(actorText(i18n.t, { ...ALICE, transport: "gateway" }, null)).toBe(
      "Alice Smith from a call through a Notification gateway",
    );
    await i18n.changeLanguage("ru");
    expect(actorText(i18n.t, { ...ALICE, transport: "gateway" }, "Example Gateway")).toBe(
      "Alice Smith из звонка через Example Gateway",
    );
    expect(actorText(i18n.t, { ...ALICE, transport: "gateway" })).toBe(
      "Alice Smith из звонка через шлюз оповещений",
    );
  });

  test("names the reason minimum_severity in Russian", async () => {
    await i18n.changeLanguage("ru");
    expect(text(status("urgency_raised", { reason: "x", reason_code: "minimum_severity" }))).toBe(
      "Стала срочной: Минимальная важность маршрута",
    );
    expect(text(alerts("severity_raised", { reason: "x", reason_code: "minimum_severity" }))).toBe(
      "Важность повысилась: Минимальная важность маршрута",
    );
  });

  test("names the reason new_alerts of the removal of an acknowledgement in Russian", async () => {
    await i18n.changeLanguage("ru");
    expect(text(removal(1))).toBe("Добавлен 1 алерт, подтверждение снято: Пришли новые алерты");
    expect(text(removal(3))).toBe("Добавлены 3 алерта, подтверждение снято: Пришли новые алерты");
  });

  test("uses the Russian plural forms", async () => {
    await i18n.changeLanguage("ru");
    const added = (n: number) =>
      text(alerts("alerts_added", { fingerprints: Array.from({ length: n }, (_, i) => `f${i}`) }));
    expect(added(1)).toBe("Добавлен 1 алерт");
    expect(added(3)).toBe("Добавлены 3 алерта");
    expect(added(5)).toBe("Добавлено 5 алертов");
    expect(added(21)).toBe("Добавлен 21 алерт");
    expect(text(status("reopened"))).toBe("Переоткрыта");
    const missed = (n: number) => text(timers("notices_missed", { missed_count: n }));
    expect(missed(1)).toBe("Пропущено 1 уведомление");
    expect(missed(3)).toBe("Пропущено 3 уведомления");
    expect(missed(5)).toBe("Пропущено 5 уведомлений");
    expect(missed(21)).toBe("Пропущено 21 уведомление");
    expect(text(timers("ack_timeout", { notice_number: 3 }))).toBe(
      "Уведомление о тайм-ауте подтверждения 3 из 3",
    );
    expect(text(timers("reminder_answered"))).toBe("Ещё работаю");
    // Translated by its code, whatever the text of the reason says.
    expect(
      text(
        status("auto_unacknowledged", {
          reason: "Any English text",
          reason_code: "reminders_unanswered",
        }),
      ),
    ).toBe("Подтверждение снято автоматически: нет ответа на два последних напоминания");
    expect(
      text(status("unacknowledged", { reason: "owner_deleted", reason_code: "owner_deleted" })),
    ).toBe("Подтверждение снято: владелец удалён");
    expect(
      text(
        system("fallback_template_used", {
          detail: "ack_timeout_notice template failed: boom",
        }),
      ),
    ).toBe(
      "Использован запасной шаблон: ошибка в шаблоне «Уведомление о тайм-ауте подтверждения» — boom",
    );
  });
});

async function renderTimeline(permissions: Permission[] = []) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const read: SessionRead =
    permissions.length === 0
      ? { session: null, ended: false }
      : {
          session: {
            state: "active",
            // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the Timeline reads only the Permissions
            user: { id: "US0000000000ME", name: "Me" } as Session["user"],
            csrf_token: "csrf",
            expires_at: "2026-10-07T19:00:00Z",
            idle_expires_at: "2026-10-07T19:00:00Z",
            docs_version: "latest",
            method: "local",
            permissions,
          },
          ended: false,
        };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  // A router, for the links of the entries of Attach and Detach to the Alert Group they name.
  const rootRoute = createRootRoute({
    component: () => <Timeline alertGroupId="AG0000000000AA" />,
  });
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const item = (testText: string) => page.getByTestId("timeline-entry").filter({ hasText: testText });

describe("Timeline", () => {
  test("shows each entry with its actor, loudness, Mentions and details", async () => {
    entries = [
      status("reopened", { loudness: "loud", mentions: ["reopen"], fingerprints: ["f1"] }),
      alerts("alert_replaced", { replaced_label: "pod", fingerprints: ["f2"] }),
      noteEntry(MARKUP),
    ];
    const alerted = vi.spyOn(window, "alert").mockImplementation(() => {});
    await renderTimeline();

    const reopened = item("Reopened");
    await expect.element(reopened.getByTestId("timeline-actor")).toHaveTextContent("Muster");
    await expect.element(reopened.getByTestId("timeline-loud")).toHaveTextContent("Loud");
    await expect
      .element(reopened.getByTestId("timeline-mentions"))
      .toHaveTextContent("Mentions: reopen");
    await expect.element(reopened.getByText("1 fingerprint")).toBeVisible();

    const replaced = item("Alert replaced");
    await expect.element(replaced.getByTestId("replaced-label")).toHaveTextContent("pod");
    expect(replaced.getByTestId("timeline-loud").elements()).toHaveLength(0);
    expect(replaced.getByTestId("timeline-mentions").elements()).toHaveLength(0);

    const note = item("Note");
    await expect
      .element(note.getByTestId("timeline-actor"))
      .toHaveTextContent("Alice Smith via Mattermost");
    await expect.element(note.getByTestId("note-body")).toHaveTextContent(MARKUP);
    expect(document.querySelector("[data-testid=timeline] img")).toBeNull();
    expect(alerted).not.toHaveBeenCalled();
    expect(requests[0]?.searchParams.get("order")).toBe("desc");
  });

  test("shows the person, the entry, the event and the reason of a Mention not delivered, in English and Russian", async () => {
    const undelivered: TimelineDeliveryEntry = {
      id: "DE",
      at: AT,
      kind: "delivery",
      actor: SYSTEM,
      delivery_event: "mention_not_delivered",
      destination: { id: "DS0000000000OP", name: "ops" },
      loudness: "quiet",
      mentions: [],
      mention: {
        user: { id: "US0000000000PE", name: "Bob Jones", login: "bob", deactivated: false },
        entry: { position: 0, target: { kind: "on_call_of_teams_from_label" } },
        event: "new_alert_group",
        reason: "no_account_link",
      },
    };
    entries = [undelivered];
    await renderTimeline();
    const row = page.getByTestId("timeline-entry");
    await expect.element(row.getByTestId("mention-person")).toHaveTextContent("@bob");
    await expect
      .element(row.getByTestId("mention-entry"))
      .toHaveTextContent("On-call of the Team from the label");
    await expect.element(row.getByTestId("mention-event")).toHaveTextContent("New Alert Group");
    await expect
      .element(row.getByTestId("mention-reason"))
      .toHaveTextContent("has no linked account");
    await i18n.changeLanguage("ru");
    await expect
      .element(row.getByTestId("mention-entry"))
      .toHaveTextContent("Дежурный команды из метки");
    await expect.element(row.getByTestId("mention-event")).toHaveTextContent("Новая группа");
    await expect.element(row.getByTestId("mention-reason")).toHaveTextContent("нет привязки");
  });

  test("says a Mention a bridge message left out for its length was not delivered, in English and Russian", async () => {
    entries = [
      {
        id: "DE",
        at: AT,
        kind: "delivery",
        actor: SYSTEM,
        delivery_event: "mention_not_delivered",
        destination: { id: "DS0000000000OP", name: "bridge" },
        loudness: "quiet",
        mentions: [],
        mention: {
          user: { id: "US0000000000PE", name: "Bob Jones", login: "bob", deactivated: false },
          entry: { position: 0, target: { kind: "on_call_of_teams_from_label" } },
          event: "new_alert_group",
          reason: "message_too_long",
        },
      },
    ];
    await renderTimeline();
    const reason = page.getByTestId("timeline-entry").getByTestId("mention-reason");
    await expect.element(reason).toHaveTextContent("the message had no room for their Mention");
    await i18n.changeLanguage("ru");
    await expect.element(reason).toHaveTextContent("в сообщении не хватило места для упоминания");
  });

  test("says a group and a template's mention of everyone a bridge message left out were not delivered", async () => {
    entries = [
      mentionNotDelivered("DE1", {
        mention: { kind: "group", name: "payments_team" },
        entry: { position: 1, target: { kind: "teams_from_label" } },
        event: "new_alerts",
        reason: "message_too_long",
      }),
      mentionNotDelivered("DE2", {
        mention: { kind: "everyone", name: "here" },
        reason: "message_too_long",
      }),
    ];
    await renderTimeline();
    const group = page.getByTestId("timeline-entry").nth(0);
    const token = page.getByTestId("timeline-entry").nth(1);
    await expect.element(group.getByTestId("mention-named")).toHaveTextContent("@payments_team");
    await expect
      .element(group.getByTestId("mention-entry"))
      .toHaveTextContent("Team from the label");
    await expect.element(group.getByTestId("mention-event")).toHaveTextContent("New Alerts");
    expect(group.getByTestId("mention-person").elements()).toHaveLength(0);
    await expect.element(token.getByTestId("mention-named")).toHaveTextContent("@here");
    await expect
      .element(token.getByTestId("mention-entry"))
      .toHaveTextContent("the message template");
    expect(token.getByTestId("mention-event").elements()).toHaveLength(0);
    await expect
      .element(token.getByTestId("mention-reason"))
      .toHaveTextContent("the message had no room for their Mention");
    await i18n.changeLanguage("ru");
    await expect.element(group.getByTestId("mention-entry")).toHaveTextContent("Команда из метки");
    await expect.element(token.getByTestId("mention-entry")).toHaveTextContent("шаблон сообщения");
  });

  test("names the Page whose reply left out its Team mention or everyone, in English and Russian", async () => {
    entries = [
      mentionNotDelivered("DE1", {
        mention: { kind: "group", name: "payments_team" },
        page: { step: 2, chain_name: "Payments primary" },
        reason: "message_too_long",
      }),
      mentionNotDelivered("DE2", {
        mention: { kind: "everyone", name: "here" },
        page: { step: 3, chain_name: "Night" },
        reason: "message_too_long",
      }),
    ];
    await renderTimeline();
    const team = page.getByTestId("timeline-entry").nth(0);
    const everyone = page.getByTestId("timeline-entry").nth(1);
    await expect.element(team.getByTestId("mention-named")).toHaveTextContent("@payments_team");
    await expect
      .element(team.getByTestId("mention-page"))
      .toHaveTextContent("Step 2 · Payments primary");
    await expect.element(team.getByText("Page:", { exact: true })).toBeVisible();
    expect(team.getByTestId("mention-entry").elements()).toHaveLength(0);
    expect(team.getByTestId("mention-event").elements()).toHaveLength(0);
    expect(team.getByTestId("mention-person").elements()).toHaveLength(0);
    await expect
      .element(team.getByTestId("mention-reason"))
      .toHaveTextContent("the message had no room for their Mention");
    await expect.element(everyone.getByTestId("mention-named")).toHaveTextContent("@here");
    await expect.element(everyone.getByTestId("mention-page")).toHaveTextContent("Step 3 · Night");
    await i18n.changeLanguage("ru");
    await expect.element(team.getByText("Призыв:", { exact: true })).toBeVisible();
    await expect
      .element(team.getByTestId("mention-page"))
      .toHaveTextContent("Шаг 2 · Payments primary");
    await expect
      .element(team.getByTestId("mention-reason"))
      .toHaveTextContent("в сообщении не хватило места для упоминания");
  });

  test("names the gateway of the call an acknowledgement came from", async () => {
    entries = [
      status("acknowledged", {
        actor: { ...ALICE, transport: "gateway" },
        gateway: { id: "CN00000000GW10", name: "Example Gateway" },
      }),
    ];
    await renderTimeline();
    await expect
      .element(page.getByTestId("timeline-actor"))
      .toHaveTextContent("Alice Smith from a call through Example Gateway");
  });

  test("shows the timer entries with their loudness, Mentions and the previous Owner", async () => {
    entries = [
      timers("ack_timeout", { id: "TT1", notice_number: 3, mentions: ["ack_timeout"] }),
      timers("unclaimed", { id: "TT2", loudness: "quiet", mentions: [] }),
      timers("reminder_answered", {
        id: "TT3",
        loudness: "quiet",
        mentions: [],
        actor: { kind: "user", id: BOB.id, name: "Bob", transport: "ui" },
      }),
      status("auto_unacknowledged", {
        loudness: "loud",
        mentions: ["owner"],
        reason: "No answer to the last two Reminders",
        reason_code: "reminders_unanswered",
        previous_owner: BOB,
      }),
      delivery("publication"),
    ];
    await renderTimeline();

    const notice = item("Ack timeout notice 3 of 3");
    await expect.element(notice.getByTestId("timeline-loud")).toHaveTextContent("Loud");
    await expect
      .element(notice.getByTestId("timeline-mentions"))
      .toHaveTextContent("Mentions: ack_timeout");
    expect(notice.getByTestId("timeline-quiet").elements()).toHaveLength(0);

    const unclaimed = item("Unclaimed");
    await expect.element(unclaimed.getByTestId("timeline-quiet")).toHaveTextContent("Quiet");
    expect(unclaimed.getByTestId("timeline-loud").elements()).toHaveLength(0);

    const answered = item("Still on it");
    await expect
      .element(answered.getByTestId("timeline-actor"))
      .toHaveTextContent("Bob via the UI");
    await expect.element(answered.getByTestId("timeline-quiet")).toBeVisible();

    const auto = item("Unacknowledged automatically: No answer to the last two Reminders");
    await expect.element(auto.getByTestId("timeline-loud")).toHaveTextContent("Loud");
    await expect
      .element(auto.getByTestId("timeline-mentions"))
      .toHaveTextContent("Mentions: owner");
    await expect.element(auto.getByText("Previous owner:")).toBeVisible();
    await expect.element(auto.getByText("Bob", { exact: true })).toBeVisible();

    // A delivery event marks only what was Loud.
    const published = item("Published in ops");
    await expect.element(published).toBeVisible();
    expect(published.getByTestId("timeline-quiet").elements()).toHaveLength(0);
  });

  test("links the main Alert Group of attached, status_followed and detached, and the attached one on the main one, to their pages (C-37.FR-12)", async () => {
    const main = { id: "AG000000001287", number: 1287, title: "PostgresPrimaryDown" };
    const attached = { id: "AG000000001288", number: 1288, title: "CheckoutLatencyHigh" };
    entries = [
      status("attached", { id: "TE1", main_alert_group: main }),
      status("status_followed", { id: "TE2", main_alert_group: main, to_status: "acknowledged" }),
      status("detached", { id: "TE3", main_alert_group: main }),
      status("detached", { id: "TE4", main_alert_group: null }),
      system("alert_group_attached", {
        id: "TS1",
        event: "alert_group_attached",
        attached_alert_group: attached,
      }),
    ];
    await renderTimeline();
    for (const words of [
      "Attached to #1287",
      "Took the status of #1287: Acknowledged",
      "Detached from #1287",
    ]) {
      const entry = item(words);
      await expect.element(entry.getByTestId("timeline-text")).toHaveTextContent(words);
      await expect
        .element(entry.getByRole("link", { name: "#1287" }))
        .toHaveAttribute("href", "/alert-groups/AG000000001287");
    }
    // Once retention deleted the main Alert Group, the entry names it without a link.
    const gone = item("Detached from its main Alert Group");
    await expect.element(gone).toBeVisible();
    expect(gone.getByRole("link").elements()).toHaveLength(0);
    await expect
      .element(item("#1288 was attached to this Alert Group").getByRole("link", { name: "#1288" }))
      .toHaveAttribute("href", "/alert-groups/AG000000001288");

    await i18n.changeLanguage("ru");
    await expect
      .element(item("Приняла статус #1287: Подтверждена").getByRole("link", { name: "#1287" }))
      .toHaveAttribute("href", "/alert-groups/AG000000001287");
  });

  test("names the person behind a followed status and the system's reason of a Detach, linking the main Alert Group", async () => {
    const main = { id: "AG000000001287", number: 1287, title: "PostgresPrimaryDown" };
    entries = [
      status("status_followed", {
        id: "TE1",
        main_alert_group: main,
        to_status: "acknowledged",
        caused_by: { kind: "user", id: "SR0000000IVAN", name: "Ivan Petrov", deactivated: false },
      }),
      status("detached", { id: "TE2", main_alert_group: main, reason: "#1287 resolved by itself" }),
    ];
    await renderTimeline();
    const followed = item("Took the status of #1287: Acknowledged · by Ivan Petrov");
    await expect
      .element(followed.getByTestId("timeline-text"))
      .toHaveTextContent("Took the status of #1287: Acknowledged · by Ivan Petrov");
    await expect.element(followed.getByTestId("timeline-actor")).toHaveTextContent("Muster");
    const detached = item("Detached from #1287: #1287 resolved by itself");
    await expect
      .element(detached.getByRole("link", { name: "#1287" }))
      .toHaveAttribute("href", "/alert-groups/AG000000001287");
    expect(detached.getByRole("link").elements()).toHaveLength(1);

    await i18n.changeLanguage("ru");
    await expect
      .element(item("Отсоединена от #1287: #1287 закрылась сама").getByTestId("timeline-text"))
      .toBeVisible();
    await expect
      .element(item("Приняла статус #1287: Подтверждена · по команде Ivan Petrov"))
      .toBeVisible();
  });

  test("shows maintenance_started and maintenance_ended with their loudness, the window and the cause, in English and Russian", async () => {
    entries = [
      system("maintenance_ended", {
        id: "TS2",
        event: "maintenance_ended",
        loudness: "loud",
        mentions: ["new_alert_group"],
        maintenance_window: WINDOW,
        cause: "window_closed",
      }),
      system("maintenance_started", {
        id: "TS1",
        event: "maintenance_started",
        loudness: "quiet",
        mentions: [],
        maintenance_window: WINDOW,
        cause: null,
      }),
      system("maintenance_ended", {
        id: "TS3",
        event: "maintenance_ended",
        loudness: "quiet",
        mentions: [],
        maintenance_window: null,
        cause: "moved",
      }),
    ];
    await renderTimeline();

    const started = item("Kept back by a Maintenance window");
    await expect.element(started.getByTestId("timeline-actor")).toHaveTextContent("Muster");
    await expect.element(started.getByTestId("timeline-quiet")).toHaveTextContent("Quiet");
    await expect.element(started.getByText("Maintenance window:")).toBeVisible();
    const windowOf = (entry: typeof started) =>
      entry.getByTestId("timeline-maintenance-window").element().textContent;
    await expect.poll(() => windowOf(started)).toMatch(/^Team payments, .+ – .+$/);

    const closed = item("No longer kept back: the Maintenance window was closed early");
    await expect.element(closed.getByTestId("timeline-loud")).toHaveTextContent("Loud");
    await expect
      .element(closed.getByTestId("timeline-mentions"))
      .toHaveTextContent("Mentions: new_alert_group");
    await expect.poll(() => windowOf(closed)).toMatch(/^Team payments, .+ – .+$/);

    // A window deleted since: the entry names no window.
    const moved = item("No longer kept back: it moved to another Route");
    await expect.element(moved).toBeVisible();
    expect(moved.getByTestId("timeline-maintenance-window").elements()).toHaveLength(0);

    await i18n.changeLanguage("ru");
    await expect
      .element(item("Больше не удерживается: окно обслуживания закрыто досрочно"))
      .toBeVisible();
    const russian = item("Удержана окном обслуживания");
    await expect.element(russian.getByText("Окно обслуживания:")).toBeVisible();
    await expect.poll(() => windowOf(russian)).toMatch(/^Команда payments, .+ – .+$/);
  });

  test("filters by kind and turns the order", async () => {
    entries = [status("created"), alerts("alerts_added", { fingerprints: ["a"] })];
    const screen = await renderTimeline();
    await expect.element(item("1 alert added")).toBeVisible();
    await screen.getByRole("button", { name: "Status" }).click();
    await expect
      .element(screen.getByRole("button", { name: "Status" }))
      .toHaveAttribute("aria-pressed", "true");
    await expect.poll(() => item("1 alert added").elements().length).toBe(0);
    await expect.element(item("Alert Group created")).toBeVisible();
    expect(requests.at(-1)?.searchParams.getAll("kind")).toEqual(["status"]);

    await screen.getByLabelText("Order").selectOptions("asc");
    await expect.poll(() => requests.at(-1)?.searchParams.get("order")).toBe("asc");
  });
  test("shows the entries of Escalation chains under their kind filter, with the words the entries give, never reading the chain", async () => {
    entries = [
      status("created"),
      escalation("paged", {
        id: "TE1",
        chain: PAYMENTS_CHAIN,
        chain_name: "payments",
        step: 1,
        paged_users: [PETR],
        importance: "normal",
        loudness: "loud",
      }),
      escalation("page_not_delivered", {
        id: "TE2",
        chain: PAYMENTS_CHAIN,
        chain_name: "payments",
        step: 1,
        paged_users: [IVAN],
        reason: "no_account_link",
        destination_types: ["mattermost", "telegram"],
      }),
      escalation("escalation_step_skipped", {
        id: "TE3",
        chain: PAYMENTS_CHAIN,
        chain_name: "payments",
        step: 3,
        skip_reason: "severity",
        severity_condition: "critical",
        working_hours_only: false,
      }),
      escalation("assignees_changed", { id: "TE4", assignees: [assignee("petr", "payments")] }),
    ];
    const screen = await renderTimeline(["escalation-chains:read"]);
    await expect.element(item("Alert Group created")).toBeVisible();
    await screen.getByRole("button", { name: "Escalation chains" }).click();
    expect(requests.at(-1)?.searchParams.getAll("kind")).toEqual(["escalation"]);
    await expect.poll(() => item("Alert Group created").elements().length).toBe(0);
    await expect.element(item("Step 1 · payments: Paged @petr, normal")).toBeVisible();
    await expect
      .element(
        item(
          "Step 1 · payments: Page not delivered: @ivan has no linked Mattermost or Telegram account",
        ),
      )
      .toBeVisible();
    await expect.element(item("Step 3 skipped: only for critical")).toBeVisible();
    await expect.element(item("Assignees: @petr (payments)")).toBeVisible();
    await expect
      .element(item("Step 3 skipped").getByTestId("escalation-chain"))
      .toHaveTextContent("payments");
    await expect.element(item("Paged @petr").getByTestId("timeline-loud")).toBeVisible();
    // The words come from the entries alone: the chain, which may have changed since, is never read.
    expect(requests.filter((u) => u.pathname.startsWith("/api/v1/escalation-chains"))).toEqual([]);
  });

  test("gives a delivery entry the full label of its Destination as tooltip and description", async () => {
    lists = {
      destinations: [
        telegramDestination({
          id: "DS0000000000OP",
          name: "ops",
          connection_id: "CN000000000TGB",
          channel_id: "@muster_alerts",
          channel_title: "Muster alerts",
          created_at: AT,
        }),
      ],
      connections: [telegramConnection({ id: "CN000000000TGB", name: "tg-b" })],
    };
    const gone: TimelineDeliveryEntry = {
      id: "DE2",
      at: AT,
      kind: "delivery",
      actor: SYSTEM,
      delivery_event: "not_delivered",
      destination: { id: "DS00000000GONE", name: "gone" },
      loudness: "quiet",
      mentions: [],
    };
    entries = [delivery("publication"), gone];
    await renderTimeline(["alert-groups:read", "destinations:read", "connections:read"]);
    const published = item("Published in ops").getByTestId("timeline-text");
    await expect.element(published).toHaveTextContent("Published in ops");
    await expect
      .element(published)
      .toHaveAttribute("title", "ops · Telegram · via tg-b · Muster alerts");
    await expect
      .element(published)
      .toHaveAccessibleDescription("ops · Telegram · via tg-b · Muster alerts");
    const missing = item("Not delivered to gone").getByTestId("timeline-text");
    await expect.element(missing).toHaveTextContent("Not delivered to gone");
    await expect.element(missing).not.toHaveAttribute("title");
    await expect.element(missing).not.toHaveAttribute("aria-describedby");
  });

  test("names the Destination alone without destinations:read", async () => {
    entries = [delivery("publication")];
    await renderTimeline(["alert-groups:read"]);
    const published = item("Published in ops").getByTestId("timeline-text");
    await expect.element(published).toHaveTextContent("Published in ops");
    await expect.element(published).not.toHaveAttribute("title");
    expect(requests.some((u) => u.pathname === "/api/v1/destinations")).toBe(false);
  });
});
