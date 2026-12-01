// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The right side of the message layout editor, "Preview on real Alert Groups" (C-38.FR-10 to FR-12, FR-17, C-38 UI):
// the Alert Group picker with "Find by number", the language of the message (the Route's by default), "Buttons as in"
// with the Route's Destinations and "The Organization's set", and one tab per messenger — Mattermost, Slack, Telegram
// and Bridge. Each tab renders the editor's unsaved draft through previewTemplate, a short while after the draft stops
// changing; a tab, an Alert Group, a language or a button set renders at once, from the cache when it rendered before,
// and a request that a newer one replaced is cancelled. The tab draws the message as its messenger does, from the
// `layout` and the buttons of the payload, with its length against the messenger's limit, what shortening cut, and "Show
// the payload"; screen readers hear only the short line of the length or of what was cut when it changes. A Route with
// a Root message template has no layout: the tab shows the template's body. Outgoing webhooks, which carry no
// messenger's buttons and ignore the layout, are not offered. The preview needs templates:preview; without it the pane
// says so and the editor still works. "Send test message" sends the same draft to a Destination of the Route with
// destinations:test. Nothing here is saved.

import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import { previewTemplate } from "../api/gen/endpoints/templates/templates";
import type {
  Language,
  Route,
  RouteMessageLayout,
  TemplatePreviewRequest,
  TemplatePreviewResult,
} from "../api/gen/model";
import { isApiError, problemText } from "../lib/api";
import { useCan } from "./app-shell";
import {
  MessageLayoutGroupPicker,
  type PreviewSource,
  useGroupPicker,
} from "./message-layout-group-picker";
import { MessageLayoutPayload, payloadButtons } from "./message-layout-payload";
import {
  BridgeLayoutPreview,
  LayoutLengthLines,
  MessageButtons,
  MessageLayoutPreview,
  lengthTexts,
  withoutCut,
} from "./message-layout-preview";
import { MessageLayoutTestMessage } from "./message-layout-test-message";
import { languageName } from "./route-policy-message";
import { positionedErrorText } from "./template-editor";
import {
  MarkdownText,
  MarkupTabs,
  PREVIEW_DELAY_MS,
  PREVIEW_QUERY_KEY,
  type PreviewFormat,
  useDebounced,
} from "./template-preview";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";
import { cn } from "./ui/utils";

const ID = "message-layout-preview";

/** The id of the pane's heading, which names the Alert Group picker. */
export const PREVIEW_TITLE_ID = `${ID}-title`;

const LANGUAGES: Language[] = ["en", "ru"];

/** Whether the server refused the preview's Alert Group as past `retention.alert_details`. */
export function isGroupGone(err: unknown): boolean {
  return (
    isApiError(err) &&
    err.status === 422 &&
    (err.errors ?? []).some((e) => e.code === "unknown_id" && e.pointer === "/alert_group_id")
  );
}

/** What the preview renders besides its markup. */
export interface LayoutPreviewParams {
  routeId: string;
  /** The Route's Root message template; empty when it has none or the draft removes it. */
  template: string;
  layout: RouteMessageLayout;
  source: PreviewSource;
  language: Language;
  /** The Destination whose button set the message carries; empty for the Organization's set. */
  destinationId: string;
}

/** The request of a preview of the unsaved layout. */
export function layoutPreviewRequest(
  p: LayoutPreviewParams,
  format: PreviewFormat,
): TemplatePreviewRequest {
  return {
    kind: "root_message",
    template: p.template,
    format,
    route_id: p.routeId,
    language: p.language,
    alert_group_id: p.source.kind === "alert_group" ? p.source.id : null,
    message_layout: p.layout,
    destination_id: p.destinationId === "" ? null : p.destinationId,
  };
}

/** The body of a Route's own Root message template, as its messenger shows it: Markdown drawn, the others as text. */
function TemplateBody({ output, markup }: { output: string; markup: PreviewFormat }) {
  return markup === "markdown" ? (
    <div
      className="rounded-md border-l-4 border-primary/60 bg-background px-3 py-2"
      data-testid="layout-template-body"
    >
      <MarkdownText text={output} />
    </div>
  ) : (
    <pre
      className="rounded-md border bg-background p-2 font-mono text-xs leading-5 wrap-anywhere whitespace-pre-wrap"
      data-testid="layout-template-body"
    >
      {output}
    </pre>
  );
}

