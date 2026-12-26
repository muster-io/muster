// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useTranslation } from "react-i18next";

import type { BridgeView } from "../lib/message-payload";
import { profileText } from "./message-profile-markup";

export function MissingLayout({ reason }: Pick<BridgeView, "reason">) {
  const { t } = useTranslation();
  switch (reason) {
    case "no_cached_info":
      return t("messagePayload.noInfo");
    case "structured_blocks_unsupported":
      return t("messagePayload.unsupported");
    case "no_visible_blocks":
      return t("messagePayload.noBlocks");
    default:
      return t("messagePayload.invalid");
  }
}

function Occurrence({ part }: { part: NonNullable<BridgeView["blocks"]>[number] }) {
  if (part.kind === "information" && part.format === "plain" && part.fields?.length) {
    return (
      <>
        {part.caption && <strong>{part.caption}</strong>}
        <dl className="grid min-w-0 gap-1">
          {part.fields.map((field, index) => (
            <div className="flex min-w-0 flex-wrap justify-between gap-x-2" key={index}>
              <dt className="text-muted-foreground">{field.name}</dt>
              <dd>{field.value}</dd>
            </div>
          ))}
        </dl>
      </>
    );
  }
  // Each occurrence's CommonMark includes the exact visible values, row
  // formatting and link labels. Do not infer omitted content from the draft.
  return profileText("commonmark", part.kind, part.fallback);
}

export function MessageBridgePreview({ view }: { view: BridgeView }) {
  const { t } = useTranslation();
  return (
    <div className="grid min-w-0 gap-2 wrap-anywhere" data-testid="bridge-visual">
      <p className="text-xs text-muted-foreground">{t("messagePayload.indicative")}</p>
      {!view.blocks && (
        <p className="text-xs">
          <MissingLayout reason={view.reason} />
        </p>
      )}
      <div className="grid min-w-0 gap-2 rounded-lg border-l-2 border-primary/60 bg-muted/30 p-3 whitespace-pre-wrap">
        {view.title && (
          <strong>
            {view.emoji} {view.title}
          </strong>
        )}
        {view.blocks ? (
          <ol className="grid min-w-0 divide-y">
            {view.blocks.map((part) => (
              <li
                key={part.id}
                className="min-w-0 py-2 first:pt-0 last:pb-0"
                data-bridge-block={part.id}
              >
                <Occurrence part={part} />
              </li>
            ))}
          </ol>
        ) : (
          <div>{profileText("commonmark", "text", view.body)}</div>
        )}
        {view.buttons.length > 0 && (
          <div className="flex min-w-0 flex-wrap gap-1">
            {view.buttons.map(({ label }, index) => (
              <span className="rounded border bg-background px-2 py-1 text-xs" key={index}>
                {label}
              </span>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
