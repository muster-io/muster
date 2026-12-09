// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The header of the Alert Group page (C-09.FR-14, FR-10): status, #N, title and summary, Severity level, Urgent, the
// Route and the Integrations linked, start and duration, "🔁 Reopened ×N" and, once resolved, who resolved it or the
// system's reason; the Owner, the end of a Snooze ("No end" too) and who set it (C-10.FR-13), a deleted user named
// "(deactivated)"; the badge "Unclaimed" (C-17.FR-3) and the next ack timeout notice or Reminder from next_notice, in
// the user's time zone with the time left on hover (C-17.FR-9); the Teams with the rule that brought each (C-25.FR-6);
// the Guide link beside the title (C-21.FR-11); the Assignees with their Teams, and after an acknowledgement "Acknowledged
// by @ivan · Escalation chains stopped" (C-32.FR-18, C-09.FR-11); while Maintenance windows keep it back, the badge
// "Kept back" and the banner that names them (C-34.FR-20); the mark "→ #{M}" of an attached Alert Group, how many are
// attached to a main one, and "Resolved with #{M}", linked, once a person's resolve of its main Alert Group resolved it
// (C-37.FR-12, FR-13, FR-14). Status and urgency are words, never only a colour. The title and summary come from alert
// labels and annotations, so they show as text only. The list shares the status, the Urgent mark, the badges
// "Unclaimed" and "Kept back", the mark and the count.

import { Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { ArrowLeftIcon, SirenIcon, TriangleAlertIcon } from "lucide-react";
import type { ReactNode } from "react";
import { Trans, useTranslation } from "react-i18next";

import type {
  ActorRef,
  AlertGroup,
  AlertGroupRef,
  AlertGroupStatus,
  Assignee,
  EntityRef,
  NextNotice,
  ResolvedBy,
  UserRef,
} from "../api/gen/model";
import { useTimeFormat } from "../lib/time";
import { KeptBackBadge, KeptBackBanner } from "./alert-group-kept-back";
import { useCan } from "./app-shell";
import { PageTitle } from "./docs-link";
import { reasonLabel, severityLabel } from "./integration-alerts";
import { DateTime, Duration, formatElapsed, useNow } from "./relative-time";
import { TeamsLine, teamNameText } from "./team-membership";
import { cn } from "./ui/utils";

export function statusLabel(t: TFunction, status: AlertGroupStatus): string {
  switch (status) {
    case "firing":
      return t("alertGroups.status.firing");
    case "acknowledged":
      return t("alertGroups.status.acknowledged");
    case "snoozed":
      return t("alertGroups.status.snoozed");
    default:
      return t("alertGroups.status.resolved");
  }
}

const STATUS_TONE: Record<AlertGroupStatus, string> = {
  firing: "border-destructive/40 bg-destructive/10 text-destructive",
  acknowledged: "border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300",
  snoozed: "border-sky-500/40 bg-sky-500/10 text-sky-800 dark:text-sky-300",
  resolved: "border-emerald-600/40 bg-emerald-600/10 text-emerald-800 dark:text-emerald-300",
};

/** The status of an Alert Group as a word on its tone. */
export function StatusBadge({
  status,
  className,
}: {
  status: AlertGroupStatus;
  className?: string;
}) {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "inline-flex items-center rounded-md border px-1.5 py-0.5 text-xs font-medium whitespace-nowrap",
        STATUS_TONE[status],
        className,
      )}
      data-testid="alert-group-status"
    >
      {statusLabel(t, status)}
    </span>
  );
}

/** The Urgent mark: an icon with the word. */
export function UrgentMark({ className }: { className?: string }) {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 text-xs font-semibold whitespace-nowrap text-destructive",
        className,
      )}
      data-testid="urgent-mark"
    >
      <SirenIcon aria-hidden="true" className="size-3.5" />
      {t("alertGroups.urgent")}
    </span>
  );
}

/** The badge of an Unclaimed Alert Group: still firing after every ack timeout notice (C-17.FR-3). */
export function UnclaimedBadge({ className }: { className?: string }) {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/10 px-1.5 py-0.5 text-xs font-medium whitespace-nowrap text-amber-800 dark:text-amber-300",
        className,
      )}
      data-testid="unclaimed-badge"
    >
      <TriangleAlertIcon aria-hidden="true" className="size-3.5" />
      {t("alertGroups.unclaimed")}
    </span>
  );
}

/** The mark of an attached Alert Group, "→ #1287", naming its main Alert Group (C-37.FR-13). */
export function AttachedMark({ main, className }: { main: AlertGroupRef; className?: string }) {
  const { t } = useTranslation();
  return (
    <span
      className={cn("font-mono text-sm whitespace-nowrap text-muted-foreground", className)}
      title={t("alertGroups.attach.markTitle", { number: main.number })}
      data-testid="attached-mark"
    >
      {t("alertGroups.attach.mark", { number: main.number })}
    </span>
  );
}

/** How many Alert Groups are attached to a main one: "2 attached" (C-37.FR-13). */
export function AttachedCount({ count, className }: { count: number; className?: string }) {
  const { t } = useTranslation();
  return (
    <span
      className={cn("text-xs whitespace-nowrap text-muted-foreground", className)}
      data-testid="attached-count"
    >
      {t("alertGroups.attach.count", { count })}
    </span>
  );
}

