// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { Fragment, useId, useState } from "react";
import { useTranslation } from "react-i18next";

import { previewMessageProfile } from "../api/gen/endpoints/message-profiles/message-profiles";
import type {
  MessageProfileDraft,
  MessageProfilePreview as Result,
  ProfilePreviewSection,
} from "../api/gen/model";
import { fieldErrorText, isApiError, isStale } from "../lib/api";
import { draftResponse, ProfileOffline } from "../lib/message-profile-requests";
import { blockName, profileProblem, profileUnsupported } from "../lib/message-profiles";
import { statusLabel } from "./alert-group-header";
import { MessagePreviewPayload } from "./message-preview-payload";
import { profileText } from "./message-profile-markup";
import { threadEventOptions } from "./message-thread-sample";
import { PREVIEW_DELAY_MS, useDebounced } from "./template-preview";
import { cn } from "./ui/utils";

export function useProfilePreview(draft: MessageProfileDraft, enabled: boolean, scope?: unknown) {
  const instance = useId();
  // A 412 belongs to the parents of this preview. The server can accept a
  // save and reject the old preview before the new ETag reaches the editor.
  // A 501 still stops the operation for the lifetime of the editor.
  const version = JSON.stringify([
    draft.profile_id,
    draft.profile_etag,
    draft.route_id,
    draft.route_etag,
  ]);
  const [failure, setFailure] = useState<{ version: string; error: Error }>();
  const stopped =
    failure && (failure.version === version || profileUnsupported(failure.error))
      ? failure.error
      : undefined;
  // A → B → A must not reuse A's pending request, cached result or error,
  // even if B was invalid or never made it through the debounce. Avoid
  // putting pasted data or private draft values in query keys.
  const identity = JSON.stringify([enabled, scope, draft]);
  const [seen, setSeen] = useState({ identity, revision: 0 });
  const revision = seen.identity === identity ? seen.revision : seen.revision + 1;
  if (revision !== seen.revision) setSeen({ identity, revision });
  const settled = useDebounced(revision, String(revision), PREVIEW_DELAY_MS);
  const current = enabled && revision === settled;
  const preview = useQuery({
    queryKey: ["message-profile-preview", instance, revision],
    queryFn: ({ signal }) => draftResponse(draft, signal, previewMessageProfile(draft, { signal })),
    enabled: current && !stopped,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    gcTime: 0,
  });
  const error = preview.error;
  if (current && !stopped && error && (isStale(error) || profileUnsupported(error))) {
    setFailure({ version, error });
  }
  return {
    result:
      current && !stopped && preview.isSuccess && !preview.isFetching ? preview.data : undefined,
    error: stopped ?? (current ? preview.error : null),
  };
}

export function ProfileIssues({ error }: { error: unknown }) {
  const { t } = useTranslation();
  if (!isApiError(error) || !error.errors?.length) {
    return (
      <p role="alert" className="text-sm text-destructive">
        {error instanceof ProfileOffline ? t("profileEditor.offline") : profileProblem(t, error)}
      </p>
    );
  }
  return (
    <ul role="alert" className="grid gap-1 text-sm wrap-anywhere text-destructive">
      {error.errors.map((item, index) => (
        <li key={index}>
          <code>{item.pointer}</code> {fieldErrorText(t, item.code)}
        </li>
      ))}
    </ul>
  );
}

function unavailable(t: TFunction, section: ProfilePreviewSection) {
  if (section.status === "hidden") return t("messageProfiles.hidden");
  if (section.status === "empty") return t("profileEditor.empty");
  return t("profileEditor.unavailable");
}

function budgetText(t: TFunction, result: Result) {
  const { used, limit, unit } = result.budget;
  const values = { used, limit };
  if (unit === "longest_section") return t("profileEditor.longest", values);
  if (unit === "utf16_after_html") return t("profileEditor.utf16", values);
  return t("profileEditor.points", values);
}

// Without a Bridge Destination the server measures sections, just as it
// does for a Mattermost reply. A native payload already includes its links.
export function previewOutput(result: Result) {
  const separate =
    result.format === "markdown" ||
    (result.format === "commonmark" && result.budget.basis !== "payload");
  if (result.technical || !separate || result.thread_event?.kind !== "ack_timeout")
    return result.output;
  const links = result.sections.filter(
    (item) => item.links && item.status === "rendered" && item.output,
  );
  return [result.output, ...links.map((item) => item.output)].join("\n");
}

