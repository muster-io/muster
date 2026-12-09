// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The section "Attached Alert Groups" of a main Alert Group's page (C-37.FR-12, C-09.FR-14): each attached Alert Group
// with its number and title linked to its page, its Route, its status, its firing and total Alerts, and "Detach" where
// its allowed_commands offers it, which says under the row why it was refused. One read lists them all: a main Alert
// Group has at most alert_group.attach_max of them. The section reads them again as the live hints name the main Alert
// Group or one of them, so a status that follows the main one shows at once; a main Alert Group without attached ones
// has no section. Titles come from alerts: text only.

import { useIsMutating, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";

import {
  getListAlertGroupAlertsQueryKey,
  getListAlertGroupsQueryKey,
  listAlertGroups,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import type { AlertGroup } from "../api/gen/model";
import { problemText } from "../lib/api";
import { attachedParams, commandKey, useCommand } from "../lib/commands";
import { onHint } from "../lib/live";
import { EntityLink, StatusBadge } from "./alert-group-header";
import { useCan } from "./app-shell";
import { RefusalMessage } from "./command-buttons";
import { Button } from "./ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "./ui/card";

/** "Detach" of one attached Alert Group, with the refusal of its last press under it. */
function DetachButton({ row, mainId }: { row: AlertGroup; mainId: string }) {
  const { t } = useTranslation();
  const detach = useCommand(row.id);
  const busy = useIsMutating({ mutationKey: commandKey(row.id) }) > 0;
  return (
    <div className="flex min-w-0 flex-col items-start gap-1">
      <Button
        variant="outline"
        size="sm"
        disabled={busy}
        aria-busy={busy}
        aria-label={t("alertGroups.attachedSection.detach", { number: row.number })}
        onClick={() => {
          if (!busy) {
            detach.mutate({ command: "detach", main: mainId });
          }
        }}
        data-testid="attached-detach"
      >
        {t("commands.buttons.detach")}
      </Button>
      {detach.isError && (
        <p
          className="text-xs text-destructive wrap-anywhere"
          role="alert"
          data-testid="command-refusal"
        >
          <RefusalMessage error={detach.error} />
        </p>
      )}
    </div>
  );
}

function AttachedRow({ row, mainId }: { row: AlertGroup; mainId: string }) {
  const { t } = useTranslation();
  const canRoutes = useCan("routes:read");
  return (
    <li
      className="flex min-w-0 flex-col gap-1.5 border-t py-2.5 first:border-t-0 sm:flex-row sm:items-start sm:justify-between sm:gap-3"
      data-testid="attached-alert-group"
    >
      <div className="flex min-w-0 flex-col gap-1">
        <Link
          to="/alert-groups/$alertGroupId"
          params={{ alertGroupId: row.id }}
          className="min-w-0 font-medium wrap-anywhere text-foreground underline-offset-4 hover:underline focus-visible:underline"
          data-testid="attached-title"
        >
          <span className="font-mono text-primary">#{row.number}</span> {row.title}
        </Link>
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-sm">
          <StatusBadge status={row.status} />
          <span className="min-w-0 text-muted-foreground" data-testid="attached-route">
            <EntityLink entity={row.route} to="/routes/$routeId" can={canRoutes} />
          </span>
          <span className="whitespace-nowrap" data-testid="attached-alerts">
            {t("alertGroups.alertCounts", {
              count: row.firing_alert_count,
              total: row.firing_alert_count + row.resolved_alert_count,
            })}
          </span>
        </div>
      </div>
      {row.allowed_commands.includes("detach") && <DetachButton row={row} mainId={mainId} />}
    </li>
  );
}

/** The section of the Alert Groups attached to a main one; nothing while none is attached. */
export function AttachedAlertGroups({
  group,
}: {
  group: Pick<AlertGroup, "id" | "attached_count">;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const params = attachedParams(group.id);
  const shown = group.attached_count > 0;
  const query = useQuery({
    queryKey: getListAlertGroupsQueryKey(params),
    queryFn: ({ signal }) => listAlertGroups(params, { signal }),
    enabled: shown,
  });
  const items = query.data?.items ?? [];
  // The hint listener outlives renders: it reads the shown rows through a ref.
  const ids = useRef(new Set<string>());
  useEffect(() => {
    ids.current = new Set(items.map((g) => g.id));
  });
  useEffect(() => {
    if (!shown) {
      return undefined;
    }
    return onHint("alert-group", (id) => {
      if (id === group.id || (id !== null && ids.current.has(id))) {
        void queryClient.invalidateQueries({
          queryKey: getListAlertGroupsQueryKey(attachedParams(group.id)),
        });
        void queryClient.invalidateQueries({
          queryKey: getListAlertGroupAlertsQueryKey(group.id),
        });
      }
    });
  }, [shown, group.id, queryClient]);
  // A count read before the last Detach may still say one is attached: a read that found none shows no section.
  if (!shown || (query.isSuccess && items.length === 0)) {
    return null;
  }
  return (
    <Card data-testid="attached-alert-groups">
      <CardHeader>
        <CardTitle>
          <h2>{t("alertGroups.attachedSection.title")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        {items.length === 0 ? (
          <p className="text-sm text-muted-foreground" role="status">
            {query.isPending ? t("common.loading") : problemText(t, query.error)}
          </p>
        ) : (
          <ul className="flex min-w-0 flex-col" aria-label={t("alertGroups.attachedSection.title")}>
            {items.map((row) => (
              <AttachedRow key={row.id} row={row} mainId={group.id} />
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
