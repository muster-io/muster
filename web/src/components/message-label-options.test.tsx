// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";
import { page, userEvent } from "vitest/browser";

import { action, field, showBlock } from "../test/fixtures/message-blocks";

test("a source key can be a prefix of a new key during uninterrupted typing", async () => {
  const { value } = await showBlock("labels", { aliases: { pod: "Pod" } });
  await action("Add display name").click();
  const key = field("Original name").nth(1);
  await key.click();
  await userEvent.keyboard("pod_id");
  await expect.element(key).toHaveValue("pod_id");
  await field("Display names · pod_id").fill("Pod ID");
  expect(value()).toEqual({ aliases: { pod: "Pod", pod_id: "Pod ID" } });
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});

test("display aliases never rename the selected, excluded, or explicitly allowed original keys", async () => {
  const { value } = await showBlock("labels");
  await field("Label source").selectOptions("common");
  await field("Label names").fill("cluster\npod_id");
  await field("Exclude label names").fill("zone\npod_*");
  await field("Always include these keys").fill("pod_id");
  await action("Add display name").click();
  await field("Original name").fill("pod_id");
  await field("Display names · pod_id").fill("Pod");
  await expect.element(page.getByText(/compares the original names/)).toBeVisible();
  await expect.element(field("Multiple label values")).not.toBeInTheDocument();
  expect(value()).toEqual({
    source: "common",
    labels: ["cluster", "pod_id"],
    exclude: ["zone", "pod_*"],
    allow: ["pod_id"],
    aliases: { pod_id: "Pod" },
  });
  await field("Repeat values shown earlier").selectOptions("yes");
  await field("Apply Organization exclusions").selectOptions("no");
  await field("Always include these keys").fill("");
  await field("Label layout").selectOptions("values");
  await expect.element(field("Bold label names")).not.toBeInTheDocument();
  expect(value()).toMatchObject({
    repeat: true,
    inherit_exclusions: false,
    allow: [],
    aliases: { pod_id: "Pod" },
  });
});

test("aggregated values distinguish their implicit limit from an explicit five", async () => {
  const { value } = await showBlock("labels", { source: "aggregate" });
  await field("Multiple label values").selectOptions("unique");
  await expect.element(field("Maximum distinct values")).toHaveValue(5);
  expect(value()).toEqual({ source: "aggregate", distinct_values: "unique" });
  await action("Pin Maximum distinct values").click();
  expect(value()).toMatchObject({ distinct_limit: 5 });
  await action("Reset Maximum distinct values").click();
  expect(value()).not.toHaveProperty("distinct_limit");
});

test("Annotations start per Alert with no exclusion, layout or label controls", async () => {
  const { value } = await showBlock("annotations");
  await expect.element(field("When values differ")).toHaveValue("per_alert");
  await expect.element(field("Exclude label names")).not.toBeInTheDocument();
  await expect.element(field("Label source")).not.toBeInTheDocument();
  await field("Annotation names").fill("zone\ndetail");
  await field("When values differ").selectOptions("unique");
  await action("Pin Repeat values shown earlier").click();
  expect(value()).toEqual({
    annotations: ["zone", "detail"],
    differences: "unique",
    repeat: false,
  });
});
