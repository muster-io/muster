// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Home page (C-27.FR-9): the page the logo leads to and the one signing in lands on. It has no entry in
// the main navigation. It shows "I am an Assignee" (C-32.FR-18), the Alert Groups an Escalation chain Paged the signed-in
// User about, "On call now", and then the dashboard (C-40.FR-1) for everyone who reads Alert Groups, whose period and
// filters live in the URL of this page, so that a view is a link; without them it shows the last 7 days without
// filters. The Alert Group list stays at /alert-groups.

import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { useCan } from "../components/app-shell";
import { HomeDashboard } from "../components/home-dashboard";
import { IAmAnAssigneeSection } from "../components/i-am-an-assignee";
import { OnCallNowSection } from "../components/on-call-now";
import { periodFilterSearchSchema } from "../lib/statistics-search";

export const Route = createFileRoute("/")({
  validateSearch: periodFilterSearchSchema,
  staticData: { shell: true },
  component: HomePage,
});

function HomePage() {
  const { t } = useTranslation();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const canSchedules = useCan("schedules:read");
  const canAlertGroups = useCan("alert-groups:read");
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <h1 className="text-2xl font-semibold tracking-tight">{t("home.title")}</h1>
      {canAlertGroups && <IAmAnAssigneeSection />}
      {canSchedules && <OnCallNowSection />}
      {canAlertGroups && (
        <HomeDashboard
          search={search}
          onChange={(patch) =>
            void navigate({ search: (prev) => ({ ...prev, ...patch }), replace: true })
          }
        />
      )}
    </div>
  );
}
