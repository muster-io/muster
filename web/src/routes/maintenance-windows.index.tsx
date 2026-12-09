// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Maintenance windows (C-34.FR-20): the active, planned and ended windows of the Organization with their object, start,
// end, reason and who opened them, filtered by state and by the kind of object (the search parameters `state` and
// `object_type`). Its entry in the main navigation shows with maintenance:read; a window is opened on the page of its
// Integration, Route or Team, which the list links to. The Guide beside the title opens the page on Maintenance windows.

import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { MaintenanceObjectType, MaintenanceWindowState } from "../api/gen/model";
import { RequirePermission } from "../components/app-shell";
import { PageTitle } from "../components/docs-link";
import { MaintenanceWindowList } from "../components/maintenance-window-list";

const searchSchema = z.object({
  state: z.enum(MaintenanceWindowState).optional().catch(undefined),
  object_type: z.enum(MaintenanceObjectType).optional().catch(undefined),
});

export const Route = createFileRoute("/maintenance-windows/")({
  validateSearch: searchSchema,
  staticData: { shell: true },
  component: MaintenanceWindowsPage,
});

function MaintenanceWindowsPage() {
  const { t } = useTranslation();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  return (
    <RequirePermission permission="maintenance:read">
      <div className="flex min-w-0 flex-col gap-6">
        <div className="flex min-w-0 flex-col gap-1">
          <PageTitle docs="page.maintenance_windows">{t("maintenance.title")}</PageTitle>
          <p className="text-muted-foreground">{t("maintenance.list.hint")}</p>
        </div>
        <MaintenanceWindowList
          search={search}
          onSearch={(next) => void navigate({ search: next, replace: true })}
        />
      </div>
    </RequirePermission>
  );
}
