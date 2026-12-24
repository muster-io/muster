// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";

import { useListAlertGroups } from "../api/gen/endpoints/alert-groups/alert-groups";
import {
  getListDestinationsQueryKey,
  listDestinations,
} from "../api/gen/endpoints/destinations/destinations";
import type { Route } from "../api/gen/model";
import { problemText } from "../lib/api";
import type { Channel, Sample } from "../lib/message-profile-state";
import { allPages, profileReadData } from "../lib/message-profiles";
import { useCan } from "./app-shell";
import { PREVIEW_GROUPS, keepsDetails, offerText } from "./message-layout-group-picker";
import { languageName } from "./route-policy-message";
import { MarkupTabs, type PreviewFormat } from "./template-preview";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

const channels: Record<PreviewFormat, Channel> = {
  markdown: "mattermost",
  mrkdwn: "slack",
  html: "telegram",
  commonmark: "bridge",
};
export const formats: Record<Channel, PreviewFormat> = {
  mattermost: "markdown",
  slack: "mrkdwn",
  telegram: "html",
  bridge: "commonmark",
};

export function useProfileSample(enabled: boolean, sample: Sample, route?: Route) {
  const canReadGroups = useCan("alert-groups:read");
  const canReadAlerts = useCan("alerts:read");
  const canReadDestinations = useCan("destinations:read");
  const groupsAllowed = enabled && canReadGroups && canReadAlerts;
  const targetsAllowed = enabled && canReadDestinations;
  const recent = useListAlertGroups(
    {
      ...(route && { route: [route.id] }),
      status: ["firing", "acknowledged", "snoozed", "resolved"],
      sort: "-started_at",
      limit: PREVIEW_GROUPS,
    },
    { query: { enabled: groupsAllowed, retry: false } },
  );
  const targets = useQuery({
    queryKey: [...getListDestinationsQueryKey(), "profile-editor"],
    queryFn: ({ signal }) =>
      allPages((cursor) => listDestinations({ limit: 500, cursor }, { signal })),
    enabled: targetsAllowed && !route,
    retry: false,
  });
  const groups = groupsAllowed
    ? (profileReadData(recent)?.items ?? []).filter((g) => keepsDetails(g, undefined))
    : [];
  const choices = route ? route.destinations : profileReadData(targets)?.items;
  const destinations = targetsAllowed
    ? (choices ?? []).filter((target) => target.type === sample.channel)
    : [];
  const destination = destinations.find((target) => target.id === sample.destinationId);
  const groupMissing = !!sample.groupId && !groups.some((group) => group.id === sample.groupId);
  const targetMissing = !!sample.destinationId && !destination;
  return {
    groupsAllowed,
    targetsAllowed,
    groups,
    destinations,
    destination,
    groupMissing,
    targetMissing,
    available: enabled && !groupMissing && !targetMissing,
    error: (groupsAllowed && recent.error) || (targetsAllowed && !route && targets.error),
  };
}

export function MessageProfileSample({
  value,
  onChange,
  choices,
}: {
  value: Sample;
  onChange: (sample: Sample) => void;
  choices: ReturnType<typeof useProfileSample>;
}) {
  const { t } = useTranslation();
  return (
    <>
      <MarkupTabs
        id="profile-channel"
        panelId="profile-output"
        value={formats[value.channel]}
        onChange={(format) => {
          const channel = channels[format];
          if (channel !== value.channel) onChange({ ...value, channel, destinationId: "" });
        }}
      />
      <div className="grid min-w-0 gap-3">
        <div className="grid min-w-0 gap-1">
          <Label htmlFor="profile-language">{t("routes.message.language")}</Label>
          <NativeSelect
            id="profile-language"
            className="w-full min-w-0"
            value={value.language}
            onChange={(event) =>
              onChange({ ...value, language: event.target.value === "ru" ? "ru" : "en" })
            }
          >
            {(["en", "ru"] as const).map((language) => (
              <NativeSelectOption key={language} value={language}>
                {languageName(language)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        {(choices.groupsAllowed || choices.groupMissing) && (
          <div className="grid min-w-0 gap-1">
            <Label htmlFor="profile-group">{t("profileEditor.sample")}</Label>
            <NativeSelect
              id="profile-group"
              className="w-full min-w-0"
              value={value.groupId}
              aria-invalid={choices.groupMissing}
              onChange={(event) => onChange({ ...value, groupId: event.target.value })}
            >
              <NativeSelectOption value="">
                {t("routes.messageLayout.preview.example")}
              </NativeSelectOption>
              {choices.groupMissing && (
                <NativeSelectOption disabled value={value.groupId}>
                  {t("profileEditor.unavailable")}
                </NativeSelectOption>
              )}
              {choices.groups.map((group) => (
                <NativeSelectOption key={group.id} value={group.id}>
                  {offerText(t, group)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
        )}
        {(choices.targetsAllowed || choices.targetMissing) && (
          <div className="grid min-w-0 gap-1">
            <Label htmlFor="profile-target">{t("profileEditor.destination")}</Label>
            <NativeSelect
              id="profile-target"
              className="w-full min-w-0"
              value={value.destinationId}
              aria-invalid={choices.targetMissing}
              onChange={(event) => onChange({ ...value, destinationId: event.target.value })}
            >
              <NativeSelectOption value="">{t("profileEditor.noDestination")}</NativeSelectOption>
              {choices.targetMissing && (
                <NativeSelectOption disabled value={value.destinationId}>
                  {t("profileEditor.unavailable")}
                </NativeSelectOption>
              )}
              {choices.destinations.map((target) => (
                <NativeSelectOption key={target.id} value={target.id}>
                  {target.name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
        )}
        {choices.error && (
          <p role="alert" className="text-sm text-destructive">
            {problemText(t, choices.error)}
          </p>
        )}
      </div>
    </>
  );
}