/** Who resolved an Alert Group: "Resolved by {name}", or "Resolved: {reason}" for the system. */
export function resolutionText(t: TFunction, resolution: ResolvedBy): string {
  if (resolution.by === "user") {
    const actor = resolution.actor;
    if (actor === undefined) {
      return t("alertGroups.resolution.byUnknown");
    }
    const name = actor.deactivated
      ? t("alertGroups.deactivated", { name: actor.name })
      : actor.name;
    return t("alertGroups.resolution.byPerson", { name });
  }
  const code = resolution.reason_code;
  // A deleted Integration is named in the server's text; the other reasons have their own words.
  const reason =
    code === "integration_deleted" || code === null || code === undefined
      ? (resolution.reason ?? reasonLabel(t, code))
      : reasonLabel(t, code);
  return reason
    ? t("alertGroups.resolution.bySystem", { reason })
    : t("alertGroups.resolution.bySystemNoReason");
}

/** A linked entity, or its name when the session may not open it. */
export function EntityLink({
  entity,
  to,
  can,
}: {
  entity: EntityRef;
  to: "/routes/$routeId" | "/integrations/$integrationId";
  can: boolean;
}) {
  if (!can) {
    return <span className="wrap-anywhere">{entity.name}</span>;
  }
  return (
    <Link
      to={to}
      params={to === "/routes/$routeId" ? { routeId: entity.id } : { integrationId: entity.id }}
      className="wrap-anywhere text-primary underline-offset-4 hover:underline focus-visible:underline"
    >
      {entity.name}
    </Link>
  );
}

function Fact({ term, children, testId }: { term: string; children: ReactNode; testId: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5" data-testid={testId}>
      <dt className="text-xs text-muted-foreground">{term}</dt>
      <dd className="min-w-0 text-sm">{children}</dd>
    </div>
  );
}

function actorName(t: TFunction, actor: Pick<ActorRef, "name" | "deactivated">): string {
  return actor.deactivated ? t("alertGroups.deactivated", { name: actor.name }) : actor.name;
}

/** A person as the chains name them: "@ivan", or the name of a person without a login; "(deactivated)" once deleted. */
export function handleText(
  t: TFunction,
  user: Pick<UserRef, "name" | "login" | "deactivated">,
): string {
  const text = user.login !== undefined && user.login !== "" ? `@${user.login}` : user.name;
  return user.deactivated ? t("alertGroups.deactivated", { name: text }) : text;
}

/** An Assignee with their Team: "@ivan (devops)", or "@ivan" when no Team owns the chain. */
export function assigneeText(t: TFunction, assignee: Assignee): string {
  const person = handleText(t, assignee.user);
  return assignee.team === null
    ? person
    : t("alertGroups.assignees.withTeam", { person, team: teamNameText(t, assignee.team) });
}

/** The Assignees of an Alert Group as one line: "@ivan (devops), @petr (payments)". */
export function assigneesText(t: TFunction, assignees: readonly Assignee[]): string {
  return assignees.map((a) => assigneeText(t, a)).join(", ");
}

/** Whether the Alert Group had Escalation chains that are stopped now: an acknowledgement, Snooze or Resolve stopped them. */
export function chainsStopped(group: AlertGroup): boolean {
  return group.escalation_chains.some((c) => c.state === "stopped");
}

/**
 * The Owner and the Snooze of an Alert Group: "Owner: Alice", "Snoozed until …" or "Snoozed with no end", "Snoozed by …".
 * An acknowledged Alert Group whose chains were stopped by it reads "Acknowledged by @ivan · Escalation chains stopped",
 * the Owner without a Team.
 */
function Ownership({ group }: { group: AlertGroup }) {
  const { t } = useTranslation();
  const { dateTime } = useTimeFormat();
  const snoozed = group.status === "snoozed";
  if (group.owner === undefined && !snoozed) {
    return null;
  }
  const stopped = group.status === "acknowledged" && chainsStopped(group);
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
      {group.owner !== undefined && (
        <p className="font-medium wrap-anywhere" data-testid="alert-group-owner">
          {stopped
            ? t("alertGroups.acknowledgedByStopped", {
                name: handleText(t, group.owner),
                stopped: t("alertGroups.chains.stoppedNote"),
              })
            : t("alertGroups.owner", { name: actorName(t, group.owner) })}
        </p>
      )}
      {snoozed && (
        <p className="wrap-anywhere" data-testid="alert-group-snooze">
          {group.snooze_until
            ? t("alertGroups.snoozedUntil", { until: dateTime(group.snooze_until) })
            : t("alertGroups.snoozedNoEnd")}
        </p>
      )}
      {snoozed && group.snoozed_by !== undefined && (
        <p className="text-muted-foreground wrap-anywhere" data-testid="alert-group-snoozed-by">
          {t("alertGroups.snoozedBy", { name: actorName(t, group.snoozed_by) })}
        </p>
      )}
    </div>
  );
}

