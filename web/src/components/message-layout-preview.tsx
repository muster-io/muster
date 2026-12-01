// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The compact layout of a Root message as each messenger lays it out (C-29.FR-4, FR-8, AC-7; C-38.FR-2, FR-12), drawn
// in the browser from the `layout` of previewTemplate: a Mattermost attachment (title, text, the short fields under the
// text as Mattermost always shows them, people, notices, links), a Slack message (a header, a section with fields,
// sections and context lines), a Telegram message (lines "{name}: {value}") and, for a Bridge, the layout as JSON
// beside the CommonMark body. The four movable blocks follow the layout's `order`; what shortening cut is left out, as
// the messenger receives the message without it. Every value of the layout is plain text, drawn as text and never as
// markup; a link opens only when it is http(s). The buttons come from the payload of the Destination's set when the
// preview has one, else a note says that they are added when the message is sent. Under the message, its length
// against the messenger's limit — "Length: 812 / 4,096 (Telegram)", for Slack also "Blocks: 9 / 50 (Slack)" — and,
// when shortening cut blocks, "Shortened: the description and 4 Alerts are cut" in the order they were cut.

import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import type {
  MessageLayout,
  MessageLayoutAlerts,
  MessageLayoutPerson,
  RouteMessageLayoutBlock,
  TemplatePreviewCut,
  TemplatePreviewCutBlocksItem,
  TemplatePreviewResult,
} from "../api/gen/model";
import { ExternalLink } from "./template-preview";
import { cn } from "./ui/utils";

/** The markup of a messenger whose layout is drawn from the structured data. */
export type LayoutMarkup = "markdown" | "mrkdwn" | "html";

/** The four movable blocks in Muster's default order. */
const DEFAULT_ORDER: readonly RouteMessageLayoutBlock[] = ["fields", "text", "labels", "alerts"];

/** Slack's limit of blocks in a message (F-076). */
export const SLACK_BLOCKS_LIMIT = 50;

// The layout carries no flag for a label whose firing Alerts differ: its value is then "N values" in the Route's
// language, and the line shows `name: N values` in place of `name=value`.
const MANY_VALUES = /^\d+ (?:values?|значени(?:е|я|й))$/u;

/** The key labels as the line shows them: `system=kubernetes`, `namespace: 2 values`. */
export function keyLabelTexts(layout: MessageLayout): string[] {
  return layout.labels.map((l) =>
    MANY_VALUES.test(l.value) ? `${l.key}: ${l.value}` : `${l.key}=${l.value}`,
  );
}

/** The order of the four movable blocks of a layout: its own, each once, then any it lacks in Muster's default order. */
export function layoutOrder(layout: MessageLayout): RouteMessageLayoutBlock[] {
  const own = layout.order ?? [];
  const known = own.filter((b, i) => DEFAULT_ORDER.includes(b) && own.indexOf(b) === i);
  return [...known, ...DEFAULT_ORDER.filter((b) => !known.includes(b))];
}

/** The layout without what shortening cut, which the messenger's payload lacks. */
export function withoutCut(
  layout: MessageLayout,
  cut: TemplatePreviewCut | null | undefined,
): MessageLayout {
  if (cut === null || cut === undefined || cut.blocks.length === 0) {
    return layout;
  }
  return {
    ...layout,
    description: cut.description ? "" : layout.description,
    summary: cut.summary ? "" : layout.summary,
    labels: cut.labels ? [] : layout.labels,
    alerts: cut.blocks.includes("alerts") ? null : layout.alerts,
  };
}

function personText(p: MessageLayoutPerson): string {
  return p.team === undefined ? p.name : `${p.name} (${p.team.name})`;
}

/** The people line: "Assignees: @ivan (devops), @petr (payments)". */
function peopleText(t: (key: string) => string, layout: MessageLayout): string {
  return layout.assignees.length === 0
    ? ""
    : `${t("templates.layout.assignees")}: ${layout.assignees.map(personText).join(", ")}`;
}

/** The Alerts of the layout as a line: "pod: a, b …and 2 more", resolved values struck through. */
function AlertsText({ alerts }: { alerts: MessageLayoutAlerts }) {
  const { t } = useTranslation();
  const more = Math.max(alerts.total - alerts.values.length, 0);
  return (
    <span data-testid="layout-alerts">
      {alerts.label}:{" "}
      {alerts.values.map((v, index) => (
        <span key={`${v.value}-${index}`}>
          {index > 0 && ", "}
          {v.resolved ? <s>{v.value}</s> : v.value}
        </span>
      ))}
      {more > 0 && ` ${t("templates.layout.more", { more })}`}
    </span>
  );
}

