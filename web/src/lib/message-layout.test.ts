// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The draft of a message layout (C-38.FR-2): a read layout becomes a draft and back unchanged; a block moves up and
// down and by a drop, never past either end; a hidden block keeps its place and its content; a field is added once and
// at most `message.layout_fields` of them; "Up to {N} values" takes 1 to 20; a refusal's pointer names its part.

import { describe, expect, test } from "vitest";

import { routeMessageLayout } from "../test/fixtures/message-layout";
import {
  LAYOUT_FIELDS_MAX,
  addField,
  alertsListedProblem,
  canAddField,
  draftOf,
  fieldKey,
  layoutOf,
  layoutPointerOf,
  moveBlock,
  moveBlockTo,
  removeField,
  sameLayout,
  showBlock,
} from "./message-layout";

describe("the draft of a layout", () => {
  test("a read layout becomes a draft and back unchanged", () => {
    const layout = routeMessageLayout({
      order: ["alerts", "fields", "text", "labels"],
      fields: [{ field: "firing_total" }, { field: "label", label: "cluster" }],
      show_description: false,
      alerts_listed: 3,
      show_links: false,
    });
    const back = layoutOf(draftOf(layout));
    expect(back).toEqual(layout);
    expect(sameLayout(back, layout)).toBe(true);
  });

  test("a layout with no fields reads as a hidden Fields block, and one without text as a hidden Text block", () => {
    const draft = draftOf(
      routeMessageLayout({ fields: [], show_summary: false, show_description: false }),
    );
    expect(draft.shown).toEqual({ fields: false, text: false, labels: true, alerts: true });
    // Showing the Text block again shows both of its parts.
    const shown = layoutOf(showBlock(draft, "text", true));
    expect(shown.show_summary).toBe(true);
    expect(shown.show_description).toBe(true);
  });

  test("a hidden block keeps its place and its content, and showing it again puts both back", () => {
    const draft = draftOf(routeMessageLayout({ order: ["text", "fields", "labels", "alerts"] }));
    const hidden = showBlock(draft, "fields", false);
    expect(layoutOf(hidden).fields).toEqual([]);
    expect(layoutOf(hidden).order).toEqual(["text", "fields", "labels", "alerts"]);
    expect(layoutOf(showBlock(hidden, "fields", true))).toEqual(layoutOf(draft));
    const noText = showBlock({ ...draft, showDescription: false }, "text", false);
    expect(layoutOf(noText).show_summary).toBe(false);
    expect(layoutOf(showBlock(noText, "text", true)).show_description).toBe(false);
  });

  test("an order with a block missing or twice reads with every block once", () => {
    const draft = draftOf(routeMessageLayout({ order: ["alerts", "alerts", "text"] }));
    expect(draft.order).toEqual(["alerts", "text", "fields", "labels"]);
  });

  test("a change of the switches, the fields, the order or the number makes another layout", () => {
    const base = routeMessageLayout();
    const draft = draftOf(base);
    expect(sameLayout(layoutOf({ ...draft, showLinks: false }), base)).toBe(false);
    expect(sameLayout(layoutOf({ ...draft, alertsListed: "6" }), base)).toBe(false);
    expect(sameLayout(layoutOf({ ...draft, alertsListed: "" }), base)).toBe(false);
    expect(sameLayout(layoutOf({ ...draft, order: moveBlock(draft.order, "alerts", -1) }), base)).toBe(
      false,
    );
    expect(sameLayout(layoutOf(addField(draft, { field: "firing_total" })), base)).toBe(false);
    expect(sameLayout(layoutOf({ ...draft, alertsListed: " 5 " }), base)).toBe(true);
  });
});

describe("moving a block", () => {
  const order = ["fields", "text", "labels", "alerts"] as const;

  test("up and down by one place, never past either end", () => {
    expect(moveBlock(order, "alerts", -1)).toEqual(["fields", "text", "alerts", "labels"]);
    expect(moveBlock(moveBlock(order, "alerts", -1), "alerts", -1)).toEqual([
      "fields",
      "alerts",
      "text",
      "labels",
    ]);
    expect(moveBlock(order, "fields", 1)).toEqual(["text", "fields", "labels", "alerts"]);
    expect(moveBlock(order, "fields", -1)).toEqual([...order]);
    expect(moveBlock(order, "alerts", 1)).toEqual([...order]);
  });

  test("by a drop before or after another block", () => {
    expect(moveBlockTo(order, "alerts", "text", true)).toEqual([
      "fields",
      "alerts",
      "text",
      "labels",
    ]);
    expect(moveBlockTo(order, "fields", "alerts", false)).toEqual([
      "text",
      "labels",
      "alerts",
      "fields",
    ]);
    expect(moveBlockTo(order, "text", "text", true)).toEqual([...order]);
  });
});

describe("the fields", () => {
  test("a field is added once, a label field once per label, and removed by its key", () => {
    let draft = draftOf(routeMessageLayout());
    draft = addField(draft, { field: "firing_total" });
    draft = addField(draft, { field: "firing_total" });
    draft = addField(draft, { field: "label", label: "cluster" });
    draft = addField(draft, { field: "label", label: "cluster" });
    draft = addField(draft, { field: "label", label: "pod" });
    draft = addField(draft, { field: "severity" });
    draft = addField(draft, { field: "label", label: "  " });
    expect(draft.fields.map(fieldKey)).toEqual([
      "severity",
      "route",
      "teams",
      "started",
      "firing_total",
      "label:cluster",
      "label:pod",
    ]);
    expect(layoutOf(draft).fields.slice(-2)).toEqual([
      { field: "label", label: "cluster" },
      { field: "label", label: "pod" },
    ]);
    draft = removeField(draft, "label:cluster");
    expect(draft.fields.map(fieldKey)).not.toContain("label:cluster");
  });

  test(`at most ${LAYOUT_FIELDS_MAX} fields are accepted`, () => {
    let draft = draftOf(routeMessageLayout({ fields: [] }));
    for (let i = 1; i <= LAYOUT_FIELDS_MAX; i++) {
      expect(canAddField(draft)).toBe(true);
      draft = addField(draft, { field: "label", label: `label${i}` });
    }
    expect(draft.fields).toHaveLength(LAYOUT_FIELDS_MAX);
    expect(canAddField(draft)).toBe(false);
    const eleventh = addField(draft, { field: "firing_total" });
    expect(eleventh).toBe(draft);
    expect(eleventh.fields).toHaveLength(LAYOUT_FIELDS_MAX);
  });
});

describe("the number of values in the Alert list", () => {
  test.each([
    ["1", null],
    ["20", null],
    ["5", null],
    ["0", "out_of_range"],
    ["21", "out_of_range"],
    ["2.5", "out_of_range"],
    ["-1", "out_of_range"],
    ["", "required"],
  ])("%j is %s", (text, problem) => {
    expect(alertsListedProblem(text)).toBe(problem);
  });
});

describe("the pointers of a refusal", () => {
  test.each([
    ["/message_layout/alerts_listed", "alerts_listed"],
    ["/message_layout/fields", "fields"],
    ["/message_layout/fields/3/label", "fields"],
    ["/message_layout/order/1", "layout"],
    ["/own_message_layout", "layout"],
    ["/message_labels/0", "labels"],
    ["/own_message_labels", "labels"],
    ["/name", null],
    ["/message_layouts", null],
  ])("%s names %s", (pointer, part) => {
    expect(layoutPointerOf(pointer)).toBe(part);
  });
});
