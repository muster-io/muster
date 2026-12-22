// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Timeline of an Alert Group (C-09.FR-11, FR-14): newest or oldest first, filtered by kind. Each entry shows its
// time, the actor ("Muster" for the system) with the Transport, a text for its event — the ack timeout notices,
// Unclaimed, Reminders and their answer of C-17 among them —, a "Loud" or, for a lifecycle event, "Quiet" mark and the
// symbolic Mentions it asked for, and its details: fingerprints, the replaced label, Static label conflicts, the period
// of Muster's downtime, a Note's text, a delivery error, the Maintenance window that kept the Alert Group back or
// released it with the cause of its release (C-34.FR-13), an Attach or a Detach among them (C-37.FR-7, FR-8). The
// entries of Attach and Detach link the "#N" of the other Alert Group they name to its page (C-37.FR-12, FR-15).
// Notes, names and errors are untrusted text and show as such.
// A delivery entry names its Destination; the Destination's full label (D309) is the text's tooltip and accessible
// description while the Destinations list shows it.

import { useInfiniteQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { BellRingIcon } from "lucide-react";
import { type ReactNode, useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getAlertGroupTimeline,
  getGetAlertGroupTimelineQueryKey,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import {
  type AlertGroupRef,
  type GetAlertGroupTimelineParams,
  type MaintenanceWindowRef,
  type NullableStatusChangeReason,
  TimelineKind,
  type TimelineActor,
  type TimelineEntry,
  type TimelineEscalationEntry,
  type TimelineStatusEntry,
  type TimelineSystemEntry,
  type Transport,
  type UserRef,
} from "../api/gen/model";
import { problemText } from "../lib/api";
import { objectTypeText, windowSpan } from "../lib/maintenance";
import { eventName, notDeliveredReasonText, targetLabel } from "../lib/mention-entries";
import {
  directPageText,
  notDeliveredText,
  skipText,
  type UndeliveredPage,
} from "../lib/page-words";
import { useTimeFormat } from "../lib/time";
import { assigneesText, statusLabel } from "./alert-group-header";
import { reasonLabel } from "./integration-alerts";
import { useDestinationLabels } from "./destination-label";
import { useNow } from "./relative-time";
import { unreachable } from "./destination-test-panel";
import { templateName } from "./template-editor";
import { teamNameText } from "./team-membership";
import { Button } from "./ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "./ui/card";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";
import { cn } from "./ui/utils";

const KINDS = Object.values(TimelineKind);

export function kindLabel(t: TFunction, kind: TimelineKind): string {
  switch (kind) {
    case "status":
      return t("timeline.kinds.status");
    case "alerts":
      return t("timeline.kinds.alerts");
    case "notes":
      return t("timeline.kinds.notes");
    case "timers":
      return t("timeline.kinds.timers");
    case "delivery":
      return t("timeline.kinds.delivery");
    case "escalation":
      return t("timeline.kinds.escalation");
    default:
      return t("timeline.kinds.system");
  }
}

function transportLabel(t: TFunction, transport: Transport): string {
  switch (transport) {
    case "ui":
      return t("timeline.transport.ui");
    case "api":
      return t("timeline.transport.api");
    case "mattermost":
      return t("timeline.transport.mattermost");
    case "telegram":
      return t("timeline.transport.telegram");
    case "bridge":
      return t("timeline.transport.bridge");
    case "slack":
      return t("timeline.transport.slack");
    case "gateway":
      return t("timeline.transport.gateway");
    case "cli":
      return t("timeline.transport.cli");
    case "system":
      return t("timeline.transport.system");
    default:
      return unreachable(transport);
  }
}

function userName(t: TFunction, user: UserRef | undefined): string {
  if (user === undefined) {
    return t("timeline.nobody");
  }
  return user.deactivated ? t("alertGroups.deactivated", { name: user.name }) : user.name;
}

/**
 * Who caused an entry and how: "Muster", "Alice via Mattermost", with the token an API call came through, or "Alice from
 * a call through Example Gateway", the gateway of the call; "a Notification gateway" when the entry names none.
 */
export function actorText(t: TFunction, actor: TimelineActor, gateway?: string | null): string {
  if (actor.kind === "system") {
    return t("timeline.muster");
  }
  const name = actor.name ?? t("timeline.deletedActor");
  if (actor.transport === undefined || actor.transport === "system") {
    return name;
  }
  const transport = transportLabel(t, actor.transport);
  if (actor.transport === "gateway") {
    return t("timeline.actorFromCall", { actor: name, gateway: gateway ?? transport });
  }
  return actor.token_name
    ? t("timeline.actorWithToken", { actor: name, transport, token: actor.token_name })
    : t("timeline.actorVia", { actor: name, transport });
}

/** Notices of one ack timeout at most (C-17.FR-2). */
const ACK_TIMEOUT_NOTICES = 3;

/**
 * What the reason of an automatic status change says, translated by its code: the reason of a resolved Alert, why an
 * Owner left, or the unanswered Reminders of an auto-unacknowledge. A reason without a code shows as the server wrote
 * it.
 */
function changeReason(
  t: TFunction,
  code: NullableStatusChangeReason | undefined,
  reason: string | null | undefined,
): string | null {
  switch (code) {
    case "owner_disabled":
      return t("timeline.reasons.ownerDisabled");
    case "owner_deleted":
      return t("timeline.reasons.ownerDeleted");
    case "reminders_unanswered":
      return t("timeline.reasons.noAnswer");
    case "resolved":
    case "gone":
    case "stale":
    case "integration_deleted":
      return reasonLabel(t, code);
    case "minimum_severity":
      return t("timeline.reasons.minimumSeverity");
    case "new_alerts":
      return t("timeline.reasons.newAlerts");
    case "snooze_ended":
      return t("timeline.events.snoozeEnded");
    case "urgency_raised":
      return t("timeline.events.urgencyRaised");
    case null:
    case undefined:
      return reason ? reason : null;
    default:
      return unreachable(code);
  }
}

/** What failed in a fallback_template_used entry, from its detail "<template> template failed: <error>". */
export function fallbackFailure(
  detail: string | null | undefined,
): { template: string; error: string } | undefined {
  const m = /^([a-z_]+) template failed: ([\s\S]*)$/.exec(detail ?? "");
  return m === null ? undefined : { template: m[1] ?? "", error: m[2] ?? "" };
}

/** "Fallback template used: {template} failed — {error}" (C-12.FR-6), or the plain text without a readable detail. */
function fallbackText(t: TFunction, detail: string | null | undefined): string {
  const failure = fallbackFailure(detail);
  return failure === undefined
    ? t("timeline.system.fallbackTemplateUsed")
    : t("timeline.system.fallbackTemplateFailed", {
        template: templateName(t, failure.template),
        error: failure.error,
      });
}

function handles(users: readonly UserRef[]): string {
  return users
    .map((u) => (u.login !== undefined && u.login !== "" ? `@${u.login}` : u.name))
    .join(", ");
}

/** What a Page was: the people it named with how it Paged them, a Team, everyone in the chat, or a call. */
function pagedText(t: TFunction, entry: TimelineEscalationEntry): string {
  const people = handles(entry.paged_users);
  if (entry.gateway !== null && entry.gateway !== undefined) {
    return t("escalation.pages.call", { gateway: entry.gateway.name, people });
  }
  if (entry.team !== null && entry.team !== undefined) {
    return t("timeline.escalation.pagedTeam", { team: entry.team.name });
  }
  if (entry.everyone !== null && entry.everyone !== undefined) {
    return t("timeline.escalation.pagedEveryone", { word: `@${entry.everyone}` });
  }
  if (entry.importance === null || entry.importance === undefined) {
    return t("timeline.escalation.pagedPeople", { people });
  }
  return t("timeline.escalation.pagedPeopleHow", {
    people,
    importance:
      entry.importance === "important" ? t("escalation.important") : t("escalation.normal"),
  });
}

/** A rule can skip one action and still deliver another Page on the same step (C-43.FR-5). */
function skippedDirectAction(entry: TimelineEscalationEntry): boolean {
  return (
    entry.skip_reason === "account_link_deleted" ||
    entry.skip_reason === "connection_deleted" ||
    entry.skip_reason === "direct_messages_disabled"
  );
}

/**
 * The text of an entry of the kind "Escalation chains": a Page, an undelivered Page, a skipped step, a webhook or the
 * Assignees. It reads the entry alone, never the chain: the condition of a skipped step is the one its run's own copy
 * of the step had, and the messengers of an undelivered Page those of the Destinations its Page wrote in.
 */
function escalationText(t: TFunction, language: string, entry: TimelineEscalationEntry): string {
  const name = entry.chain?.name ?? entry.chain_name ?? null;
  const step = entry.step ?? null;
  const within = (text: string) =>
    name !== null && step !== null
      ? t("timeline.escalation.withChain", { number: step, chain: name, text })
      : text;
  if (
    (entry.event === "paged" || entry.event === "page_not_delivered") &&
    entry.page_kind !== undefined
  ) {
    if (entry.page_kind !== "direct_message") {
      return within(entry.page_kind);
    }
    return within(
      directPageText(
        t,
        entry.paged_users,
        entry.direct_connection,
        entry.outcome ?? (entry.event === "page_not_delivered" ? "not_delivered" : undefined),
        entry.reason,
      ),
    );
  }
  switch (entry.event) {
    case "paged":
      return within(pagedText(t, entry));
    case "page_not_delivered": {
      const page: UndeliveredPage = {
        kind: entry.gateway === null || entry.gateway === undefined ? "mention" : "call",
        users: entry.paged_users,
        reason: entry.reason ?? null,
        destination_types: entry.destination_types ?? [],
      };
      return within(notDeliveredText(t, language, page));
    }
    case "escalation_step_skipped": {
      const reason = entry.skip_reason ?? null;
      const words = () => skipText(t, reason, entry.severity_condition);
      if (skippedDirectAction(entry)) {
        const user = entry.paged_users[0];
        return within(
          user === undefined
            ? t("timeline.escalation.directSkipped", { reason: words() })
            : t("timeline.escalation.directSkippedFor", {
                person: userName(t, user),
                reason: words(),
              }),
        );
      }
      if (step === null) {
        return reason === null
          ? t("timeline.escalation.stepSkippedUnnumberedNoReason")
          : t("timeline.escalation.stepSkippedUnnumbered", { reason: words() });
      }
      return reason === null
        ? t("escalation.runs.stepSkippedNoReason", { number: step })
        : t("escalation.runs.stepSkipped", { number: step, reason: words() });
    }
    case "escalation_webhook":
      return within(
        t("timeline.escalation.webhook", { destination: entry.destination?.name ?? "" }),
      );
    case "assignees_changed": {
      const assignees = entry.assignees ?? [];
      return assignees.length === 0
        ? t("timeline.escalation.assigneesCleared")
        : t("alertGroups.assignees.line", { list: assigneesText(t, assignees) });
    }
    default:
      return t("timeline.escalation.event", { event: entry.event });
  }
}

/**
 * The text of an entry in the language of the page, which t translates to and lists such as "Mattermost or Telegram"
 * are written in; times in the user's time zone through dateTime.
 */
export function entryText(
  t: TFunction,
  entry: TimelineEntry,
  dateTime: (iso: string) => string,
  language: string,
): string {
  switch (entry.kind) {
    case "status": {
      const reason = changeReason(t, entry.reason_code, entry.reason);
      switch (entry.event) {
        case "created":
          return t("timeline.events.created");
        case "urgency_raised":
          return reason === null
            ? t("timeline.events.urgencyRaised")
            : t("timeline.events.urgencyRaisedWith", { reason });
        case "reopened":
          return t("timeline.events.reopened");
        case "snooze_ended":
          return t("timeline.events.snoozeEnded");
        case "resolved":
          return reason === null
            ? t("timeline.events.resolved")
            : t("timeline.events.resolvedWith", { reason });
        case "acknowledged":
          return t("timeline.events.acknowledged");
        case "takeover":
          return t("timeline.events.takeover", { name: userName(t, entry.previous_owner) });
        case "unacknowledged":
          return reason === null
            ? t("timeline.events.unacknowledged")
            : t("timeline.events.unacknowledgedWith", { reason });
        case "unresolved":
          return t("timeline.events.unresolved");
        case "snoozed":
          return entry.snooze_until
            ? t("timeline.events.snoozedUntil", { until: dateTime(entry.snooze_until) })
            : t("timeline.events.snoozedNoEnd");
        case "unsnoozed":
          return t("timeline.events.unsnoozed");
        case "auto_unacknowledged":
          return reason === null
            ? t("timeline.events.autoUnacknowledged")
            : t("timeline.events.autoUnacknowledgedWith", { reason });
        case "attached":
        case "status_followed":
        case "detached":
          return attachedText(t, { ...entry, event: entry.event }, reason);
        default:
          return t("timeline.events.other");
      }
    }
    case "alerts": {
      const count = entry.fingerprints?.length ?? 0;
      switch (entry.event) {
        case "alerts_added": {
          // Only new Alerts that removed the acknowledgement where the Route says so change the status (C-36.FR-6).
          if (entry.from_status === "acknowledged") {
            const reason =
              changeReason(t, entry.reason_code, entry.reason) ?? t("timeline.reasons.newAlerts");
            return t("timeline.events.alertsAddedRemovingAck", { count, reason });
          }
          return t("timeline.events.alertsAdded", { count });
        }
        case "alert_replaced":
          return t("timeline.events.alertReplaced");
        case "alert_resolved":
          return t("timeline.events.alertResolved", { count });
        case "alert_continued":
          return t("timeline.events.alertContinued", { count });
        case "annotations_changed":
          return t("timeline.events.annotationsChanged");
        case "severity_raised": {
          const reason = changeReason(t, entry.reason_code, entry.reason);
          return reason === null
            ? t("timeline.events.severityRaised")
            : t("timeline.events.severityRaisedWith", { reason });
        }
        case "team_joined": {
          if (entry.team === undefined) {
            return t("timeline.events.other");
          }
          const team = teamNameText(t, entry.team);
          return entry.team_rule === "matcher" && entry.team_matcher
            ? t("timeline.events.teamJoinedMatcher", { team, matcher: entry.team_matcher })
            : t("timeline.events.teamJoinedLabel", { team });
        }
        default:
          return t("timeline.events.other");
      }
    }
    case "notes":
      return t("timeline.events.noteAdded");
    case "timers":
      switch (entry.event) {
        case "ack_timeout":
          return t("timeline.events.ackTimeout", {
            number: entry.notice_number ?? 1,
            total: ACK_TIMEOUT_NOTICES,
          });
        case "unclaimed":
          return t("timeline.events.unclaimed");
        case "reminder":
          return t("timeline.events.reminder", { number: entry.notice_number ?? 1 });
        case "reminder_answered":
          return t("timeline.events.reminderAnswered");
        case "notices_missed":
          return t("timeline.events.noticesMissed", { count: entry.missed_count ?? 0 });
        default:
          return t("timeline.events.other");
      }
    case "delivery": {
      const destination = entry.destination.name;
      switch (entry.delivery_event) {
        case "publication":
          return t("timeline.delivery.publication", { destination });
        case "possible_duplicate":
          return t("timeline.delivery.possibleDuplicate", { destination });
        case "not_delivered":
          return t("timeline.delivery.notDelivered", { destination });
        case "delivered_late":
          return t("timeline.delivery.deliveredLate", { destination });
        case "deleted_in_messenger":
          return t("timeline.delivery.deletedInMessenger", { destination });
        case "republished":
          return t("timeline.delivery.republished", { destination });
        case "thread_not_attached":
          return t("timeline.delivery.threadNotAttached", { destination });
        case "markup_rejected":
          return t("timeline.delivery.markupRejected", { destination });
        case "destination_broken":
          return t("timeline.delivery.destinationBroken", { destination });
        case "destination_recovered":
          return t("timeline.delivery.destinationRecovered", { destination });
        case "storm_summary":
          return t("timeline.delivery.stormSummary", { destination });
        case "final_edit":
          return t("timeline.delivery.finalEdit", { destination });
        case "republished_past_edit_window":
          return t("timeline.delivery.republishedPastEditWindow", { destination });
        case "mention_not_delivered":
          return t("timeline.delivery.mentionNotDelivered", { destination });
        default:
          return t("timeline.delivery.other", { destination });
      }
    }
    case "escalation":
      return escalationText(t, language, entry);
    default:
      switch (entry.system_event) {
        case "moved_to_default_route":
          return t("timeline.events.movedToDefaultRoute");
        case "muster_unavailable":
          return entry.period_from && entry.period_to
            ? t("timeline.system.musterUnavailable", {
                from: dateTime(entry.period_from),
                to: dateTime(entry.period_to),
              })
            : t("timeline.system.musterUnavailableUnknown");
        case "fallback_template_used":
          return fallbackText(t, entry.detail);
        case "template_value_missing":
          return t("timeline.system.templateValueMissing");
        case "unknown_team_value":
          return t("timeline.system.unknownTeamValue", { value: entry.team_value ?? "" });
        case "destination_joined":
          return entry.destination === undefined
            ? t("timeline.events.other")
            : t("timeline.system.destinationJoined", { destination: entry.destination.name });
        case "maintenance_started":
          return t("timeline.maintenance.started");
        case "maintenance_ended":
          return maintenanceEndedText(t, entry);
        case "alert_group_attached":
          return entry.attached_alert_group
            ? t("timeline.attach.alertGroupAttached", { number: entry.attached_alert_group.number })
            : t("timeline.attach.alertGroupAttachedUnknown");
        case "alert_group_detached":
          return entry.attached_alert_group
            ? t("timeline.attach.alertGroupDetached", { number: entry.attached_alert_group.number })
            : t("timeline.attach.alertGroupDetachedUnknown");
        default:
          return t("timeline.events.other");
      }
  }
}

/**
 * The status entries of Attach and Detach (C-37.FR-5, FR-6, FR-15): "Attached to #1287", "Took the status of #1287:
 * Acknowledged · by Ivan Petrov", naming the person whose Command on the main Alert Group it followed, and "Detached
 * from #1287", or "Detached from #1287: #1287 resolved by itself" when the system detached it with that reason, as the
 * Thread reply says; once the main Alert Group is gone, the same without its number.
 */
function attachedText(
  t: TFunction,
  entry: Pick<
    TimelineStatusEntry,
    "main_alert_group" | "to_status" | "caused_by" | "actor" | "reason"
  > & { event: "attached" | "status_followed" | "detached" },
  reason: string | null,
): string {
  const main = entry.main_alert_group ?? null;
  switch (entry.event) {
    case "attached":
      return main === null
        ? t("timeline.attach.attachedUnknown")
        : t("timeline.attach.attached", { number: main.number });
    case "detached": {
      const bySystem = entry.actor.kind === "system" && Boolean(entry.reason);
      if (main === null) {
        return bySystem
          ? t("timeline.attach.detachedUnknownBySystem")
          : t("timeline.attach.detachedUnknown");
      }
      return bySystem
        ? t("timeline.attach.detachedBySystem", { number: main.number })
        : t("timeline.attach.detached", { number: main.number });
    }
    default: {
      const label = entry.to_status === undefined ? "" : statusLabel(t, entry.to_status);
      const status =
        reason === null ? label : t("timeline.attach.statusWithReason", { status: label, reason });
      const cause = entry.caused_by ?? null;
      if (cause === null) {
        return main === null
          ? t("timeline.attach.statusFollowedUnknown", { status })
          : t("timeline.attach.statusFollowed", { number: main.number, status });
      }
      const name = cause.deactivated
        ? t("alertGroups.deactivated", { name: cause.name })
        : cause.name;
      return main === null
        ? t("timeline.attach.statusFollowedUnknownBy", { status, name })
        : t("timeline.attach.statusFollowedBy", { number: main.number, status, name });
    }
  }
}

/**
 * Why a maintenance_ended released the Alert Group (C-34.FR-13): "No longer kept back: the Maintenance window was
 * closed early"; a cause of a later version of the server shows as it is.
 */
function maintenanceEndedText(
  t: TFunction,
  entry: Pick<TimelineSystemEntry, "cause" | "team">,
): string {
  const cause = entry.cause ?? null;
  const why = (text: string) => t("timeline.maintenance.endedWith", { cause: text });
  switch (cause) {
    case null:
      return t("timeline.maintenance.ended");
    case "window_ended":
      return why(t("timeline.maintenance.causes.windowEnded"));
    case "window_closed":
      return why(t("timeline.maintenance.causes.windowClosed"));
    case "window_changed":
      return why(t("timeline.maintenance.causes.windowChanged"));
    case "window_deleted":
      return why(t("timeline.maintenance.causes.windowDeleted"));
    case "urgent":
      return why(t("timeline.maintenance.causes.urgent"));
    case "team_joined":
      return why(
        entry.team === null || entry.team === undefined
          ? t("timeline.maintenance.causes.teamJoinedUnnamed")
          : t("timeline.maintenance.causes.teamJoined", { team: teamNameText(t, entry.team) }),
      );
    case "integration_joined":
      return why(t("timeline.maintenance.causes.integrationJoined"));
    case "moved":
      return why(t("timeline.maintenance.causes.moved"));
    case "attached":
      return why(t("timeline.maintenance.causes.attached"));
    case "detached":
      return why(t("timeline.maintenance.causes.detached"));
    default:
      return why(String(cause));
  }
}

/**
 * The other Alert Group an entry of Attach or Detach names (C-37.FR-15): the main Alert Group of attached,
 * status_followed and detached, the attached one of alert_group_attached and alert_group_detached; none once retention
 * deleted it.
 */
export function namedAlertGroup(entry: TimelineEntry): AlertGroupRef | undefined {
  if (
    entry.kind === "status" &&
    (entry.event === "attached" || entry.event === "status_followed" || entry.event === "detached")
  ) {
    return entry.main_alert_group ?? undefined;
  }
  if (
    entry.kind === "system" &&
    (entry.system_event === "alert_group_attached" || entry.system_event === "alert_group_detached")
  ) {
    return entry.attached_alert_group ?? undefined;
  }
  return undefined;
}

/** The text of an entry with the "#N" of the Alert Group it names as a link to its page. */
function LinkedText({ text, named }: { text: string; named: AlertGroupRef | undefined }) {
  const mark = named === undefined ? "" : `#${named.number}`;
  const at = mark === "" ? -1 : text.indexOf(mark);
  if (named === undefined || at < 0) {
    return <>{text}</>;
  }
  return (
    <>
      {text.slice(0, at)}
      <Link
        to="/alert-groups/$alertGroupId"
        params={{ alertGroupId: named.id }}
        className="text-primary underline-offset-4 hover:underline focus-visible:underline"
        data-testid="timeline-alert-group-link"
      >
        {mark}
      </Link>
      {text.slice(at + mark.length)}
    </>
  );
}

/** The Maintenance window a maintenance_started or maintenance_ended names: "Team payments, 14:00 – 14:30". */
function MaintenanceWindowDetail({ named }: { named: MaintenanceWindowRef }) {
  const { t, i18n } = useTranslation();
  const { timeZone } = useTimeFormat();
  const now = useNow();
  return (
    <Detail term={t("timeline.details.maintenanceWindow")}>
      <span data-testid="timeline-maintenance-window">
        {t("timeline.details.maintenanceWindowValue", {
          type: objectTypeText(t, named.object.type),
          name: named.object.name,
          span: windowSpan(
            named.start,
            named.end,
            new Date(now),
            timeZone,
            i18n.resolvedLanguage ?? "en",
          ),
        })}
      </span>
    </Detail>
  );
}

function Detail({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-wrap gap-x-1.5 text-xs">
      <dt className="text-muted-foreground">{term}:</dt>
      <dd className="min-w-0 wrap-anywhere">{children}</dd>
    </div>
  );
}

/** The details of an entry that are not in its text. */
function EntryDetails({ entry }: { entry: TimelineEntry }) {
  const { t } = useTranslation();
  const rows: ReactNode[] = [];
  if (entry.kind === "alerts" && entry.replaced_label) {
    rows.push(
      <Detail key="replaced" term={t("timeline.details.replacedLabel")}>
        <code className="font-mono" data-testid="replaced-label">
          {entry.replaced_label}
        </code>
      </Detail>,
    );
  }
  if ((entry.kind === "status" || entry.kind === "alerts") && entry.label_conflicts?.length) {
    rows.push(
      <Detail key="conflicts" term={t("timeline.details.labelConflicts")}>
        <span className="font-mono">{entry.label_conflicts.join(", ")}</span>
      </Detail>,
    );
  }
  if (entry.kind === "status" && entry.owner !== undefined && entry.event !== "takeover") {
    rows.push(
      <Detail key="owner" term={t("timeline.details.owner")}>
        {userName(t, entry.owner)}
      </Detail>,
    );
  }
  if (entry.kind === "status" && entry.previous_owner !== undefined && entry.event !== "takeover") {
    rows.push(
      <Detail key="previous" term={t("timeline.details.previousOwner")}>
        {userName(t, entry.previous_owner)}
      </Detail>,
    );
  }
  // A skipped action names its chain in the line. A skipped step names it in the details.
  if (
    entry.kind === "escalation" &&
    entry.event === "escalation_step_skipped" &&
    !skippedDirectAction(entry) &&
    (entry.chain ?? null) !== null
  ) {
    rows.push(
      <Detail key="chain" term={t("timeline.details.chain")}>
        <span data-testid="escalation-chain">{entry.chain?.name}</span>
      </Detail>,
    );
  }
  if (entry.kind === "delivery" && entry.mention !== undefined) {
    // A person, or a group or everyone in the chat that a bridge's line of Mentions left out; a template's token has
    // no entry and no event, and the Team mention or everyone of a Page names its Page instead.
    const { user, mention, entry: named, event, reason, page: paged } = entry.mention;
    if (user !== undefined) {
      rows.push(
        <Detail key="mention-person" term={t("timeline.details.mentionPerson")}>
          <span data-testid="mention-person">
            {user.login !== undefined && user.login !== "" ? `@${user.login}` : userName(t, user)}
          </span>
        </Detail>,
      );
    } else if (mention !== undefined) {
      rows.push(
        <Detail key="mention-named" term={t("timeline.details.mentionNamed")}>
          <span data-testid="mention-named">{`@${mention.name}`}</span>
        </Detail>,
      );
    }
    if (paged !== undefined) {
      rows.push(
        <Detail key="mention-page" term={t("timeline.details.mentionPage")}>
          <span data-testid="mention-page">
            {t("timeline.details.mentionPageStep", { number: paged.step, chain: paged.chain_name })}
          </span>
        </Detail>,
      );
    } else {
      rows.push(
        <Detail key="mention-entry" term={t("timeline.details.mentionEntry")}>
          <span data-testid="mention-entry">
            {named === undefined
              ? t("timeline.details.mentionFromTemplate")
              : targetLabel(t, named.target)}
          </span>
        </Detail>,
      );
    }
    if (event !== undefined) {
      rows.push(
        <Detail key="mention-event" term={t("timeline.details.mentionEvent")}>
          <span data-testid="mention-event">{eventName(t, event)}</span>
        </Detail>,
      );
    }
    rows.push(
      <Detail key="mention-reason" term={t("timeline.details.mentionReason")}>
        <span data-testid="mention-reason">{notDeliveredReasonText(t, reason)}</span>
      </Detail>,
    );
  }
  if (entry.kind === "delivery" && entry.error) {
    rows.push(
      <Detail key="error" term={t("timeline.details.error")}>
        {entry.error}
      </Detail>,
    );
  }
  if (
    entry.kind === "system" &&
    entry.maintenance_window !== null &&
    entry.maintenance_window !== undefined
  ) {
    rows.push(<MaintenanceWindowDetail key="maintenance" named={entry.maintenance_window} />);
  }
  // The detail of a fallback_template_used entry is already in its text when it could be read.
  if (
    entry.kind === "system" &&
    entry.detail &&
    !(entry.system_event === "fallback_template_used" && fallbackFailure(entry.detail))
  ) {
    rows.push(
      <Detail key="detail" term={t("timeline.details.detail")}>
        <span className="font-mono">{entry.detail}</span>
      </Detail>,
    );
  }
  const fingerprints =
    entry.kind === "status" || entry.kind === "alerts" ? (entry.fingerprints ?? []) : [];
  return (
    <>
      {entry.kind === "notes" && (
        <p className="text-sm whitespace-pre-wrap wrap-anywhere" data-testid="note-body">
          {entry.note.body}
        </p>
      )}
      {rows.length > 0 && <dl className="flex flex-col gap-0.5">{rows}</dl>}
      {fingerprints.length > 0 && (
        <details className="text-xs">
          <summary className="w-fit cursor-pointer rounded-md text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring">
            {t("timeline.details.fingerprints", { count: fingerprints.length })}
          </summary>
          <ul className="mt-1 flex flex-col gap-0.5">
            {fingerprints.map((f) => (
              <li key={f}>
                <code className="font-mono wrap-anywhere">{f}</code>
              </li>
            ))}
          </ul>
        </details>
      )}
    </>
  );
}

/**
 * The loudness and Mentions an entry carries; a system entry has them only when it records a lifecycle event. "Quiet"
 * shows for lifecycle events only: a delivery event marks only what was Loud.
 */
function soundOf(entry: TimelineEntry): { loud: boolean; quiet: boolean; mentions: string[] } {
  const loud = entry.loudness === "loud";
  const quiet = entry.loudness === "quiet" && entry.kind !== "delivery";
  if (entry.kind === "system") {
    return { loud, quiet, mentions: entry.mentions ?? [] };
  }
  return { loud, quiet, mentions: entry.mentions };
}

export function TimelineItem({
  entry,
  destinationLabel,
}: {
  entry: TimelineEntry;
  /** The full label of a delivery entry's Destination, when the Destinations list shows it. */
  destinationLabel?: string;
}) {
  const { t, i18n } = useTranslation();
  const { dateTime } = useTimeFormat();
  const descriptionId = useId();
  const { loud, quiet, mentions } = soundOf(entry);
  const label = entry.kind === "delivery" ? destinationLabel : undefined;
  return (
    <li
      className="flex min-w-0 flex-col gap-1 border-l-2 py-2 pl-3"
      data-testid="timeline-entry"
      data-kind={entry.kind}
    >
      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
        <time dateTime={entry.at} className="whitespace-nowrap">
          {dateTime(entry.at)}
        </time>
        <span className="wrap-anywhere" data-testid="timeline-actor">
          {actorText(t, entry.actor, entry.kind === "status" ? entry.gateway?.name : undefined)}
        </span>
      </div>
      <p
        className="text-sm font-medium wrap-anywhere"
        data-testid="timeline-text"
        title={label}
        aria-describedby={label === undefined ? undefined : descriptionId}
      >
        <LinkedText
          text={entryText(t, entry, dateTime, i18n.language)}
          named={namedAlertGroup(entry)}
        />
      </p>
      {label !== undefined && (
        <span id={descriptionId} hidden>
          {label}
        </span>
      )}
      {(loud || quiet || mentions.length > 0) && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs">
          {loud && (
            <span
              className="inline-flex items-center gap-1 font-medium text-amber-800 dark:text-amber-300"
              data-testid="timeline-loud"
            >
              <BellRingIcon aria-hidden="true" className="size-3.5" />
              {t("timeline.loud")}
            </span>
          )}
          {quiet && (
            <span className="text-muted-foreground" data-testid="timeline-quiet">
              {t("timeline.quiet")}
            </span>
          )}
          {mentions.length > 0 && (
            <span data-testid="timeline-mentions">
              {t("timeline.mentions", { mentions: mentions.join(", ") })}
            </span>
          )}
        </div>
      )}
      <EntryDetails entry={entry} />
    </li>
  );
}

export function Timeline({ alertGroupId }: { alertGroupId: string }) {
  const { t } = useTranslation();
  const id = useId();
  const [order, setOrder] = useState<"desc" | "asc">("desc");
  const [kinds, setKinds] = useState<TimelineKind[]>([]);
  const params: GetAlertGroupTimelineParams = {
    order,
    kind: kinds.length > 0 ? kinds : undefined,
  };
  const labels = useDestinationLabels();
  const query = useInfiniteQuery({
    queryKey: [...getGetAlertGroupTimelineQueryKey(alertGroupId, params), "pages"],
    queryFn: ({ pageParam, signal }) =>
      getAlertGroupTimeline(alertGroupId, { ...params, cursor: pageParam }, { signal }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });
  const items = useMemo(() => query.data?.pages.flatMap((p) => p.items) ?? [], [query.data]);
  const toggle = (kind: TimelineKind) =>
    setKinds((prev) =>
      prev.includes(kind)
        ? prev.filter((k) => k !== kind)
        : KINDS.filter((k) => k === kind || prev.includes(k)),
    );
  return (
    <Card data-testid="timeline">
      <CardHeader>
        <CardTitle>
          <h2>{t("timeline.title")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
          <div
            role="group"
            aria-label={t("timeline.kindsLabel")}
            className="flex flex-wrap gap-1.5"
          >
            {KINDS.map((kind) => (
              <button
                key={kind}
                type="button"
                aria-pressed={kinds.includes(kind)}
                className={cn(
                  "rounded-full border px-2.5 py-0.5 text-xs font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring",
                  kinds.includes(kind)
                    ? "border-primary bg-primary text-primary-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
                onClick={() => toggle(kind)}
              >
                {kindLabel(t, kind)}
              </button>
            ))}
          </div>
          <div className="flex min-w-0 flex-col gap-1.5">
            <Label htmlFor={`${id}-order`}>{t("timeline.order.label")}</Label>
            <NativeSelect
              id={`${id}-order`}
              value={order}
              onChange={(e) => setOrder(e.target.value === "asc" ? "asc" : "desc")}
            >
              <NativeSelectOption value="desc">{t("timeline.order.newest")}</NativeSelectOption>
              <NativeSelectOption value="asc">{t("timeline.order.oldest")}</NativeSelectOption>
            </NativeSelect>
          </div>
        </div>
        {items.length === 0 ? (
          <p className="py-4 text-sm text-muted-foreground" role="status">
            {query.isPending
              ? t("common.loading")
              : query.error
                ? problemText(t, query.error)
                : t("timeline.empty")}
          </p>
        ) : (
          <ol className="flex flex-col gap-1" aria-label={t("timeline.title")}>
            {items.map((entry) => (
              <TimelineItem
                key={entry.id}
                entry={entry}
                destinationLabel={
                  entry.kind === "delivery" ? labels.get(entry.destination.id)?.full : undefined
                }
              />
            ))}
          </ol>
        )}
        {query.hasNextPage && (
          <div>
            <Button
              variant="outline"
              disabled={query.isFetchingNextPage}
              onClick={() => void query.fetchNextPage()}
            >
              {query.isFetchingNextPage ? t("common.loading") : t("table.loadMore")}
            </Button>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