/** The next notice the server scheduled: "Next ack timeout notice at …" or "Next Reminder at …"; nothing without. */
function NextNoticeLine({ notice }: { notice: NextNotice | undefined }) {
  const { t } = useTranslation();
  const { dateTime } = useTimeFormat();
  const now = useNow();
  if (notice === undefined) {
    return null;
  }
  const time = dateTime(notice.at);
  const left = Math.max(0, Math.round((Date.parse(notice.at) - now) / 1000));
  return (
    <p
      className="text-sm wrap-anywhere"
      data-testid="alert-group-next-notice"
      title={t("alertGroups.nextNotice.in", { duration: formatElapsed(t, left) })}
    >
      {notice.kind === "ack_timeout"
        ? t("alertGroups.nextNotice.ackTimeout", { time })
        : t("alertGroups.nextNotice.reminder", { time })}
    </p>
  );
}

export function AlertGroupHeader({ group }: { group: AlertGroup }) {
  const { t } = useTranslation();
  const canRoutes = useCan("routes:read");
  const canIntegrations = useCan("integrations:read");
  return (
    <header className="flex flex-col gap-4" data-testid="alert-group-header">
      <Link
        to="/alert-groups"
        className="inline-flex w-fit items-center gap-1 rounded-md text-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
      >
        <ArrowLeftIcon aria-hidden="true" className="size-4" />
        {t("alertGroups.page.back")}
      </Link>
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <StatusBadge status={group.status} />
          {group.unclaimed && <UnclaimedBadge />}
          {group.kept_back && <KeptBackBadge />}
          <span
            className="font-mono text-sm text-muted-foreground"
            data-testid="alert-group-number"
          >
            #{group.number}
          </span>
          {group.attached_to !== null && <AttachedMark main={group.attached_to} />}
          {group.attached_count > 0 && <AttachedCount count={group.attached_count} />}
          {group.urgent && <UrgentMark />}
          {group.reopen_count > 0 && (
            <span className="text-sm whitespace-nowrap" data-testid="reopen-count">
              {t("alertGroups.reopened", { value: group.reopen_count })}
            </span>
          )}
        </div>
        <PageTitle docs="page.alert_group" data-testid="alert-group-title">
          {group.title}
        </PageTitle>
        {group.summary && (
          <p className="text-muted-foreground wrap-anywhere" data-testid="alert-group-summary">
            {group.summary}
          </p>
        )}
        <KeptBackBanner group={group} />
        {group.status === "resolved" && group.resolution !== undefined && (
          <p className="text-sm font-medium wrap-anywhere" data-testid="alert-group-resolution">
            {resolutionText(t, group.resolution)}
          </p>
        )}
        {group.status === "resolved" && group.resolved_with !== null && (
          <p className="text-sm wrap-anywhere" data-testid="alert-group-resolved-with">
            <Trans
              i18nKey="alertGroups.resolution.with"
              values={{ number: group.resolved_with.number }}
              components={{
                groupLink: (
                  <Link
                    to="/alert-groups/$alertGroupId"
                    params={{ alertGroupId: group.resolved_with.id }}
                    className="font-medium text-primary underline-offset-4 hover:underline focus-visible:underline"
                  />
                ),
              }}
            />
          </p>
        )}
        <Ownership group={group} />
        {group.assignees.length > 0 && (
          <p className="text-sm wrap-anywhere" data-testid="alert-group-assignees">
            {t("alertGroups.assignees.line", { list: assigneesText(t, group.assignees) })}
          </p>
        )}
        <TeamsLine entries={group.teams} testId="alert-group-teams" />
        <NextNoticeLine notice={group.next_notice} />
      </div>
      <dl className="grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-3 lg:grid-cols-6">
        <Fact term={t("alertGroups.fields.severity")} testId="fact-severity">
          {severityLabel(t, group.severity_level)}
        </Fact>
        <Fact term={t("alertGroups.fields.route")} testId="fact-route">
          <EntityLink entity={group.route} to="/routes/$routeId" can={canRoutes} />
        </Fact>
        <Fact term={t("alertGroups.fields.integrations")} testId="fact-integrations">
          {group.integrations.length === 0 ? (
            <span className="text-muted-foreground">—</span>
          ) : (
            <ul className="flex flex-wrap gap-x-2 gap-y-0.5">
              {group.integrations.map((i) => (
                <li key={i.id} className="min-w-0">
                  <EntityLink entity={i} to="/integrations/$integrationId" can={canIntegrations} />
                </li>
              ))}
            </ul>
          )}
        </Fact>
        <Fact term={t("alertGroups.fields.started")} testId="fact-started">
          <DateTime iso={group.started_at} />
        </Fact>
        <Fact term={t("alertGroups.fields.duration")} testId="fact-duration">
          <Duration start={group.started_at} end={group.resolved_at} />
        </Fact>
        <Fact term={t("alertGroups.fields.alerts")} testId="fact-alerts">
          {t("alertGroups.alertCounts", {
            count: group.firing_alert_count,
            total: group.firing_alert_count + group.resolved_alert_count,
          })}
        </Fact>
      </dl>
    </header>
  );
}
