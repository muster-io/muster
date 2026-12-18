// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// An Alert Group's page (C-09.FR-14, FR-10, FR-16, FR-20, FR-24; C-10.FR-1, FR-8; C-12.FR-9; C-11.FR-16; C-17.FR-3;
// C-37.FR-12): the header first, its Links under it, the notice of an attached Alert Group with "Detach", then the
// Command buttons, its running Escalation chains (C-32.FR-18), its notices ("⚠ Nobody has taken this" while the Alert
// Group is Unclaimed), the section of the Alert Groups attached to a main one, its Alerts (alerts:read) with theirs,
// its Timeline and the Note box; beside them on a desktop, below them on a phone, the delivery state per Destination,
// its labels and annotations and the previous Alert Groups with the same key. Live hints read each part again as the
// Alert Group changes. Once its details were removed by retention, the page shows the summary and the notice, and no
// Alerts. A newer open Alert Group of the same key is a link in place of Unresolve, not a notice.

import { createFileRoute } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { useGetAlertGroup } from "../api/gen/endpoints/alert-groups/alert-groups";
import { AlertGroupAlerts } from "../components/alert-group-alerts";
import { AlertGroupChains } from "../components/alert-group-chains";
import { AlertGroupDeliveries } from "../components/alert-group-deliveries";
import { AlertGroupHeader } from "../components/alert-group-header";
import { AlertGroupLinks } from "../components/alert-group-links";
import { AlertGroupLabels } from "../components/alert-group-labels";
import { AlertGroupNotices, AttachedNotice } from "../components/alert-group-notices";
import { RequirePermission, useCan } from "../components/app-shell";
import { AttachedAlertGroups } from "../components/attached-alert-groups";
import { CommandButtons } from "../components/command-buttons";
import { NoteBox } from "../components/note-box";
import { RelatedAlertGroups } from "../components/related-alert-groups";
import { Timeline } from "../components/timeline";
import { problemText } from "../lib/api";

export const Route = createFileRoute("/alert-groups/$alertGroupId")({
  staticData: { shell: true },
  component: AlertGroupPage,
});

function AlertGroupView({ alertGroupId }: { alertGroupId: string }) {
  const { t } = useTranslation();
  const canAlerts = useCan("alerts:read");
  const query = useGetAlertGroup(alertGroupId);
  const group = query.data;
  if (group === undefined) {
    return (
      <p className="text-sm text-muted-foreground" role="status">
        {query.isError ? problemText(t, query.error) : t("common.loading")}
      </p>
    );
  }
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <AlertGroupHeader group={group} />
      <AlertGroupLinks links={group.links} />
      <AttachedNotice group={group} />
      <CommandButtons group={group} />
      <AlertGroupChains chains={group.escalation_chains} />
      <AlertGroupNotices
        notices={(group.notices ?? []).filter((n) => n.kind !== "newer_alert_group_exists")}
        unclaimed={group.unclaimed}
      />
      <div className="grid min-w-0 grid-cols-1 gap-6 lg:grid-cols-3">
        <div className="flex min-w-0 flex-col gap-6 lg:col-span-2">
          <AttachedAlertGroups group={group} />
          {canAlerts && !group.details_removed && <AlertGroupAlerts alertGroupId={group.id} />}
          <Timeline alertGroupId={group.id} />
          {group.allowed_commands.includes("add_note") && <NoteBox alertGroupId={group.id} />}
        </div>
        <div className="flex min-w-0 flex-col gap-6">
          {!group.details_removed && <AlertGroupDeliveries alertGroupId={group.id} />}
          <AlertGroupLabels group={group} />
          <RelatedAlertGroups alertGroupId={group.id} />
        </div>
      </div>
    </div>
  );
}

function AlertGroupPage() {
  const { alertGroupId } = Route.useParams();
  return (
    <RequirePermission permission="alert-groups:read">
      <AlertGroupView alertGroupId={alertGroupId} />
    </RequirePermission>
  );
}
