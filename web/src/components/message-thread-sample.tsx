// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";

import {
  getAlertGroupTimeline,
  getGetAlertGroupTimelineQueryKey,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import type { PreviewThreadEvent } from "../api/gen/model";
import type { Sample } from "../lib/message-profile-state";
import { allPages, profileReadData } from "../lib/message-profiles";
import { useTimeFormat } from "../lib/time";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

export function useThreadEntries(value: Sample, enabled: boolean, canReadDestinations: boolean) {
  const allowed =
    enabled &&
    !!value.groupId &&
    !!value.event &&
    value.event !== "republication" &&
    (value.event !== "paged" || canReadDestinations);
  const read = useQuery({
    queryKey: [...getGetAlertGroupTimelineQueryKey(value.groupId), "thread-preview"],
    queryFn: ({ signal }) =>
      allPages((cursor) =>
        getAlertGroupTimeline(value.groupId, { limit: 500, cursor }, { signal }),
      ),
    enabled: allowed,
    retry: false,
    gcTime: 0,
  });
  const entries = allowed
    ? (profileReadData(read)?.items ?? []).filter((item) => {
        if (!("event" in item) || item.event !== value.event || !item.id.startsWith("TE"))
          return false;
        // Only a Page by Mention has a Thread reply in the selected messenger.
        return (
          item.event !== "paged" ||
          (item.kind === "escalation" &&
            item.page_kind !== "direct_message" &&
            !item.gateway &&
            item.destination_types?.includes(value.channel))
        );
      })
    : [];
  return {
    entries,
    error: allowed && read.error,
    missing: !!value.entry && !entries.some((item) => item.id === value.entry),
  };
}

export function threadEventOptions(t: TFunction): [PreviewThreadEvent, string][] {
  // Match messages.ThreadSupported. Most Lifecycle events never send a reply.
  return [
    ["alerts_added", t("profileLayers.added")],
    ["alert_replaced", t("timeline.events.alertReplaced")],
    ["ack_timeout", t("routes.message.ackTimeoutNotice")],
    ["unacknowledged", t("timeline.events.unacknowledged")],
    ["notices_missed", t("profileLayers.missed")],
    ["maintenance_ended", t("profileLayers.maintenance")],
    ["reminder", t("profileLayers.reminder")],
    ["attached", t("profileLayers.attached")],
    ["detached", t("profileLayers.detached")],
    ["reopened", t("timeline.events.reopened")],
    ["takeover", t("profileLayers.takeover")],
    ["snooze_ended", t("timeline.events.snoozeEnded")],
    ["urgency_raised", t("timeline.events.urgencyRaised")],
    ["resolved", t("timeline.events.resolved")],
    ["unclaimed", t("timeline.events.unclaimed")],
    ["auto_unacknowledged", t("timeline.events.autoUnacknowledged")],
    ["paged", t("profileLayers.paged")],
    ["republication", t("profileLayers.pointer")],
  ];
}

export function MessageThreadSample({
  value,
  onChange,
  timeline,
}: {
  value: Sample;
  onChange: (sample: Sample) => void;
  timeline: ReturnType<typeof useThreadEntries>;
}) {
  const { t } = useTranslation();
  const { dateTime } = useTimeFormat();
  const options = threadEventOptions(t);
  return (
    <>
      <div className="grid min-w-0 gap-1">
        <Label htmlFor="thread-event">{t("profileLayers.event")}</Label>
        <NativeSelect
          id="thread-event"
          className="w-full min-w-0"
          value={value.event}
          onChange={(event) => {
            const selected = options.find(([key]) => key === event.target.value);
            if (selected) onChange({ ...value, event: selected[0], entry: undefined });
          }}
        >
          {options.map(([key, label]) => (
            <NativeSelectOption key={key} value={key}>
              {label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>
      {(timeline.entries.length > 0 || timeline.missing) && (
        <div className="grid min-w-0 gap-1">
          <Label htmlFor="thread-entry">{t("profileLayers.entry")}</Label>
          <NativeSelect
            id="thread-entry"
            className="w-full min-w-0"
            value={value.entry ?? ""}
            aria-invalid={timeline.missing}
            onChange={(event) => onChange({ ...value, entry: event.target.value || undefined })}
          >
            <NativeSelectOption value="">{t("profileLayers.current")}</NativeSelectOption>
            {timeline.missing && (
              <NativeSelectOption disabled value={value.entry}>
                {t("profileEditor.unavailable")}
              </NativeSelectOption>
            )}
            {timeline.entries.map((item) => (
              <NativeSelectOption key={item.id} value={item.id}>
                {dateTime(item.at)} · {item.id}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
      )}
    </>
  );
}
