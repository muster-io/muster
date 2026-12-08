// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Delivery section of the Alert Group page (C-11.FR-16, FR-10; C-09.FR-14; reference.md, banners): one row per
// Destination with its name, health and delivery state — "Delivered" with a link to the message where the messenger
// gives one, "Pending", "Not delivered: {error}", "Waiting: {Destination} is Broken", "Deleted in the messenger", "Not
// posted: …" (with "resolved during a Maintenance window" where its withheld_reason says so, C-34.FR-17) or "No longer
// updated here" — and the marks "Thread not attached to the Root message", "Possible
// duplicate" and, for a Bridge message past its bridge's edit window, "Past the edit window: updated on the next change
// of status" (C-22.FR-9). The error comes from the messenger and is text only; a link opens in a new tab, and only an
// http or https one. The alert-group hint reads the section again: the dispatcher sends it with every change of the
// Alert Group, and the delivery worker when a delivery ends or starts or stops waiting for a Broken Destination, so
// nothing polls. A Destination shows its name; its full label (D309) is the name's tooltip and accessible description,
// and a Destination the Destinations list does not show keeps its name alone. With destinations:read each row has
// "Requests" (C-23.FR-6, AC-1): what was sent to the Destination for this Alert Group and what came back, in a dialog.
// "Waiting: {Destination} is Broken" and "Not delivered" end with "How to fix": to the recovery of a Broken Destination
// while the Destination is Broken, otherwise to what makes a Destination Broken and what does not.

import { Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { ExternalLinkIcon } from "lucide-react";
import { type ReactNode, useId } from "react";
import { useTranslation } from "react-i18next";

import { useListAlertGroupDeliveries } from "../api/gen/endpoints/alert-groups/alert-groups";
import type { AlertGroupDelivery } from "../api/gen/model";
import { problemText } from "../lib/api";
import { useCan } from "./app-shell";
import { HealthBadge } from "./destination-health";
import { useDestinationLabels } from "./destination-label";
import { DocsLink } from "./docs-link";
import { RequestLogButton } from "./request-log";
import { severityConditionText } from "./route-destinations";
import { teamNameText } from "./team-membership";
import { Card, CardContent, CardHeader, CardTitle } from "./ui/card";
import { cn } from "./ui/utils";

/** An absolute http or https URL, the only kind of link the section opens; anything else is not linked. */
export function safeMessageUrl(url: string | null | undefined): string | undefined {
  if (url === null || url === undefined || url.trim() === "") {
    return undefined;
  }
  try {
    const parsed = new URL(url);
    return parsed.protocol === "http:" || parsed.protocol === "https:" ? parsed.href : undefined;
  } catch {
    return undefined;
  }
}

/** The text of a delivery state; "Delivered" is the link where the messenger gives one. */
export function deliveryStateText(t: TFunction, delivery: AlertGroupDelivery): string {
  switch (delivery.state) {
    case "delivered":
      return t("deliveries.state.delivered");
    case "pending":
      return t("deliveries.state.pending");
    case "not_delivered":
      return delivery.error
        ? t("deliveries.state.notDelivered", { error: delivery.error })
        : t("deliveries.state.notDeliveredNoError");
    case "waiting_for_broken_destination":
      return t("deliveries.state.waiting", { destination: delivery.destination.name });
    case "deleted_in_messenger":
      return t("deliveries.state.deletedInMessenger");
    case "withheld":
      return delivery.withheld_reason === "resolved_in_maintenance"
        ? t("deliveries.state.withheldInMaintenance")
        : t("deliveries.state.withheld");
    default:
      return t("deliveries.state.retired");
  }
}

function State({ delivery }: { delivery: AlertGroupDelivery }) {
  const { t } = useTranslation();
  const text = deliveryStateText(t, delivery);
  const url = delivery.state === "delivered" ? safeMessageUrl(delivery.message_url) : undefined;
  if (url !== undefined) {
    return (
      <a
        href={url}
        target="_blank"
        rel="noopener noreferrer"
        className="inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline focus-visible:underline"
        data-testid="delivery-state"
      >
        {text}
        <ExternalLinkIcon aria-hidden="true" className="size-3.5" />
        <span className="sr-only"> {t("deliveries.newTab")}</span>
      </a>
    );
  }
  const problem = delivery.state === "not_delivered" || delivery.state === "deleted_in_messenger";
  return (
    <span
      className={cn("wrap-anywhere", problem && "text-destructive")}
      data-testid="delivery-state"
    >
      {text}
    </span>
  );
}

function DestinationName({ delivery, label }: { delivery: AlertGroupDelivery; label?: string }) {
  const canRead = useCan("destinations:read");
  const descriptionId = useId();
  const { destination } = delivery;
  const described = label === undefined ? {} : { title: label, "aria-describedby": descriptionId };
  return (
    <>
      {canRead ? (
        <Link
          to="/destinations/$destinationId"
          params={{ destinationId: destination.id }}
          className="font-medium wrap-anywhere text-primary underline-offset-4 hover:underline focus-visible:underline"
          data-testid="delivery-destination"
          {...described}
        >
          {destination.name}
        </Link>
      ) : (
        <span
          className="font-medium wrap-anywhere"
          data-testid="delivery-destination"
          {...described}
        >
          {destination.name}
        </span>
      )}
      {label !== undefined && (
        <span id={descriptionId} hidden>
          {label}
        </span>
      )}
    </>
  );
}

function Mark({ children, testId }: { children: ReactNode; testId: string }) {
  return (
    <span
      className="min-w-0 rounded-md border border-warning/60 bg-warning-surface px-1.5 py-0.5 text-xs wrap-anywhere text-foreground"
      data-testid={testId}
    >
      {children}
    </span>
  );
}

/** By which entries a Destination was reached: "Route" or "Team payments", each with its condition (C-26.FR-3). */
function Entries({ delivery }: { delivery: AlertGroupDelivery }) {
  const { t } = useTranslation();
  if (delivery.entries.length === 0) {
    return null;
  }
  return (
    <div
      className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm text-muted-foreground"
      data-testid="delivery-entries"
    >
      <span>{t("deliveries.entries.label")}:</span>
      <ul className="flex min-w-0 flex-wrap gap-x-3 gap-y-0.5">
        {delivery.entries.map((entry) => (
          <li
            key={`${entry.kind}:${entry.team?.id ?? ""}`}
            className="wrap-anywhere"
            data-testid="delivery-entry"
          >
            <span className="text-foreground">
              {entry.kind === "team" && entry.team != null
                ? t("deliveries.entries.team", { team: teamNameText(t, entry.team) })
                : t("deliveries.entries.route")}
            </span>
            {" · "}
            {severityConditionText(t, entry.severity_condition)}
          </li>
        ))}
      </ul>
    </div>
  );
}

function Row({
  delivery,
  label,
  alertGroupId,
}: {
  delivery: AlertGroupDelivery;
  label?: string;
  alertGroupId: string;
}) {
  const { t } = useTranslation();
  const canRequests = useCan("destinations:read");
  return (
    <li
      className="flex min-w-0 flex-col gap-1 border-t py-2.5 first:border-t-0 first:pt-0 last:pb-0"
      data-testid="delivery-row"
      data-state={delivery.state}
    >
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
        <DestinationName delivery={delivery} label={label} />
        <HealthBadge health={delivery.destination.health} />
        {canRequests && (
          <RequestLogButton
            className="ml-auto"
            scope={{ destination: delivery.destination.id, alert_group: alertGroupId }}
            label={t("requestLog.open")}
            title={t("requestLog.dialogTitle", { name: delivery.destination.name })}
          />
        )}
      </div>
      <Entries delivery={delivery} />
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-sm">
        <State delivery={delivery} />
        {delivery.state === "not_delivered" && (
          <DocsLink
            to={delivery.destination.health.state === "broken" ? "fix.broken" : "fix.not_delivered"}
            kind="how_to_fix"
            about={t("docs.fixes.notDelivered")}
          />
        )}
        {delivery.state === "waiting_for_broken_destination" && (
          <DocsLink to="fix.broken" kind="how_to_fix" about={t("docs.fixes.broken")} />
        )}
        {delivery.thread_not_attached && (
          <Mark testId="delivery-thread-not-attached">{t("deliveries.threadNotAttached")}</Mark>
        )}
        {delivery.possible_duplicate && (
          <Mark testId="delivery-possible-duplicate">{t("deliveries.possibleDuplicate")}</Mark>
        )}
        {delivery.past_edit_window && (
          <Mark testId="delivery-past-edit-window">{t("deliveries.pastEditWindow")}</Mark>
        )}
      </div>
    </li>
  );
}

export function AlertGroupDeliveries({ alertGroupId }: { alertGroupId: string }) {
  const { t } = useTranslation();
  const query = useListAlertGroupDeliveries(alertGroupId);
  const labels = useDestinationLabels();
  const items = query.data?.items ?? [];
  return (
    <Card data-testid="alert-group-deliveries">
      <CardHeader>
        <CardTitle>
          <h2>{t("deliveries.title")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        {query.data === undefined ? (
          <p className="text-sm text-muted-foreground" role="status">
            {query.isError ? problemText(t, query.error) : t("common.loading")}
          </p>
        ) : items.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("deliveries.none")}</p>
        ) : (
          <ul className="flex flex-col" aria-label={t("deliveries.title")}>
            {items.map((d) => (
              <Row
                key={d.destination.id}
                delivery={d}
                label={labels.get(d.destination.id)?.full}
                alertGroupId={alertGroupId}
              />
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
