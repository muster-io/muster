// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { z } from "zod";

import type { MessagePreviewTechnical, MessageProfilePreviewFormat } from "../api/gen/model";

// Payload is opaque adapter JSON. Only the optional Bridge visualization
// interprets fields. Never export a parsed subset or the surrounding draft.
const linkSchema = z.object({ label: z.string(), url: z.string() });
const links = z.array(linkSchema).optional();
const count = z.number().int().nonnegative().optional();
const items = z
  .array(
    z.object({
      name: z.string(),
      count,
      remaining: count,
      values: z.array(z.object({ value: z.string(), links })).optional(),
    }),
  )
  .optional();
const row = z
  .object({
    resolved: z.boolean(),
    resolved_emoji: z.string().min(1).optional(),
    line: z.string().optional(),
    labels: items,
    annotations: items,
    links,
  })
  .refine((value) => !value.resolved || !!value.resolved_emoji);

// api/bridge.yaml permits new kinds and formats. Their own fallback stays
// in its original position. An unusable occurrence invalidates the whole list.
const block = z.object({
  id: z.string().min(1),
  kind: z.string().min(1),
  format: z.string().min(1),
  fallback: z.string().regex(/\S/),
  origin: z.string().optional(),
  caption: z.string().optional(),
  text: z.string().optional(),
  bold: z.boolean().optional(),
  bold_names: z.boolean().optional(),
  fields: z.array(z.object({ name: z.string(), value: z.string() })).optional(),
  items,
  rows: z.array(row).optional(),
  firing_count: count,
  resolved_count: count,
  resolved_style: z.string().optional(),
  links,
});
const blocks = z
  .array(block)
  .min(1)
  .refine((parts) => new Set(parts.map((p) => p.id)).size === parts.length);
const threadLayout = z.strictObject({ blocks });
const rootLayout = threadLayout.extend({ show_number: z.boolean(), show_status_word: z.boolean() });
const labels = z.array(z.object({ label: z.string() }));

export function bridgeView(
  { payload, layout_unavailable_reason: reason }: MessagePreviewTechnical,
  reply: boolean,
) {
  const layout = (reply ? threadLayout : rootLayout).safeParse(payload.layout);
  const buttons = labels.safeParse(payload.buttons);
  return {
    title: !reply && typeof payload.title === "string" ? payload.title : "",
    emoji: !reply && typeof payload.emoji === "string" ? payload.emoji : "",
    body: typeof payload.body === "string" ? payload.body : "",
    buttons: buttons.data ?? [],
    blocks: layout.data?.blocks,
    reason: layout.success ? undefined : (reason ?? "invalid"),
  };
}

export type BridgeView = ReturnType<typeof bridgeView>;

const channels: Record<MessageProfilePreviewFormat, string> = {
  markdown: "mattermost",
  html: "telegram",
  mrkdwn: "slack",
  commonmark: "bridge",
};

export function downloadPayload(json: string, format: MessageProfilePreviewFormat, reply: boolean) {
  const link = document.createElement("a");
  const url = URL.createObjectURL(new Blob([json], { type: "application/json" }));
  try {
    link.href = url;
    link.download = `muster-${channels[format]}-${reply ? "reply" : "root"}.json`;
    link.click();
  } finally {
    URL.revokeObjectURL(url);
  }
}
