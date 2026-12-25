// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Fields block of the message layout editor in a real browser, against a stubbed API (C-38.FR-2, C-38.AC-10):
// the chips in their order; "+ field" offers the catalogue and the labels of the Route's recent Alert Groups with an
// example value; "Firing / total" and the label `cluster` are added once each; a chip is removed; at ten fields "+
// field" is unavailable and the limit is named; the hint about Mattermost; read-only chips — in English and Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { type LayoutField, addField, draftOf, fieldKey, removeField } from "../lib/message-layout";
import { LAYOUT_ROUTE_ID, routeMessageLayout } from "../test/fixtures/message-layout";
import { MessageLayoutFields } from "./message-layout-fields";

let latest: LayoutField[] = [];
let suggestionReads = 0;

/** Keeps the fields the block holds last, for the assertions. */
function remember(fields: LayoutField[]): void {
  latest = fields;
}

function Harness({
  initial,
  readOnly = false,
}: {
  initial: LayoutField[] | undefined;
  readOnly?: boolean;
}) {
  const [draft, setDraft] = useState(() => {
    const d = draftOf(routeMessageLayout());
    return initial === undefined ? d : { ...d, fields: initial };
  });
  useEffect(() => remember(draft.fields), [draft.fields]);
  return (
    <MessageLayoutFields
      id="fields"
      fields={draft.fields}
      routeId={LAYOUT_ROUTE_ID}
      readOnly={readOnly}
      onAdd={(f) => setDraft((d) => addField(d, f))}
      onRemove={(key) => setDraft((d) => removeField(d, key))}
    />
  );
}

async function renderFields(initial?: LayoutField[], readOnly = false) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <Harness initial={initial} readOnly={readOnly} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  await expect.element(page.getByTestId("layout-fields")).toBeVisible();
}

const chips = () =>
  page
    .getByTestId("layout-field")
    .elements()
    .map((e) => e.getAttribute("data-key"));
const button = (name: string) => page.getByRole("button", { name, exact: true });