function Links({ layout }: { layout: MessageLayout }) {
  return (
    <span data-testid="layout-links">
      {layout.links.map((link, index) => (
        <span key={`${link.label}-${index}`}>
          {index > 0 && " · "}
          <ExternalLink href={link.url}>{link.label}</ExternalLink>
        </span>
      ))}
    </span>
  );
}

/**
 * The buttons of a message as rows of their labels, drawn as the messenger shows them and never pressable: a preview's
 * buttons call nothing.
 */
export function MessageButtons({ rows, className }: { rows: string[][]; className?: string }) {
  const { t } = useTranslation();
  const filled = rows.filter((row) => row.length > 0);
  if (filled.length === 0) {
    return null;
  }
  return (
    <div
      role="group"
      aria-label={t("routes.messageLayout.preview.buttons")}
      className={cn("flex min-w-0 flex-col gap-1.5", className)}
      data-testid="layout-buttons"
    >
      {filled.map((row, index) => (
        <div key={index} className="flex min-w-0 flex-wrap gap-1.5" data-testid="layout-button-row">
          {row.map((label, at) => (
            <span
              key={`${label}-${at}`}
              className="max-w-full rounded-md border bg-muted/40 px-2.5 py-1 text-xs font-medium wrap-anywhere"
              data-testid="layout-button"
            >
              {label}
            </span>
          ))}
        </div>
      ))}
    </div>
  );
}

const STATUS_BAR = {
  firing: "border-l-destructive",
  acknowledged: "border-l-primary",
  snoozed: "border-l-muted-foreground",
  resolved: "border-l-emerald-500",
} as const;

function titleText(layout: MessageLayout): string {
  return `#${layout.number} ${layout.title}`;
}

function summaryTexts(layout: MessageLayout): string[] {
  return [layout.summary, layout.description].filter((s) => s !== "");
}

/** The first link of the layout, "Open in Muster", for the title to open. */
function titleLink(layout: MessageLayout, children: ReactNode): ReactNode {
  const first = layout.links[0];
  return first === undefined ? children : <ExternalLink href={first.url}>{children}</ExternalLink>;
}

