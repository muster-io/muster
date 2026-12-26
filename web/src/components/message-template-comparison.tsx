// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useEffect, useId } from "react";
import { useTranslation } from "react-i18next";

import { previewMessageProfile } from "../api/gen/endpoints/message-profiles/message-profiles";
import { previewTemplate } from "../api/gen/endpoints/templates/templates";
import type { MessageProfile, Route } from "../api/gen/model";
import { DestinationChanged, draftResponse } from "../lib/message-profile-requests";
import type { EditorDraft, Sample } from "../lib/message-profile-state";
import { comparisonRequests, type Slot } from "../lib/message-template-transfer";
import { profileText } from "./message-profile-markup";
import { previewOutput, ProfileIssues } from "./message-profile-preview";

interface Props {
  profile: MessageProfile;
  route: Route;
  slot: Slot;
  sample: Sample;
  draft: EditorDraft;
  onDestinationChanged: () => void;
  children: ReactNode;
}

export function MessageTemplateComparison({
  profile,
  route,
  slot,
  sample,
  draft,
  onDestinationChanged,
  children,
}: Props) {
  const { t } = useTranslation();
  const id = useId();
  const pair = comparisonRequests(profile, route, draft, slot, sample);
  const result = useQuery({
    queryKey: ["template-transfer", id, pair],
    queryFn: ({ signal }) =>
      draftResponse(
        pair.next,
        signal,
        Promise.all([
          previewTemplate(pair.old, { signal }),
          previewMessageProfile(pair.next, { signal }),
        ]),
      ),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  useEffect(() => {
    if (result.error instanceof DestinationChanged) onDestinationChanged();
  }, [result.error, onDestinationChanged]);
  if (result.error instanceof DestinationChanged) return null;
  if (result.isError) return <ProfileIssues error={result.error} />;
  if (!result.isSuccess || result.isFetching) return <p role="status">{t("common.loading")}</p>;
  const [old, next] = result.data;
  const expected = sample.groupId ? "alert_group" : "example";
  const valid =
    old.valid &&
    !!old.output &&
    old.format === pair.old.format &&
    next.format === pair.old.format &&
    old.sample === expected &&
    next.sample === expected &&
    next.profile_etag === profile.etag &&
    (!sample.groupId || next.route_etag === route.etag) &&
    !next.diagnostics.some((item) => item.stage === "render") &&
    !next.sections.some(
      (item) => item.template?.substituted || item.diagnostic === "template_execution_failed",
    ) &&
    (slot === "ack_timeout_notice"
      ? next.thread_event?.kind === "ack_timeout" && !next.thread_event.degraded
      : next.sections.some(
          (item) =>
            item.template &&
            item.status === "rendered" &&
            next.blocks.some(
              (block) =>
                block.id === item.id &&
                block.settings.template === pair.old.template &&
                block.kind === (slot === "line" ? "alerts" : "custom_text"),
            ),
        ));
  const kind = slot === "line" ? "alerts" : "custom_text";
  return (
    <>
      <p className="text-xs text-muted-foreground">
        {sample.groupId || t("routes.messageLayout.preview.example")} · {pair.old.format} ·{" "}
        {sample.language}
      </p>
      <div className="grid min-w-0 gap-3 sm:grid-cols-2" data-testid="template-comparison">
        <div className="grid min-w-0 content-start gap-1">
          <h3 className="font-medium">{t("templateTransfer.before")}</h3>
          <div
            className="rounded-lg bg-muted p-3 wrap-anywhere whitespace-pre-wrap"
            data-testid="transfer-before"
          >
            {old.format && old.output && profileText(old.format, kind, old.output)}
          </div>
        </div>
        <div className="grid min-w-0 content-start gap-1">
          <h3 className="font-medium">{t("templateTransfer.after")}</h3>
          <div
            className="rounded-lg bg-muted p-3 wrap-anywhere whitespace-pre-wrap"
            data-testid="transfer-after"
          >
            {profileText(next.format, kind, previewOutput(next))}
          </div>
        </div>
      </div>
      {valid ? (
        children
      ) : (
        <p role="alert" className="text-destructive">
          {t("templateTransfer.unavailable")}
        </p>
      )}
    </>
  );
}
