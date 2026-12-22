// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Builders of the Escalation chains of the Destination test for the web tests: the chains offered and the timeline of
// a play, with the step-by-step test's builders beside them (destination-test-run.ts). Every required field holds a
// neutral value — an entry names nothing and has no reason — and a test passes only what it cares about. scenarioPlay
// is the answer of C-42 scenario 5 as the server gives it: devops of the Route Infrastructure and payments of the Team
// payments played from a Saturday 03:00 in Berlin.

import type {
  ChainPlay,
  ChainPlayDestination,
  ChainPlayEntry,
  ChainPlayEntryKind,
  ChainPlayMoment,
  ChainPlayOffer,
  ChainPlayOffers,
  ChainPlayTarget,
  ScheduleRef,
  SeverityLevel,
  UserRef,
} from "../../api/gen/model";

/** Saturday 2026-12-12 03:00 in Berlin, the start of the plays. */
export const START = "2026-12-12T02:00:00.000Z";

export const DEVOPS_CHAIN = { id: "EC00000000DEV1", name: "devops" };
export const PAYMENTS_CHAIN = { id: "EC00000000PAY1", name: "payments" };
export const INFRASTRUCTURE = {
  kind: "route" as const,
  id: "RT0000000INFRA",
  name: "Infrastructure",
};
export const PAYMENTS_TEAM = { kind: "team" as const, id: "TM00000000PAY1", name: "payments" };
export const GATEWAY = { id: "CN000000000GW1", name: "Phone gateway" };

/** A Mattermost Destination a Page would be made in. */
export function playDestination(
  name: string,
  id = `DS${name.toUpperCase().padEnd(12, "0").slice(0, 12)}`,
): ChainPlayDestination {
  return { id, name, type: "mattermost" };
}

export const INFRA_CRITICAL = playDestination("infra-critical", "DS0000000000MM");
export const INFRA_NOTICE = playDestination("infra-notice", "DS00000000NOTE");

/** A person by their login. */
export function person(login: string, overrides: Partial<UserRef> = {}): UserRef {
  return {
    id: `SR${login.toUpperCase().padEnd(12, "0").slice(0, 12)}`,
    name: login,
    login,
    deactivated: false,
    ...overrides,
  };
}

/** The Schedule "Main" of the Team devops. */
export const MAIN: ScheduleRef = {
  id: "SC000000000MN1",
  name: "Main",
  team: { id: "TM00000000DEV1", name: "devops", slug: "devops", deleted: false },
};

/** Whom a Page names: the people, unless the test says otherwise. */
export function playTarget(overrides: Partial<ChainPlayTarget> = {}): ChainPlayTarget {
  return { kind: "people", schedule: null, people: [], team: null, everyone: null, ...overrides };
}

/** The On-call of Main, ivan unless the test names another. */
export function onCallOfMain(who: UserRef = person("ivan")): ChainPlayTarget {
  return playTarget({ kind: "on_call", schedule: MAIN, people: [who] });
}

/** An entry of the kind for step 1 of devops, naming nothing. */
export function playEntry(
  kind: ChainPlayEntryKind,
  overrides: Partial<ChainPlayEntry> = {},
): ChainPlayEntry {
  return {
    kind,
    chain: DEVOPS_CHAIN,
    step: 1,
    importance: null,
    target: null,
    destinations: [],
    person: null,
    action: null,
    gateway: null,
    messenger: null,
    direct_unreachable_reason: null,
    reason: null,
    count: null,
    ...overrides,
  };
}

/** A moment minutes after START, with its entries. */
export function playMoment(minutes: number, entries: ChainPlayEntry[]): ChainPlayMoment {
  return {
    offset_seconds: minutes * 60,
    at: new Date(Date.parse(START) + minutes * 60_000).toISOString(),
    entries,
  };
}

/** A play from START, Unclaimed 25 minutes on, with no moments unless the test gives them. */
export function chainPlay(overrides: Partial<ChainPlay> = {}): ChainPlay {
  return {
    start: START,
    moments: [],
    unclaimed_at: new Date(Date.parse(START) + 25 * 60_000).toISOString(),
    repeats_without_end: false,
    ...overrides,
  };
}

/** C-42 scenario 5: devops and payments played from Saturday 03:00 in Berlin, as the server answers. */
export function scenarioPlay(): ChainPlay {
  const ivan = person("ivan");
  const petr = person("petr");
  const payments = { chain: PAYMENTS_CHAIN, step: 3, importance: "important" as const };
  return chainPlay({
    moments: [
      playMoment(0, [
        playEntry("page", {
          importance: "normal",
          target: onCallOfMain(ivan),
          destinations: [INFRA_CRITICAL, INFRA_NOTICE],
        }),
        playEntry("rule_action", {
          importance: "normal",
          person: ivan,
          action: "mention",
          destinations: [INFRA_CRITICAL, INFRA_NOTICE],
        }),
        playEntry("skipped", { chain: PAYMENTS_CHAIN, reason: "outside_working_hours" }),
      ]),
      playMoment(10, [
        playEntry("call", {
          step: 3,
          importance: "important",
          person: ivan,
          action: "call",
          gateway: GATEWAY,
        }),
        playEntry("page", {
          ...payments,
          target: playTarget({ people: [petr] }),
          destinations: [INFRA_CRITICAL],
        }),
        playEntry("rule_action", {
          ...payments,
          person: petr,
          action: "mention",
          destinations: [INFRA_CRITICAL],
        }),
        playEntry("not_reached", { ...payments, person: petr, reason: "no_account_link" }),
      ]),
      playMoment(15, [
        playEntry("rule_action", {
          ...payments,
          person: petr,
          action: "mention",
          destinations: [INFRA_CRITICAL],
        }),
        playEntry("not_reached", { ...payments, person: petr, reason: "no_account_link" }),
      ]),
    ],
  });
}

/** An offer of a chain from its origin, with the Destinations its Pages reach. */
export function chainOffer(overrides: Partial<ChainPlayOffer> = {}): ChainPlayOffer {
  return {
    chain: DEVOPS_CHAIN,
    origin: INFRASTRUCTURE,
    destinations: [INFRA_CRITICAL, INFRA_NOTICE],
    ...overrides,
  };
}

/** The offers of scenario 5 for a Severity level: devops of the Route Infrastructure and payments of the Team payments. */
export function scenarioOffers(level: SeverityLevel = "critical"): ChainPlayOffers {
  return {
    severity_level: level,
    items: [
      chainOffer(),
      chainOffer({ chain: PAYMENTS_CHAIN, origin: PAYMENTS_TEAM, destinations: [INFRA_CRITICAL] }),
    ],
  };
}
