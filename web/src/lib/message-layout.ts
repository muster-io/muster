// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The draft of a Route's message layout (C-38.FR-2) and its operations, shared by the editor's blocks and fields and by
// its preview: the four movable blocks in their order, each shown or hidden, the fields of the Fields block from the
// catalogue and the labels, the number of values in the Alert list and the other links. A hidden block keeps its
// place in the order and its content, so that showing it again puts both back; the layout a save sends has no field
// for a hidden Fields block or Text block, which it sends as no fields and as neither the summary nor the description.
// The limits are the built-in values of `message.layout_fields` and `route.message_layout_alerts_listed`, checked
// before a save; the server checks them again.

import type {
  RouteMessageLayout,
  RouteMessageLayoutBlock,
  RouteMessageLayoutField,
  RouteMessageLayoutFieldName,
} from "../api/gen/model";

/** `message.layout_fields`: the most fields a layout holds, the fields Slack takes in one section. */
export const LAYOUT_FIELDS_MAX = 10;
/** The bounds of `route.message_layout_alerts_listed`, the values the Alert list names. */
export const ALERTS_LISTED_MIN = 1;
export const ALERTS_LISTED_MAX = 20;

/** The four movable blocks in Muster's default order. */
export const LAYOUT_BLOCKS: readonly RouteMessageLayoutBlock[] = [
  "fields",
  "text",
  "labels",
  "alerts",
];

/** The fields of the catalogue other than a label, in the order "+ field" offers them. */
export const CATALOGUE_FIELDS = [
  "severity",
  "route",
  "teams",
  "started",
  "firing_total",
] as const satisfies readonly RouteMessageLayoutFieldName[];
export type CatalogueField = (typeof CATALOGUE_FIELDS)[number];

/** A field of the Fields block: one of the catalogue, or a label by its name. */
export type LayoutField = { field: CatalogueField } | { field: "label"; label: string };

/** The draft of a layout as the editor holds it. */
export interface LayoutDraft {
  order: RouteMessageLayoutBlock[];
  /** Whether each block shows; Fields and Text have no switch of their own in the API. */
  shown: Record<RouteMessageLayoutBlock, boolean>;
  fields: LayoutField[];
  showSummary: boolean;
  showDescription: boolean;
  /** The text of the field "Up to {N} values", kept as typed so that a value out of range can be shown and refused. */
  alertsListed: string;
  showLinks: boolean;
}

/** The key of a field, unique in a layout: the field's name, or `label:` and the label's name. */
export function fieldKey(f: LayoutField): string {
  return f.field === "label" ? `label:${f.label}` : f.field;
}

function isCatalogue(name: RouteMessageLayoutFieldName): name is CatalogueField {
  return CATALOGUE_FIELDS.some((c) => c === name);
}

/** The fields of a layout as the draft holds them; a label field without a name is left out, as a read leaves it. */
function fieldsOf(fields: readonly RouteMessageLayoutField[]): LayoutField[] {
  return fields.flatMap((f): LayoutField[] => {
    if (f.field === "label") {
      return f.label === undefined || f.label === "" ? [] : [{ field: "label", label: f.label }];
    }
    return isCatalogue(f.field) ? [{ field: f.field }] : [];
  });
}

/** The order with every block once, in the layout's order, and any block it lacks at the end. */
function orderOf(order: readonly RouteMessageLayoutBlock[]): RouteMessageLayoutBlock[] {
  const known = order.filter((b, i) => LAYOUT_BLOCKS.includes(b) && order.indexOf(b) === i);
  return [...known, ...LAYOUT_BLOCKS.filter((b) => !known.includes(b))];
}

/** The draft of a layout as it was read. A hidden Text block shows both of its parts again when it is shown. */
export function draftOf(layout: RouteMessageLayout): LayoutDraft {
  const text = layout.show_summary || layout.show_description;
  const fields = fieldsOf(layout.fields);
  return {
    order: orderOf(layout.order),
    shown: {
      fields: fields.length > 0,
      text,
      labels: layout.show_labels,
      alerts: layout.show_alerts,
    },
    fields,
    showSummary: text ? layout.show_summary : true,
    showDescription: text ? layout.show_description : true,
    alertsListed: String(layout.alerts_listed),
    showLinks: layout.show_links,
  };
}

/** The number of values typed in "Up to {N} values", or NaN when it is not a whole number. */
export function alertsListedOf(text: string): number {
  const trimmed = text.trim();
  return /^\d+$/.test(trimmed) ? Number(trimmed) : Number.NaN;
}

/** Why the number of values cannot be saved: `required` when empty, `out_of_range` outside 1 to 20; null when it can. */
export function alertsListedProblem(text: string): "required" | "out_of_range" | null {
  if (text.trim() === "") {
    return "required";
  }
  const n = alertsListedOf(text);
  return Number.isInteger(n) && n >= ALERTS_LISTED_MIN && n <= ALERTS_LISTED_MAX
    ? null
    : "out_of_range";
}