/** The short fields of a Mattermost attachment, which Mattermost always shows under the text. */
function MattermostFields({ layout }: { layout: MessageLayout }) {
  return (
    <dl className="grid grid-cols-2 gap-x-4 gap-y-1 sm:grid-cols-4" data-testid="layout-fields">
      {layout.fields.map((f) => (
        <div key={f.name} className="min-w-0">
          <dt className="text-xs font-semibold text-muted-foreground">{f.name}</dt>
          <dd className="wrap-anywhere">{f.value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Mattermost({ layout, buttons }: { layout: MessageLayout; buttons?: string[][] }) {
  const { t } = useTranslation();
  const labels = keyLabelTexts(layout);
  const people = peopleText(t, layout);
  // The text of the attachment holds the blocks in their order but the fields, which are the attachment's own.
  const text = layoutOrder(layout).map((block): ReactNode => {
    switch (block) {
      case "text":
        return summaryTexts(layout).map((s, index) => (
          <p key={`text-${index}`} className="wrap-anywhere">
            {s}
          </p>
        ));
      case "labels":
        return labels.length > 0 ? (
          <p key="labels" className="font-mono text-xs wrap-anywhere" data-testid="layout-labels">
            {labels.join(" · ")}
          </p>
        ) : null;
      case "alerts":
        return layout.alerts !== null ? (
          <p key="alerts" className="wrap-anywhere">
            <AlertsText alerts={layout.alerts} />
          </p>
        ) : null;
      default:
        return null;
    }
  });
  return (
    <div
      className={cn(
        "flex min-w-0 flex-col gap-2 rounded-md border border-l-4 bg-background px-3 py-2 text-sm",
        STATUS_BAR[layout.status.key],
      )}
      data-testid="layout-mattermost"
    >
      <p className="font-semibold wrap-anywhere" data-testid="layout-title">
        {titleLink(layout, titleText(layout))} <span>{`— ${layout.status.word}`}</span>
      </p>
      {text}
      {people !== "" && <p className="wrap-anywhere">{people}</p>}
      {layout.notices.map((notice, index) => (
        <p key={index} className="text-muted-foreground wrap-anywhere">
          {notice}
        </p>
      ))}
      {layout.links.length > 0 && (
        <p className="wrap-anywhere">
          <Links layout={layout} />
        </p>
      )}
      {layout.fields.length > 0 && <MattermostFields layout={layout} />}
      {buttons !== undefined && <MessageButtons rows={buttons} className="pt-1" />}
    </div>
  );
}

function Block({ kind, children }: { kind: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 items-start gap-2">
      <span className="mt-0.5 w-14 shrink-0 font-mono text-[10px] text-muted-foreground uppercase">
        {kind}
      </span>
      <div className="min-w-0 flex-1 wrap-anywhere">{children}</div>
    </div>
  );
}

function Slack({ layout, buttons }: { layout: MessageLayout; buttons?: string[][] }) {
  const { t } = useTranslation();
  const labels = keyLabelTexts(layout);
  const people = peopleText(t, layout);
  const blocks = layoutOrder(layout).map((block): ReactNode => {
    switch (block) {
      case "fields":
        return layout.fields.length > 0 ? (
          <Block key="fields" kind="section">
            <dl className="grid grid-cols-2 gap-x-4 gap-y-1" data-testid="layout-fields">
              {layout.fields.map((f) => (
                <div key={f.name} className="min-w-0">
                  <dt className="font-semibold">{f.name}</dt>
                  <dd>{f.value}</dd>
                </div>
              ))}
            </dl>
          </Block>
        ) : null;
      case "text":
        return summaryTexts(layout).map((text, index) => (
          <Block key={`text-${index}`} kind="section">
            {text}
          </Block>
        ));
      case "labels":
        return labels.length > 0 ? (
          <Block key="labels" kind="context">
            <span className="font-mono text-xs" data-testid="layout-labels">
              {labels.join(" · ")}
            </span>
          </Block>
        ) : null;
      default:
        return layout.alerts !== null ? (
          <Block key="alerts" kind="section">
            <AlertsText alerts={layout.alerts} />
          </Block>
        ) : null;
    }
  });
  return (
    <div
      className="flex min-w-0 flex-col gap-2 rounded-md border bg-background px-3 py-2 text-sm"
      data-testid="layout-slack"
    >
      <Block kind="header">
        <p className="font-semibold" data-testid="layout-title">
          {`${titleText(layout)} — ${layout.status.word}`}
        </p>
      </Block>
      {blocks}
      {people !== "" && <Block kind="context">{people}</Block>}
      {layout.notices.map((notice, index) => (
        <Block key={index} kind="context">
          <span className="text-muted-foreground">{notice}</span>
        </Block>
      ))}
      {layout.links.length > 0 && (
        <Block kind="context">
          <Links layout={layout} />
        </Block>
      )}
      {buttons !== undefined && buttons.some((row) => row.length > 0) && (
        <Block kind="actions">
          <MessageButtons rows={buttons} />
        </Block>
      )}
    </div>
  );
}

function Telegram({ layout, buttons }: { layout: MessageLayout; buttons?: string[][] }) {
  const { t } = useTranslation();
  const labels = keyLabelTexts(layout);
  const people = peopleText(t, layout);
  const lines = layoutOrder(layout).map((block): ReactNode => {
    switch (block) {
      case "fields":
        return layout.fields.length > 0 ? (
          <div key="fields" className="flex flex-col" data-testid="layout-fields">
            {layout.fields.map((f) => (
              <span key={f.name} className="wrap-anywhere">{`${f.name}: ${f.value}`}</span>
            ))}
          </div>
        ) : null;
      case "text":
        return summaryTexts(layout).map((text, index) => (
          <p key={`text-${index}`} className="wrap-anywhere">
            {text}
          </p>
        ));
      case "labels":
        return labels.length > 0 ? (
          <p
            key="labels"
            className="flex flex-wrap gap-x-2 wrap-anywhere"
            data-testid="layout-labels"
          >
            {labels.map((label) => (
              <code key={label} className="rounded bg-muted px-1 font-mono text-xs">
                {label}
              </code>
            ))}
          </p>
        ) : null;
      default:
        return layout.alerts !== null ? (
          <p key="alerts" className="wrap-anywhere">
            <AlertsText alerts={layout.alerts} />
          </p>
        ) : null;
    }
  });
  return (
    <div className="flex min-w-0 flex-col gap-2" data-testid="layout-telegram">
      <div className="flex min-w-0 flex-col gap-1 rounded-md border bg-background px-3 py-2 text-sm">
        <p className="font-bold wrap-anywhere" data-testid="layout-title">
          {`${titleText(layout)} — ${layout.status.word}`}
        </p>
        {lines}
        {people !== "" && <p className="wrap-anywhere">{people}</p>}
        {layout.notices.map((notice, index) => (
          <p key={index} className="text-muted-foreground wrap-anywhere">
            {notice}
          </p>
        ))}
        {layout.links.length > 0 && (
          <p className="wrap-anywhere">
            <Links layout={layout} />
          </p>
        )}
      </div>
      {/* The inline keyboard sits under the message, a row of buttons per row of the keyboard. */}
      {buttons !== undefined && <MessageButtons rows={buttons} />}
    </div>
  );
}

/**
 * The layout of a Root message as Mattermost, Slack or Telegram lays it out. With the buttons of a payload it draws
 * them; without, it notes that the Destination's buttons are added when the message is sent.
 */
export function MessageLayoutPreview({
  layout,
  markup,
  buttons,
}: {
  layout: MessageLayout;
  markup: LayoutMarkup;
  /** The rows of button labels of the payload; absent when the preview has none. */
  buttons?: string[][];
}) {
  const { t } = useTranslation();
  return (
    <div className="flex min-w-0 flex-col gap-2" data-testid="message-layout-preview">
      {markup === "markdown" ? (
        <Mattermost layout={layout} buttons={buttons} />
      ) : markup === "mrkdwn" ? (
        <Slack layout={layout} buttons={buttons} />
      ) : (
        <Telegram layout={layout} buttons={buttons} />
      )}
      {buttons === undefined && (
        <p className="text-xs text-muted-foreground">{t("templates.layout.buttonsNote")}</p>
      )}
    </div>
  );
}

/**
 * The Bridge tab: the `layout` a bridge receives as JSON beside the CommonMark body. Without a layout (a Route with a
 * template of its own, whose body a bridge receives alone) it says so and shows the body.
 */
export function BridgeLayoutPreview({
  layout,
  body,
}: {
  layout: MessageLayout | null;
  body: string;
}) {
  const { t } = useTranslation();
  return (
    <div className="grid min-w-0 gap-3 md:grid-cols-2" data-testid="message-layout-bridge">
      <div className="flex min-w-0 flex-col gap-1">
        <p className="font-mono text-xs font-medium text-muted-foreground">layout</p>
        {layout === null ? (
          <p className="text-sm text-muted-foreground" data-testid="layout-bridge-none">
            {t("templates.layout.bridgeNone")}
          </p>
        ) : (
          <pre
            className="max-h-96 overflow-auto rounded-md border bg-background p-2 font-mono text-xs leading-5"
            tabIndex={0}
            aria-label={t("templates.layout.bridgeJson")}
            data-testid="layout-json"
          >
            {JSON.stringify(layout, null, 2)}
          </pre>
        )}
      </div>
      <div className="flex min-w-0 flex-col gap-1">
        <p className="font-mono text-xs font-medium text-muted-foreground">body</p>
        <pre
          className="max-h-96 overflow-auto rounded-md border bg-background p-2 font-mono text-xs leading-5 wrap-anywhere whitespace-pre-wrap"
          tabIndex={0}
          aria-label={t("templates.layout.bridgeBody")}
          data-testid="layout-body"
        >
          {body}
        </pre>
      </div>
    </div>
  );
}

/** The markups of the four messengers, as the preview's tabs name them. */
export type MessengerMarkup = LayoutMarkup | "commonmark";

/** The name of a messenger as its tab shows it. */
export function messengerName(t: TFunction, markup: MessengerMarkup): string {
  switch (markup) {
    case "markdown":
      return t("templates.preview.mattermost");
    case "mrkdwn":
      return t("templates.preview.slack");
    case "html":
      return t("templates.preview.telegram");
    default:
      return t("templates.preview.bridge");
  }
}

/** What shortening cut, as a part of the line "Shortened: …": "the description", "4 Alerts". */
function cutPart(t: TFunction, block: TemplatePreviewCutBlocksItem, alerts: number): string {
  switch (block) {
    case "description":
      return t("routes.messageLayout.preview.cut.description");
    case "alerts":
      return t("routes.messageLayout.preview.cut.alerts", { count: alerts });
    case "summary":
      return t("routes.messageLayout.preview.cut.summary");
    case "labels":
      return t("routes.messageLayout.preview.cut.labels");
    default:
      return t("routes.messageLayout.preview.cut.body");
  }
}

/**
 * "Shortened: the description and 4 Alerts are cut": the blocks shortening cut, in the order it cut them; null when it
 * cut nothing. The sentence agrees with what was cut, first of all with its first block.
 */
export function shortenedText(
  t: TFunction,
  cut: TemplatePreviewCut | null | undefined,
  locale: string,
): string | null {
  const first = cut?.blocks[0];
  if (cut === null || cut === undefined || first === undefined) {
    return null;
  }
  const parts = new Intl.ListFormat(locale, { type: "conjunction" }).format(
    cut.blocks.map((b) => cutPart(t, b, cut.alerts)),
  );
  const count = cut.blocks.length;
  switch (first) {
    case "description":
      return t("routes.messageLayout.preview.shortenedDescription", { count, parts });
    case "summary":
      return t("routes.messageLayout.preview.shortenedSummary", { count, parts });
    case "labels":
      return t("routes.messageLayout.preview.shortenedLabels", { count, parts });
    case "alerts":
      return count === 1
        ? t("routes.messageLayout.preview.shortenedAlerts", { count: cut.alerts, parts })
        : t("routes.messageLayout.preview.shortenedAlertsList", { count: cut.alerts, parts });
    default:
      return t("routes.messageLayout.preview.shortenedBody", { count, parts });
  }
}

/** The tone of a length line: red above its limit. */
function tone(over: boolean): string {
  return cn("text-xs", over ? "font-medium text-destructive" : "text-muted-foreground");
}

/** The lines under a message, each null when it does not apply, with whether each is over its limit. */
export interface LengthTexts {
  blocks: string | null;
  blocksOver: boolean;
  length: string | null;
  lengthOver: boolean;
  shortened: string | null;
}

/**
 * The length of the message against its messenger's limit — "Length: 812 / 4,096 (Telegram)", for a Bridge without a
 * limit "Length: 812 (Bridge), no limit" — for Slack also "Blocks: 9 / 50 (Slack)", and "Shortened: …" when shortening
 * cut blocks.
 */
export function lengthTexts(
  t: TFunction,
  result: TemplatePreviewResult,
  markup: MessengerMarkup,
  locale: string,
): LengthTexts {
  const number = (n: number) => new Intl.NumberFormat(locale).format(n);
  const messenger = messengerName(t, markup);
  const limit = result.messenger_limit ?? null;
  const blocks = markup === "mrkdwn" ? (result.slack_block_count ?? null) : null;
  const length = result.length ?? null;
  return {
    blocks:
      blocks === null
        ? null
        : t("routes.messageLayout.preview.blocks", {
            n: number(blocks),
            limit: number(SLACK_BLOCKS_LIMIT),
          }),
    blocksOver: blocks !== null && blocks > SLACK_BLOCKS_LIMIT,
    length:
      length === null
        ? null
        : limit === null
          ? t("routes.messageLayout.preview.lengthNoLimit", { n: number(length), messenger })
          : t("routes.messageLayout.preview.length", {
              n: number(length),
              limit: number(limit),
              messenger,
            }),
    lengthOver: length !== null && limit !== null && length > limit,
    shortened: shortenedText(t, result.cut, locale),
  };
}

/** The lines of lengthTexts under the message, each red above its limit. */
export function LayoutLengthLines({
  result,
  markup,
}: {
  result: TemplatePreviewResult;
  markup: MessengerMarkup;
}) {
  const { t, i18n } = useTranslation();
  const lines = lengthTexts(t, result, markup, i18n.resolvedLanguage ?? "en");
  return (
    <div className="flex min-w-0 flex-col gap-0.5" data-testid="layout-length-lines">
      {lines.blocks !== null && (
        <p className={tone(lines.blocksOver)} data-testid="layout-blocks-count">
          {lines.blocks}
        </p>
      )}
      {lines.length !== null && (
        <p className={tone(lines.lengthOver)} data-testid="layout-length">
          {lines.length}
        </p>
      )}
      {lines.shortened !== null && (
        <p className="text-xs font-medium text-destructive" data-testid="layout-shortened">
          {lines.shortened}
        </p>
      )}
    </div>
  );
}