interface PreviewProps {
  result: Result;
  selected: string;
  onSelect: (id: string) => void;
}

export function MessageProfilePreview({
  expanded = true,
  onExpand,
  ...props
}: PreviewProps & { expanded?: boolean; onExpand?: (value: boolean) => void }) {
  const { t } = useTranslation();
  const rootId = useId();
  const { result } = props;
  const { state, reply } = result;
  if (!state) return <PreviewMessage {...props} />;
  return (
    <div className="grid min-w-0 gap-3 text-sm wrap-anywhere" data-testid="simulation-result">
      <div className="grid min-w-0 gap-1 rounded-md bg-muted/40 p-2" data-testid="simulation-state">
        <strong>
          {statusLabel(t, state.status)} · {state.language.toUpperCase()}
        </strong>
        <span>
          {t("messagePreview.counts", {
            firing: state.firing_count,
            resolved: state.resolved_count,
          })}
        </span>
        <span className="text-xs">
          {t("messagePreview.start")} · {state.started_at}
        </span>
        {state.resolved_at && (
          <span className="text-xs">
            {t("messagePreview.end")} · {state.resolved_at}
          </span>
        )}
      </div>
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={rootId}
        className="flex w-full items-center justify-between gap-2 rounded-md border px-3 py-2 text-left font-medium hover:bg-muted focus-visible:outline-2"
        onClick={() => onExpand?.(!expanded)}
        data-testid="toggle-preview-root"
      >
        {t("routes.message.rootMessage")}
        <span aria-hidden="true">{expanded ? "−" : "+"}</span>
      </button>
      <div id={rootId} hidden={!expanded} className="min-w-0">
        <PreviewMessage {...props} />
      </div>
      {reply && (
        <section
          className="grid min-w-0 gap-2 border-l-2 border-primary/40 pl-3"
          data-testid="profile-reply"
        >
          <h3 className="font-semibold">
            {t("messagePreview.reply")} ·{" "}
            {threadEventOptions(t).find(([key]) => key === reply.thread_event.kind)?.[1]}
          </h3>
          <PreviewMessage
            {...props}
            result={{ ...result, ...reply, required_service: undefined, reply: undefined }}
          />
        </section>
      )}
    </div>
  );
}

function diagnosticText(t: TFunction, reason: string) {
  switch (reason) {
    case "block_removed":
      return t("messagePreview.removedBlock");
    case "alert_removed":
      return t("messagePreview.removedAlert");
    case "link_owner_removed":
      return t("messagePreview.removedOwner");
    case "link_removed":
      return t("messagePreview.removedLink");
    case "notice_removed":
      return t("messagePreview.removedNotice");
    case "template_execution_failed":
      return t("messagePreview.template");
    case "link_rule_failed":
      return t("messagePreview.rule");
    case "protected_minimum":
      return t("profileEditor.minimum");
    case "event_shortened":
    case "notice_shortened":
    case "alert_shortened":
    case "assignee_shortened":
    case "title_shortened":
    case "assignees_counted":
      return t("messagePreview.shortened");
    default:
      return t("profileEditor.unavailable");
  }
}

