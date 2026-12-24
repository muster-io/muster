// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";
import { page } from "vitest/browser";

import { action, field, showBlock } from "../test/fixtures/message-blocks";

test("Heading keeps a number or title until a separate template supplies the title", async () => {
  const { value } = await showBlock("heading");
  await expect.element(field("Show block")).not.toBeInTheDocument();
  await expect.element(action("Remove block")).not.toBeInTheDocument();
  await field("Show Alert Group number").selectOptions("no");
  await field("Show Alert Group title").selectOptions("no");
  await expect.element(field("Show Alert Group title")).toHaveAttribute("aria-invalid", "true");
  await expect
    .element(page.getByRole("alert"))
    .toMatchTextContent("number, title or a heading template");
  await field("Template").fill("{{ .AlertGroup.Title }}");
  await expect.element(field("Show Alert Group title")).not.toBeInTheDocument();
  expect(value()).toEqual({
    show_number: false,
    show_title: false,
    template: "{{ .AlertGroup.Title }}",
  });
  await action("Reset Template").click();
  await action("Reset Show Alert Group number").click();
  expect(value()).toEqual({ show_title: false });
  await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
});

test.each(["summary", "description"])("%s edits only its own text fields", async (kind) => {
  const { value } = await showBlock(kind);
  await expect.element(field("Annotation name")).toHaveValue(kind);
  await field("Annotation name").fill("detail");
  await field("When values differ").selectOptions("per_alert");
  await field("Bold text").selectOptions("yes");
  await field("Character limit").fill("42");
  await field("Priority when shortening").selectOptions("high");
  await field("Template").fill("{{ .Status }}");
  await expect.element(field("Annotation name")).not.toBeInTheDocument();
  await action("Reset Template").click();
  expect(value()).toEqual({
    source: "detail",
    differences: "per_alert",
    bold: true,
    limit: 42,
    priority: "high",
  });
  await expect.element(field("Annotation name")).toHaveValue("detail");
});

test("Custom text retains its literal content across template and format changes", async () => {
  const { value } = await showBlock("custom_text", { text: "common" });
  await field("Text format").selectOptions("markdown");
  await field("Template").fill("**{{ .Status }}**");
  await expect.element(field("Text")).not.toBeInTheDocument();
  await action("Reset Template").click();
  expect(value()).toEqual({ format: "markdown", text: "common" });
  await action("Reset Text format").click();
  await expect.element(field("Text")).toHaveValue("common");
});
