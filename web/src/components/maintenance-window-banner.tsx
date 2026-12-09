// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The banner of an Integration, a Route or a Team in maintenance (C-34.FR-20, reference.md "Banners, warnings and
// notices"): "In a Maintenance window until {time}: {N} Alert Groups kept back." from the active windows the read of the
// object names and the number of Alert Groups they keep back, each counted once. The time is the latest end of those
// windows, in the time zone of the profile, with its date when it is not today. Nothing shows while no window is active.
// The page keeps the read current: the section of its windows reads the object again on the live hints of its Alert
// Groups and its windows.

import { WrenchIcon } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { ObjectMaintenance } from "../api/gen/model";
import { maintenanceUntil, windowTime } from "../lib/maintenance";
import { useTimeFormat } from "../lib/time";
import { useNow } from "./relative-time";

export function MaintenanceWindowBanner({
  maintenance,
}: {
  /** The maintenance the read of the object names; undefined without maintenance:read. */
  maintenance: ObjectMaintenance | undefined;
}) {
  const { t, i18n } = useTranslation();
  const { timeZone } = useTimeFormat();
  const now = useNow();
  const until = maintenance === undefined ? undefined : maintenanceUntil(maintenance.windows);
  if (maintenance === undefined || until === undefined) {
    return null;
  }
  return (
    <p
      className="flex items-start gap-2 rounded-lg border border-warning/60 bg-warning-surface px-3 py-2 text-sm break-words text-foreground"
      role="status"
      data-testid="maintenance-banner"
    >
      <WrenchIcon
        aria-hidden="true"
        className="mt-0.5 size-4 shrink-0 text-amber-700 dark:text-warning"
      />
      <span className="min-w-0">
        {t("maintenance.banner", {
          time: windowTime(until, new Date(now), timeZone, i18n.resolvedLanguage ?? "en"),
          count: maintenance.kept_back_count,
        })}
      </span>
    </p>
  );
}
