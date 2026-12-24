// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { beforeEach, expect, test } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { editorDraft, movable, moveBlock, structure } from "../lib/message-profile-state";
import { commonLabels, operations } from "../test/fixtures/message-profiles";
import { MessageBlockTree } from "./message-block-tree";

const button = (name: string) => page.getByRole("button", { name, exact: true });

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

function Structure({ editable }: { editable: boolean }) {
  const [selected, select] = useState(commonLabels);
  const [draft, change] = useState(editorDraft(operations));
  const { blocks } = structure(draft);
  return (
    <I18nextProvider i18n={i18n}>
      <MessageBlockTree
        blocks={blocks}
        selected={selected}
        editable={editable}
        order={blocks.filter(movable).map((block) => block.id)}
        onSelect={select}
        onMove={(id, offset) => change(moveBlock(draft, false, id, offset))}
      />
    </I18nextProvider>
  );
}

test("keyboard moves preserve focus on the selected occurrence and the pointer reverses them", async () => {
  await render(<Structure editable />);
  const labels = button("Common Labels");
  const rows = page.getByRole("listitem");
  await labels.click();
  await userEvent.keyboard("{Alt>}{ArrowUp}{/Alt}");
  await expect.element(rows.nth(2)).toMatchTextContent("Common Labels");
  await expect.element(labels).toHaveFocus();
  await userEvent.keyboard("{Alt>}{ArrowUp}{/Alt}");
  await expect.element(rows.nth(1)).toMatchTextContent("Common Labels");
  await expect.element(labels).toHaveFocus();
  await expect.element(button("Move up")).toBeDisabled();
  await button("Move down").click();
  await expect.element(rows.nth(1)).toMatchTextContent("Group Labels");
  await expect.element(rows.nth(2)).toMatchTextContent("Common Labels");
  await expect.element(labels).toHaveAttribute("aria-pressed", "true");
  await button("Heading").click();
  await expect.element(button("Move down")).toBeDisabled();
  await expect.element(button("Move up")).toBeDisabled();
});

test("selection stays available to readers, keyboard and pointer moves do not", async () => {
  await render(<Structure editable={false} />);
  await button("Alerts").click();
  await userEvent.keyboard("{Alt>}{ArrowUp}{/Alt}");
  await expect.element(button("Alerts")).toHaveAttribute("aria-pressed", "true");
  await expect.element(page.getByRole("listitem").nth(2)).toMatchTextContent("Alerts");
  await expect.element(button("Move up")).not.toBeInTheDocument();
});
