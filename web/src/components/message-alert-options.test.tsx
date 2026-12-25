// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";
import { page } from "vitest/browser";

import { action, field, showBlock } from "../test/fixtures/message-blocks";

test.each(["en", "ru"] as const)(
  "literal keys remain literal in a read and in the %s preview hint",
  async (language) => {
    await showBlock(
      "alerts",
      { labels: ["all", "selected"] },
      {
        language,
        readOnly: true,
        preview: { labels: ["selected", "all"] },
      },
    );
    await expect.element(page.getByText("all, selected", { exact: true })).toBeVisible();
    await expect
      .element(
        page.getByText(
          language === "en"
            ? "Preview · Route · selected, all"
            : "Предпросмотр · Маршрут · selected, all",
          { exact: true },
        ),
      )
      .toBeVisible();
  },
);

test("a compact conflict describes the format control and preserves both named labels through D", async () => {
  const { value } = await showBlock("alerts");
  await field("Labels per Alert").selectOptions("names");
  await field("Label names").fill("pod\ninstance");
  const format = field("Alert format");
  await format.selectOptions("a");
  await expect.element(format).toHaveAttribute("aria-invalid", "true");
  const description = document.getElementById(
    format.element().getAttribute("aria-describedby") ?? "",
  );
  expect(description?.textContent).toContain("Format A needs one label");
  expect(description?.textContent).toContain("D allows descriptions");
  await format.selectOptions("d");
  await expect.element(field("Label names")).toHaveValue("pod\ninstance");
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  expect(value()).toEqual({ labels: ["pod", "instance"], format: "d" });
});

test("limits, sort keys and marking do not overwrite hidden defaults", async () => {
  const { value } = await showBlock("alerts");
  await expect.element(field("Alert limit")).toHaveValue(5);
  await expect.element(field("Mark resolved Alerts")).toHaveValue("strike");
  await field("Alert limit").fill("21");
  await expect.element(page.getByRole("alert")).toMatchTextContent("1 to 20");
  await field("Alert limit").fill("20");
  await field("Firing Alert order").selectOptions("label");
  await field("Sort firing Alerts by label").fill("zone");
  await field("Resolved Alert order").selectOptions("label");
  await field("Sort resolved Alerts by label").fill("pod");
  await field("Include resolved Alerts").selectOptions("no");
  await expect.element(field("Mark resolved Alerts")).not.toBeInTheDocument();
  expect(value()).toEqual({
    limit: 20,
    order: "label",
    order_label: "zone",
    resolved_order: "label",
    resolved_order_label: "pod",
    show_resolved: false,
  });
  await action("Reset Include resolved Alerts").click();
  await expect.element(field("Sort resolved Alerts by label")).toHaveValue("pod");
  expect(value()).not.toHaveProperty("show_resolved");
  await field("Alert line template").fill("{{ .Alert.Labels.pod }}");
  expect(value()).toMatchObject({ template: "{{ .Alert.Labels.pod }}" });
});
