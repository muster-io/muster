// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { beforeEach, expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { bridgeView } from "../lib/message-payload";
import { MessageBridgePreview } from "./message-bridge-preview";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

const envelope = {
  title: "#12 Queue",
  emoji: "🔴",
  body: "Body once",
  buttons: [{ label: "Ack", style: "primary" }],
};
const first = {
  id: "first",
  kind: "information",
  format: "plain",
  fallback: "Service / Pod",
  fields: [{ name: "Service", value: "Pod" }],
};
const middle = {
  id: "next",
  kind: "future",
  format: "future",
  fallback: "**Middle** [Label](https://example.org/) <img src=x>",
};
const last = { ...first, id: "last", format: "unknown", fallback: "Final" };
const layout = { show_number: true, show_status_word: false, blocks: [first, middle, last] };

test("Bridge keeps repeated kinds in order and renders unknown blocks and buttons inertly", async () => {
  const view = bridgeView({ assumed_limits: false, payload: { ...envelope, layout } }, false);
  await render(<MessageBridgePreview view={view} />);
  const visual = page.getByTestId("bridge-visual");
  const element = visual.element();
  expect(element.textContent).toMatch(
    /🔴 #12 Queue.*ServicePod.*Middle Label <img src=x>.*Final.*Ack$/,
  );
  expect(element.textContent).not.toContain("Body once");
  expect(element.querySelectorAll("button, a, img")).toHaveLength(0);
  expect(Array.from(element.querySelectorAll("li"), (item) => item.dataset.bridgeBlock)).toEqual([
    "first",
    "next",
    "last",
  ]);
});

test("Bridge discards the entire layout when its last block is damaged", async () => {
  const payload = {
    ...envelope,
    layout: { ...layout, blocks: [first, middle, { ...last, fallback: "" }] },
  };
  await render(
    <MessageBridgePreview view={bridgeView({ assumed_limits: false, payload }, false)} />,
  );
  const visual = page.getByTestId("bridge-visual").element();
  expect(visual.textContent?.match(/Body once/g)).toHaveLength(1);
  expect(visual.querySelector("li")).toBeNull();
  expect(visual.textContent).not.toContain("Middle");
});