/** A valid result in the tab's markup: the message, its length and cut, and its payload. */
function Result({
  result,
  markup,
  labelsUnsaved,
  payload,
}: {
  result: TemplatePreviewResult;
  markup: PreviewFormat;
  labelsUnsaved: boolean;
  payload: PayloadToggle;
}) {
  const { t } = useTranslation();
  const layout = result.layout ?? null;
  const buttons = payloadButtons(result, markup);
  let message: ReactNode;
  if (markup === "commonmark") {
    message = (
      <div className="flex min-w-0 flex-col gap-2">
        <BridgeLayoutPreview layout={layout} body={result.output ?? ""} />
        <MessageButtons rows={buttons} />
      </div>
    );
  } else if (layout !== null) {
    message = (
      <MessageLayoutPreview
        layout={withoutCut(layout, result.cut)}
        markup={markup}
        buttons={buttons}
      />
    );
  } else {
    message = (
      <div className="flex min-w-0 flex-col gap-2">
        <TemplateBody output={result.output ?? ""} markup={markup} />
        <MessageButtons rows={buttons} />
      </div>
    );
  }
  return (
    <div className="flex min-w-0 flex-col gap-3">
      {result.sample === "example" && (
        <p
          className="w-fit rounded-md border px-2 py-0.5 text-xs font-medium"
          data-testid="layout-preview-example"
        >
          {t("routes.messageLayout.preview.example")}
        </p>
      )}
      {message}
      <LayoutLengthLines result={result} markup={markup} />
      {labelsUnsaved && (
        <p className="text-xs text-muted-foreground" data-testid="layout-preview-labels-unsaved">
          {t("templates.layout.labelsUnsaved")}
        </p>
      )}
      <MessageLayoutPayload
        id={ID}
        result={result}
        markup={markup}
        open={payload.open}
        onOpenChange={payload.onOpenChange}
      />
    </div>
  );
}