/** The layout the draft saves. Its `alerts_listed` is NaN while the typed number is not a whole number. */
export function layoutOf(draft: LayoutDraft): RouteMessageLayout {
  return {
    order: [...draft.order],
    fields: draft.shown.fields
      ? draft.fields.map((f) =>
          f.field === "label" ? { field: "label", label: f.label } : { field: f.field },
        )
      : [],
    show_summary: draft.shown.text && draft.showSummary,
    show_description: draft.shown.text && draft.showDescription,
    show_labels: draft.shown.labels,
    show_alerts: draft.shown.alerts,
    alerts_listed: alertsListedOf(draft.alertsListed),
    show_links: draft.showLinks,
  };
}

/** The keys of a layout's fields in their order, as one string. */
function fieldKeys(layout: RouteMessageLayout): string {
  return fieldsOf(layout.fields).map(fieldKey).join("\n");
}

/** Whether two layouts render the same: the same order, fields and switches. */
export function sameLayout(a: RouteMessageLayout, b: RouteMessageLayout): boolean {
  return (
    orderOf(a.order).join() === orderOf(b.order).join() &&
    fieldKeys(a) === fieldKeys(b) &&
    a.show_summary === b.show_summary &&
    a.show_description === b.show_description &&
    a.show_labels === b.show_labels &&
    a.show_alerts === b.show_alerts &&
    a.show_links === b.show_links &&
    // NaN, a number not typed in full, differs from every saved number.
    a.alerts_listed === b.alerts_listed
  );
}

/** Whether the draft holds the field. */
export function hasField(draft: LayoutDraft, f: LayoutField): boolean {
  const key = fieldKey(f);
  return draft.fields.some((x) => fieldKey(x) === key);
}

/** Whether "+ field" may add another field. */
export function canAddField(draft: LayoutDraft): boolean {
  return draft.fields.length < LAYOUT_FIELDS_MAX;
}

/** The draft with the field added at the end; unchanged when it is there already or the Fields block is full. */
export function addField(draft: LayoutDraft, f: LayoutField): LayoutDraft {
  if (hasField(draft, f) || !canAddField(draft) || (f.field === "label" && f.label.trim() === "")) {
    return draft;
  }
  const added: LayoutField = f.field === "label" ? { field: "label", label: f.label.trim() } : f;
  return { ...draft, fields: [...draft.fields, added] };
}

/** The draft without the field of the key. */
export function removeField(draft: LayoutDraft, key: string): LayoutDraft {
  return { ...draft, fields: draft.fields.filter((f) => fieldKey(f) !== key) };
}

/** The order with the block moved one place up (-1) or down (1); unchanged at either end. */
export function moveBlock(
  order: readonly RouteMessageLayoutBlock[],
  block: RouteMessageLayoutBlock,
  step: -1 | 1,
): RouteMessageLayoutBlock[] {
  const from = order.indexOf(block);
  const to = from + step;
  if (from < 0 || to < 0 || to >= order.length) {
    return [...order];
  }
  const next = [...order];
  next.splice(from, 1);
  next.splice(to, 0, block);
  return next;
}

/** The order with the block dropped before or after the target block. */
export function moveBlockTo(
  order: readonly RouteMessageLayoutBlock[],
  block: RouteMessageLayoutBlock,
  target: RouteMessageLayoutBlock,
  before: boolean,
): RouteMessageLayoutBlock[] {
  if (block === target) {
    return [...order];
  }
  const rest = order.filter((b) => b !== block);
  const at = rest.indexOf(target);
  if (at < 0) {
    return [...order];
  }
  rest.splice(before ? at : at + 1, 0, block);
  return rest;
}

/** The draft with the block shown or hidden; its place and its content stay. */
export function showBlock(
  draft: LayoutDraft,
  block: RouteMessageLayoutBlock,
  shown: boolean,
): LayoutDraft {
  return { ...draft, shown: { ...draft.shown, [block]: shown } };
}

/** Where a refusal of a save points in the layout. */
export type LayoutPointer = "alerts_listed" | "fields" | "layout" | "labels" | null;

/** The part of the editor that the pointer of a refusal names, or null for a pointer outside the layout and labels. */
export function layoutPointerOf(pointer: string): LayoutPointer {
  if (pointer === "/message_layout/alerts_listed") {
    return "alerts_listed";
  }
  if (pointer === "/message_layout/fields" || pointer.startsWith("/message_layout/fields/")) {
    return "fields";
  }
  if (
    pointer === "/message_layout" ||
    pointer.startsWith("/message_layout/") ||
    pointer === "/own_message_layout"
  ) {
    return "layout";
  }
  if (
    pointer === "/message_labels" ||
    pointer.startsWith("/message_labels/") ||
    pointer === "/own_message_labels"
  ) {
    return "labels";
  }
  return null;
}