beforeEach(async () => {
  await i18n.changeLanguage("en");
  suggestionReads = 0;
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    if (url === `/api/v1/routes/${LAYOUT_ROUTE_ID}/label-suggestions`) {
      suggestionReads++;
      return Promise.resolve(
        new Response(
          JSON.stringify({
            items: [
              { label: "cluster", example_value: "prod", alert_group_count: 3 },
              { label: "pod", example_value: "checkout-api-7d9f4", alert_group_count: 2 },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      );
    }
    return Promise.resolve(new Response("{}", { status: 404 }));
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

describe("the fields", () => {
  test("'+ field' adds 'Firing / total' and the label cluster once each, with the catalogue and the suggestions", async () => {
    await renderFields();
    expect(chips()).toEqual(["severity", "route", "teams", "started"]);
    await expect
      .element(page.getByTestId("layout-fields-hint"))
      .toHaveTextContent(
        "In Mattermost, fields in a Message profile follow the block order. Fields in the attachment grid always appear below the text.",
      );
    expect(page.getByTestId("layout-fields-panel").elements()).toHaveLength(0);
    expect(suggestionReads).toBe(0);
    // The text of the button is "+ field" alone, with no icon beside it.
    expect(button("+ field").element().textContent).toBe("+ field");
    expect(button("+ field").element().querySelector("svg")).toBeNull();

    await button("+ field").click();
    const panel = page.getByTestId("layout-fields-panel");
    await expect.element(button("+ field")).toHaveAttribute("aria-expanded", "true");
    await expect.element(panel.getByText("Catalogue")).toBeVisible();
    const catalogue = panel
      .getByTestId("layout-field-catalogue")
      .elements()
      .map((e) => [e.textContent, e.hasAttribute("disabled")]);
    expect(catalogue).toEqual([
      ["Severity", true],
      ["Route", true],
      ["Teams", true],
      ["Started", true],
      ["Firing / total", false],
    ]);
    await expect.element(panel.getByText("From recent Alert Groups of the Route")).toBeVisible();
    await expect.element(button("cluster — e.g. prod")).toBeVisible();
    await expect.element(button("pod — e.g. checkout-api-7d9f4")).toBeVisible();

    await button("Firing / total").click();
    await button("cluster — e.g. prod").click();
    expect(chips()).toEqual([
      "severity",
      "route",
      "teams",
      "started",
      "firing_total",
      "label:cluster",
    ]);
    expect(latest.map(fieldKey)).toEqual(chips());
    // Each field once: "Firing / total" is unavailable now and cluster is no longer offered.
    await expect.element(button("Firing / total")).toBeDisabled();
    await expect.element(button("cluster — e.g. prod")).not.toBeInTheDocument();
    await expect.element(page.getByRole("status")).toHaveTextContent("Added cluster");
    // Once every suggested label is a field, the panel says so in words of its own.
    await button("pod — e.g. checkout-api-7d9f4").click();
    await expect
      .element(page.getByTestId("layout-fields-suggest-empty"))
      .toHaveTextContent("All suggested labels are already fields.");
  });

  test("a chip is removed, and the focus goes to the next one", async () => {
    await renderFields();
    await button("Remove Route").click();
    expect(chips()).toEqual(["severity", "teams", "started"]);
    await expect
      .poll(() => document.activeElement?.getAttribute("aria-label"))
      .toBe("Remove Teams");
    await expect.element(page.getByRole("status")).toHaveTextContent("Removed Route");
  });

  test("at ten fields '+ field' is unavailable and the limit is named", async () => {
    const nine: LayoutField[] = Array.from({ length: 9 }, (_, i) => ({
      field: "label",
      label: `l${i}`,
    }));
    await renderFields(nine);
    await button("+ field").click();
    await button("Firing / total").click();
    expect(chips()).toHaveLength(10);
    // The panel closes and the focus goes to "+ field", unavailable but focusable, which names the limit.
    await expect.element(page.getByTestId("layout-fields-panel")).not.toBeInTheDocument();
    const add = button("+ field");
    await expect.element(add).toHaveAttribute("aria-disabled", "true");
    await expect.element(add).not.toHaveAttribute("disabled");
    await expect.poll(() => document.activeElement?.id).toBe("fields-add");
    const limit = page.getByTestId("layout-fields-limit");
    await expect.element(limit).toHaveTextContent("At most 10 fields: remove one to add another.");
    await expect.element(add).toHaveAttribute("aria-describedby", limit.element().id);
    // Pressing it from the keyboard opens nothing.
    await userEvent.keyboard("{Enter}");
    expect(page.getByTestId("layout-fields-panel").elements()).toHaveLength(0);
    expect(chips()).toHaveLength(10);
    // Removing one makes "+ field" available again.
    await button("Remove l0").click();
    await expect.element(add).toHaveAttribute("aria-disabled", "false");
    await expect.element(limit).not.toBeInTheDocument();
  });

  test("the limit, the catalogue and the hint in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderFields(Array.from({ length: 10 }, (_, i) => ({ field: "label", label: `l${i}` })));
    await expect.element(button("+ поле")).toHaveAttribute("aria-disabled", "true");
    await expect
      .element(page.getByTestId("layout-fields-limit"))
      .toHaveTextContent("Не больше 10 полей: уберите одно, чтобы добавить другое.");
    await expect
      .element(page.getByTestId("layout-fields-hint"))
      .toHaveTextContent(
        "В Mattermost поля профиля сообщений следуют порядку блоков. Поля в таблице вложения всегда идут под текстом.",
      );
  });

  test("the catalogue in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderFields();
    await button("+ поле").click();
    const names = page
      .getByTestId("layout-field-catalogue")
      .elements()
      .map((e) => e.textContent);
    expect(names).toEqual(["Важность", "Маршрут", "Команды", "Начало", "Горят / всего"]);
    await expect.element(button("cluster — напр. prod")).toBeVisible();
  });

  test("read-only, the chips without a remove button or '+ field'", async () => {
    await renderFields(undefined, true);
    expect(chips()).toEqual(["severity", "route", "teams", "started"]);
    expect(page.getByRole("button").elements()).toHaveLength(0);
  });
});
