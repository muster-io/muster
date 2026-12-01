// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Show the payload" of the message layout editor's preview (C-38.FR-12, AC-10): the exact payload the messenger of the
// tab would receive for the Root message — the Mattermost attachment, the Slack blocks, the Telegram HTML with the
// inline keyboard, or the Bridge body with its `layout` and `buttons` — as text in a box that scrolls inside itself, so
// that a long payload never makes the page scroll sideways. The payload is untrusted and is never drawn as markup. The
// labels of its buttons, read from the same payload, are what the drawn message shows as buttons.

import { useState } from "react";
import { useTranslation } from "react-i18next";

import type { TemplatePreviewResult } from "../api/gen/model";
import { type MessengerMarkup, messengerName } from "./message-layout-preview";
import { Button } from "./ui/button";

/** A property of an object of the payload, which the spec leaves free-form; undefined for anything else. */
function prop(value: unknown, key: string): unknown {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return undefined;
  }
  return Object.getOwnPropertyDescriptor(value, key)?.value;
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function list(value: unknown): unknown[] {
  return Array.isArray(value) ? value : [];
}

/**
 * The label of an element of a Slack actions block: a button's text, or the menu that folds the Snooze buttons, a
 * `static_select`, by its placeholder with a mark that it opens.
 */
function slackElementLabel(element: unknown): string {
  if (prop(element, "type") === "static_select") {
    const label = text(prop(prop(element, "placeholder"), "text"));
    return label === "" ? "" : `${label} ▾`;
  }
  return text(prop(prop(element, "text"), "text"));
}

/**
 * The buttons of a payload as rows of their labels: the actions of the Mattermost attachment, the buttons and the
 * Snooze menu of each actions block of Slack, the rows of the Telegram inline keyboard and the buttons of the bridge
 * envelope.
 */
export function payloadButtons(result: TemplatePreviewResult, markup: MessengerMarkup): string[][] {
  const payload = result.payload ?? null;
  if (payload === null) {
    return [];
  }
  let rows: string[][];
  switch (markup) {
    case "markdown":
      rows = [
        list(prop(payload.mattermost_attachment, "actions")).map((a) => text(prop(a, "name"))),
      ];
      break;
    case "mrkdwn":
      rows = (payload.slack_blocks ?? [])
        .filter((b) => prop(b, "type") === "actions")
        .map((b) => list(prop(b, "elements")).map(slackElementLabel));
      break;
    case "html":
      rows = (payload.telegram_keyboard ?? []).map((row) => row.map((b) => text(prop(b, "text"))));
      break;
    default:
      rows = [(payload.bridge_buttons ?? []).map((b) => text(prop(b, "label")))];
  }
  return rows.map((row) => row.filter((label) => label !== "")).filter((row) => row.length > 0);
}

/** The payload of a tab as the box shows it: JSON, and Telegram's HTML as it is with its keyboard after it. */
export function payloadText(result: TemplatePreviewResult, markup: MessengerMarkup): string {
  const payload = result.payload ?? {};
  switch (markup) {
    case "markdown":
      return JSON.stringify(payload.mattermost_attachment ?? null, null, 2);
    case "mrkdwn":
      return JSON.stringify(payload.slack_blocks ?? [], null, 2);
    case "html":
      return `${payload.telegram_html ?? ""}\n\n${JSON.stringify(
        { inline_keyboard: payload.telegram_keyboard ?? [] },
        null,
        2,
      )}`;
    default:
      return JSON.stringify(
        {
          body: result.output ?? "",
          layout: result.layout ?? null,
          buttons: payload.bridge_buttons ?? [],
        },
        null,
        2,
      );
  }
}

/**
 * "Show the payload": a button that reveals the exact payload of the tab in a box with its own scroll. A preview that
 * keeps the box open across its tabs holds whether it is open.
 */
export function MessageLayoutPayload({
  id,
  result,
  markup,
  open: held,
  onOpenChange,
}: {
  id: string;
  result: TemplatePreviewResult;
  markup: MessengerMarkup;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  const { t } = useTranslation();
  const [own, setOwn] = useState(false);
  const open = held ?? own;
  const setOpen = (next: boolean) => {
    setOwn(next);
    onOpenChange?.(next);
  };
  const boxId = `${id}-payload`;
  return (
    <div className="flex min-w-0 flex-col gap-2" data-testid="layout-payload-toggle">
      <div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-expanded={open}
          aria-controls={boxId}
          onClick={() => setOpen(!open)}
        >
          {open
            ? t("routes.messageLayout.preview.hidePayload")
            : t("routes.messageLayout.preview.showPayload")}
        </Button>
      </div>
      {open && (
        <pre
          id={boxId}
          role="region"
          tabIndex={0}
          aria-label={t("routes.messageLayout.preview.payloadOf", {
            messenger: messengerName(t, markup),
          })}
          className="max-h-80 max-w-full min-w-0 overflow-auto rounded-md border bg-background p-2 font-mono text-xs leading-5 whitespace-pre"
          data-testid="layout-payload"
        >
          {payloadText(result, markup)}
        </pre>
      )}
    </div>
  );
}