/** Whether "Show the payload" is open, which stays as it is across the tabs. */
interface PayloadToggle {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** The tab's preview: rendered a short while after the draft stops changing, at once for another tab. */
function Rendered({
  params,
  markup,
  labelsUnsaved,
  payload,
  onGone,
}: {
  params: LayoutPreviewParams;
  markup: PreviewFormat;
  labelsUnsaved: boolean;
  payload: PayloadToggle;
  onGone: (id: string) => void;
}) {
  const { t, i18n } = useTranslation();
  // Only the draft waits until it stops changing; a tab, an Alert Group, a language or a button set is one choice.
  const layout = useDebounced(params.layout, JSON.stringify(params.layout), PREVIEW_DELAY_MS);
  const request = layoutPreviewRequest({ ...params, layout }, markup);
  const query = useQuery({
    queryKey: [...PREVIEW_QUERY_KEY, "layout", request],
    // The signal cancels a request whose draft a newer one replaced.
    queryFn: ({ signal }) => previewTemplate(request, { signal }),
    placeholderData: keepPreviousData,
    staleTime: 30_000,
    retry: false,
  });
  const goneId = isGroupGone(query.error) ? (request.alert_group_id ?? null) : null;
  useEffect(() => {
    if (goneId !== null) {
      onGone(goneId);
    }
  }, [goneId, onGone]);

  const result = query.data;
  let body: ReactNode;
  // The one line screen readers hear when it changes: the refusal, the failure, what was cut or else the length.
  let announce = "";
  if (query.isError && goneId === null) {
    announce = problemText(t, query.error);
    body = (
      <p className="text-sm text-destructive" data-testid="layout-preview-error">
        {announce}
      </p>
    );
  } else if (result === undefined || result.format !== markup || goneId !== null) {
    // A result kept from another tab was laid out in that tab's markup: wait for the one of this tab.
    body = <p className="text-sm text-muted-foreground">{t("common.loading")}</p>;
  } else if (!result.valid) {
    announce = t("templates.preview.failed");
    body = (
      <div className="flex flex-col gap-1" data-testid="layout-preview-failed">
        <p className="text-sm font-medium text-destructive">{t("templates.preview.failed")}</p>
        {result.errors.map((error, index) => (
          <p key={index} className="text-sm break-words whitespace-pre-wrap text-destructive">
            {positionedErrorText(t, error, request.template)}
          </p>
        ))}
      </div>
    );
  } else {
    const lines = lengthTexts(t, result, markup, i18n.resolvedLanguage ?? "en");
    announce = lines.shortened ?? lines.length ?? "";
    body = (
      <Result result={result} markup={markup} labelsUnsaved={labelsUnsaved} payload={payload} />
    );
  }
  return (
    <div
      className={cn("min-w-0 transition-opacity", query.isFetching && "opacity-70")}
      aria-busy={query.isFetching}
      data-testid="layout-preview-result"
      data-sample={result?.sample ?? ""}
    >
      {body}
      <p className="sr-only" role="status" data-testid="layout-preview-status">
        {announce}
      </p>
    </div>
  );
}

function PaneBody({
  route,
  layout,
  template,
  labelsUnsaved,
}: {
  route: Route;
  layout: RouteMessageLayout;
  template: string;
  labelsUnsaved: boolean;
}) {
  const { t } = useTranslation();
  const picker = useGroupPicker(route.id);
  const [markup, setMarkup] = useState<PreviewFormat>("markdown");
  const [language, setLanguage] = useState<Language>(route.policy.language);
  const [buttonsAs, setButtonsAs] = useState("");
  const [payloadOpen, setPayloadOpen] = useState(false);
  // A number of values not typed in full cannot be rendered: the preview keeps the last layout that can.
  const valid = Number.isInteger(layout.alerts_listed);
  const [lastValid, setLastValid] = useState(layout);
  if (valid && JSON.stringify(layout) !== JSON.stringify(lastValid)) {
    setLastValid(layout);
  }
  const used = valid ? layout : lastValid;
  // A Destination that left the Route goes back to the Organization's set.
  // An outgoing webhook carries no messenger's buttons and ignores the layout.
  const destinations = route.destinations.filter((d) => d.type !== "webhook");
  const destinationId = destinations.some((d) => d.id === buttonsAs) ? buttonsAs : "";
  const source = picker.source;
  return (
    <>
      <MessageLayoutGroupPicker id={`${ID}-group`} labelledBy={PREVIEW_TITLE_ID} picker={picker} />
      <div className="flex min-w-0 flex-wrap gap-3">
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label htmlFor={`${ID}-language`}>{t("routes.message.language")}</Label>
          <NativeSelect
            id={`${ID}-language`}
            className="w-40 max-w-full"
            value={language}
            data-testid="layout-preview-language"
            onChange={(e) => {
              const next = LANGUAGES.find((l) => l === e.target.value);
              if (next !== undefined) {
                setLanguage(next);
              }
            }}
          >
            {LANGUAGES.map((l) => (
              <NativeSelectOption key={l} value={l}>
                {languageName(l)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <div className="flex min-w-0 flex-1 flex-col gap-1.5">
          <Label htmlFor={`${ID}-buttons`}>{t("routes.messageLayout.preview.buttonsAs")}</Label>
          <NativeSelect
            id={`${ID}-buttons`}
            className="w-full max-w-xs min-w-0"
            value={destinationId}
            data-testid="layout-preview-buttons-as"
            onChange={(e) => setButtonsAs(e.target.value)}
          >
            <NativeSelectOption value="">
              {t("routes.messageLayout.preview.organizationSet")}
            </NativeSelectOption>
            {destinations.map((d) => (
              <NativeSelectOption key={d.id} value={d.id}>
                {d.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
      </div>
      <div className="flex min-w-0 flex-col gap-3">
        <MarkupTabs id={`${ID}-tabs`} panelId={`${ID}-panel`} value={markup} onChange={setMarkup} />
        <div
          id={`${ID}-panel`}
          role="tabpanel"
          aria-labelledby={`${ID}-tabs-tab-${markup}`}
          className="flex min-w-0 flex-col gap-2 rounded-lg border bg-muted/30 p-3"
          data-testid="layout-preview-panel"
          data-markup={markup}
        >
          <div className="min-w-0">
            {source === null ? (
              // A list that failed says so under the picker; without an Alert Group there is nothing to render.
              picker.error === null && (
                <p className="text-sm text-muted-foreground">{t("common.loading")}</p>
              )
            ) : (
              <Rendered
                params={{
                  routeId: route.id,
                  template,
                  layout: used,
                  source,
                  language,
                  destinationId,
                }}
                markup={markup}
                labelsUnsaved={labelsUnsaved}
                payload={{ open: payloadOpen, onOpenChange: setPayloadOpen }}
                onGone={picker.markGone}
              />
            )}
          </div>
        </div>
      </div>
      <MessageLayoutTestMessage
        routeId={route.id}
        destinations={destinations}
        layout={used}
        source={source}
        disabled={!valid}
      />
    </>
  );
}

/**
 * "Preview on real Alert Groups" for the editor's draft. It never stores what it previews; a save of the Route
 * invalidates the previews of its old version.
 */
export function MessageLayoutPreviewPane({
  route,
  layout,
  template,
  labelsUnsaved,
}: {
  route: Route;
  /** The editor's draft as a save would send it. */
  layout: RouteMessageLayout;
  /** The Route's Root message template as the draft keeps it; empty when it has none or the draft removes it. */
  template: string;
  /** "Labels in the message" differ from those saved, which the preview renders. */
  labelsUnsaved: boolean;
}) {
  const { t } = useTranslation();
  const canPreview = useCan("templates:preview");
  return (
    <section
      aria-labelledby={PREVIEW_TITLE_ID}
      className="flex min-w-0 flex-col gap-4"
      data-testid="message-layout-preview-pane"
    >
      <h2 id={PREVIEW_TITLE_ID} className="text-base font-semibold">
        {t("routes.messageLayout.preview.title")}
      </h2>
      {canPreview ? (
        <PaneBody route={route} layout={layout} template={template} labelsUnsaved={labelsUnsaved} />
      ) : (
        <p className="text-sm text-muted-foreground" data-testid="layout-preview-denied">
          {t("routes.messageLayout.preview.denied")}
        </p>
      )}
    </section>
  );
}