function PreviewMessage({ result, selected, onSelect }: PreviewProps) {
  const { t } = useTranslation();
  const prefix = useId();
  const { budget, diagnostics } = result;
  const notices = result.required_service?.items.map((item, index) => (
    <p className="px-2 py-1 wrap-anywhere" key={index}>
      {item.icon} {item.text}
    </p>
  ));
  return (
    <div
      className="grid min-w-0 gap-3 text-sm"
      data-testid={result.state && result.thread_event ? "reply-preview" : "profile-preview"}
    >
      <p role="status" className="text-xs text-muted-foreground">
        {budgetText(t, result)}
        {result.technical?.assumed_limits && " · " + t("messagePreview.assumed")}
        {budget.blocks !== undefined &&
          " · " + t("profileEditor.slackBlocks", { used: budget.blocks })}
        {budget.request_bytes !== undefined &&
          " · " + t("profileEditor.bytes", { size: budget.request_bytes })}
        {budget.minimum && " · " + t("profileEditor.minimum")}
        {!budget.fits && " · " + t("profileEditor.overLimit")}
      </p>
      <div className="grid min-w-0 gap-1 rounded-lg border bg-muted/30 p-1">
        {result.thread_event && (
          <div
            className="grid gap-2 p-2 wrap-anywhere whitespace-pre-wrap"
            data-testid="thread-output"
          >
            {result.thread_event.degraded && (
              <p className="text-xs text-muted-foreground">{t("profileLayers.degraded")}</p>
            )}
            <div>{profileText(result.format, "alerts", previewOutput(result))}</div>
            {result.thread_event.buttons?.items.map((item, index) => (
              <span key={index} className="rounded border bg-background px-2 py-1 text-xs">
                {item.label}
              </span>
            ))}
          </div>
        )}
        {!result.thread_event &&
          result.sections.map((section) => {
            const block = result.blocks.find((b) => b.id === section.id);
            if (!block) return null;
            const active = selected === section.id;
            const text = profileText(result.format, block.kind, section.output);
            const description =
              text.length || section.buttons?.items.length ? prefix + "-" + section.id : undefined;
            // Keep the actual heading link outside the selection button. Never
            // turn markup or example data into a navigation target.
            const heading = section.heading;
            if (
              result.sample === "alert_group" &&
              block.kind === "heading" &&
              heading &&
              /^https?:\/\//i.test(heading.url) &&
              URL.canParse(heading.url)
            ) {
              return (
                <div
                  key={section.id}
                  className={cn(
                    "flex min-w-0 items-start gap-1 rounded-md border border-transparent px-1 py-1 font-semibold text-primary",
                    active && "border-primary bg-primary/5",
                  )}
                >
                  <button
                    type="button"
                    data-block={section.id}
                    aria-label={blockName(t, block)}
                    aria-describedby={description}
                    aria-pressed={active}
                    onClick={() => onSelect(section.id)}
                    className="rounded-md px-1.5 py-1 hover:bg-muted focus-visible:outline-2"
                  >
                    {heading.emoji}
                  </button>
                  <a
                    id={description}
                    className="min-w-0 py-1 wrap-anywhere underline"
                    href={heading.url}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {heading.text}
                  </a>
                </div>
              );
            }
            return (
              <Fragment key={section.id}>
                {block.kind === "buttons" && notices}
                <button
                  type="button"
                  data-block={section.id}
                  aria-label={blockName(t, block)}
                  aria-describedby={description}
                  aria-pressed={active}
                  onClick={() => onSelect(section.id)}
                  className={cn(
                    "min-w-0 rounded-md border border-transparent px-2 py-1.5 text-left wrap-anywhere whitespace-pre-wrap hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring",
                    active && "border-primary bg-primary/5",
                    section.heading && "font-semibold text-primary",
                    !text.length && "text-xs text-muted-foreground",
                  )}
                >
                  {section.buttons?.items.length ? (
                    <span id={description} className="flex flex-wrap gap-1">
                      {section.buttons.items.map((item, index) => (
                        <span
                          key={index}
                          className="rounded border bg-background px-2 py-1 text-xs"
                        >
                          {item.label}
                        </span>
                      ))}
                    </span>
                  ) : text.length ? (
                    <span id={description}>{text}</span>
                  ) : (
                    blockName(t, block) + " · " + unavailable(t, section)
                  )}
                </button>
              </Fragment>
            );
          })}
        {!result.blocks.some((block) => block.kind === "buttons") && notices}
      </div>
      {diagnostics.length > 0 && (
        <div className="grid gap-1">
          <h4 className="font-medium">{t("profileEditor.diagnostics")}</h4>
          {diagnostics.map((item, index) => {
            const block = result.blocks.find((b) => b.id === item.block_id);
            const issue = (
              <code className="text-xs wrap-anywhere">
                {result.state && <>{diagnosticText(t, item.reason)} · </>}
                {item.stage} · {item.reason}
              </code>
            );
            return block ? (
              <button
                type="button"
                key={index}
                className="text-left text-primary hover:underline"
                onClick={() => onSelect(block.id)}
              >
                {blockName(t, block)} · {issue}
              </button>
            ) : (
              <p key={index}>
                {item.block_id} · {issue}
              </p>
            );
          })}
        </div>
      )}
      {result.state && result.technical && (
        <MessagePreviewPayload
          technical={result.technical}
          format={result.format}
          reply={!!result.thread_event}
        />
      )}
      {!result.state && (
        <details className="min-w-0">
          <summary className="cursor-pointer font-medium">{t("profileEditor.technical")}</summary>
          <pre className="mt-2 max-h-80 overflow-auto rounded-md bg-muted p-2 text-xs wrap-anywhere whitespace-pre-wrap">
            {JSON.stringify(result, null, 2)}
          </pre>
        </details>
      )}
    </div>
  );
}
