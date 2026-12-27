// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useState } from "react";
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
import { markup } from "../lib/message-template-transfer";
import { useCan } from "./app-shell";
import { PREVIEW_GROUPS, keepsDetails, offerText } from "./message-layout-group-picker";
import { MessageThreadSample, useThreadEntries } from "./message-thread-sample";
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
export const formats = markup;

export function useProfileSample(enabled: boolean, sample: Sample, route?: Route, original = true) {
  const canReadGroups = useCan("alert-groups:read");
  const canReadAlerts = useCan("alerts:read");
  const canReadDestinations = useCan("destinations:read");
  const groupsAllowed = original && enabled && canReadGroups && canReadAlerts;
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
  // Route references have no Destination ETag. Use the same versioned
  // choices for a profile on its own and for a Route's allowed targets.
  const targets = useQuery({
    queryKey: [...getListDestinationsQueryKey(), "profile-editor", route?.id],
    queryFn: ({ signal }) =>
      allPages((cursor) => listDestinations({ limit: 500, route: route?.id, cursor }, { signal })),
    enabled: targetsAllowed,
    retry: false,
  });
  const { refetch } = targets;
  useEffect(() => {
    if (targetsAllowed && sample.destinationId === null) void refetch();
  }, [sample.destinationId, targetsAllowed, refetch]);
  const groups = groupsAllowed
    ? (profileReadData(recent)?.items ?? []).filter((g) => keepsDetails(g, undefined))
    : [];
  const refreshing = sample.destinationId === null && targets.isFetching;
  const choices = refreshing ? undefined : profileReadData(targets)?.items;
  const destinations = targetsAllowed
    ? (choices ?? [])
        .filter((target) => target.type !== "webhook")
        .filter((target) => target.type === sample.channel && target.etag)
    : [];
  const destination = destinations.find(
    (target) => target.id === sample.destinationId && target.etag === sample.destinationEtag,
  );
  const groupMissing =
    original && !!sample.groupId && !groups.some((group) => group.id === sample.groupId);
  const targetMissing = sample.destinationId !== "" && !destination && !targets.isLoading;
  const timeline = useThreadEntries(sample, groupsAllowed && !groupMissing, canReadDestinations);
  return {
    timeline,
    groupsAllowed,
    targetsAllowed,
    groups,
    destinations,
    destination,
    groupMissing,
    targetMissing,
    available:
      enabled &&
      !groupMissing &&
      (sample.destinationId === "" || !!destination) &&
      (!original || !timeline.missing),
    error: (groupsAllowed && recent.error) || (targetsAllowed && targets.error) || timeline.error,
  };
}

interface SampleProps {
  value: Sample;
  onChange: (sample: Sample) => void;
  choices: ReturnType<typeof useProfileSample>;
}

export function ProfileDestination({ id, value, onChange, choices }: SampleProps & { id: string }) {
  const { t } = useTranslation();
  const [markedOnly, setMarkedOnly] = useState(false);
  const marked = choices.destinations.filter((target) => target.is_test);
  const filtered = markedOnly && (!choices.destination || choices.destination.is_test === true);
  return (
    <div className="grid min-w-0 gap-1">
      <Label htmlFor={id}>{t("profileEditor.destination")}</Label>
      <NativeSelect
        id={id}
        className="w-full min-w-0"
        value={value.destinationId ?? "changed"}
        aria-invalid={choices.targetMissing}
        onChange={(event) => {
          const destinationId = event.target.value;
          const target = choices.destinations.find((item) => item.id === destinationId);
          onChange({ ...value, destinationId, destinationEtag: target?.etag });
        }}
      >
        <NativeSelectOption value="">{t("profileEditor.noDestination")}</NativeSelectOption>
        {choices.targetMissing && (
          <NativeSelectOption disabled value="changed">
            {t("profileEditor.unavailable")}
          </NativeSelectOption>
        )}
        {(filtered ? marked : choices.destinations).map((target) => (
          <NativeSelectOption key={target.id} value={target.id}>
            {target.is_test ? t("messageTests.marked", { name: target.name }) : target.name}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {(marked.length > 0 || filtered) && (
        <Label className="mt-1" htmlFor={id + "-marked"}>
          <input
            type="checkbox"
            id={id + "-marked"}
            className="size-4 shrink-0 accent-primary"
            checked={filtered}
            onChange={(e) => {
              setMarkedOnly(e.target.checked);
              if (e.target.checked && choices.destination && !choices.destination.is_test)
                onChange({ ...value, destinationId: "", destinationEtag: undefined });
            }}
          />
          {t("messageTests.filter")}
        </Label>
      )}
      {choices.targetMissing && (
        <p role="alert" className="text-sm text-destructive">
          {t("profileEditor.destinationChanged")}
        </p>
      )}
    </div>
  );
}

export function MessageProfileSample({
  value,
  onChange,
  choices,
  original,
  children,
}: SampleProps & {
  original: boolean;
  children: ReactNode;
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
          if (channel !== value.channel)
            onChange({
              ...value,
              channel,
              destinationId: "",
              destinationEtag: undefined,
              entry: undefined,
            });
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
        {children}
        {(choices.groupsAllowed || choices.groupMissing) && (
          <div className="grid min-w-0 gap-1">
            <Label htmlFor="profile-group">{t("profileEditor.sample")}</Label>
            <NativeSelect
              id="profile-group"
              className="w-full min-w-0"
              value={value.groupId}
              aria-invalid={choices.groupMissing}
              onChange={(event) =>
                onChange({ ...value, groupId: event.target.value, entry: undefined })
              }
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
          <ProfileDestination
            id="profile-target"
            value={value}
            onChange={onChange}
            choices={choices}
          />
        )}
        {original && value.event && (
          <MessageThreadSample timeline={choices.timeline} value={value} onChange={onChange} />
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
