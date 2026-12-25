// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { FormProvider, useForm } from "react-hook-form";
import { I18nextProvider } from "react-i18next";
import { describe, expect, test } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";
import { z } from "zod";

import i18n from "../i18n";
import { defaults, detailed, managed, styles } from "../test/fixtures/message-profiles";
import {
  MessageProfileDefaults,
  presentationFields,
  presentationPatch,
} from "./message-profile-defaults";

const valid = "👩‍❤️‍💋‍👩";

const value = (emoji: string, color: string) => ({
  ...defaults,
  message_status_styles: { ...styles, storm: { emoji, color } },
});

function Editor() {
  const form = useForm({ defaultValues: defaults });
  return (
    <FormProvider {...form}>
      <MessageProfileDefaults profiles={[managed, detailed]} />
    </FormProvider>
  );
}

describe("Organization presentation", () => {
  test("omission preserves the old update and an empty list explicitly clears exclusions", () => {
    expect(presentationPatch(structuredClone(defaults), defaults)).toEqual({});
    expect(presentationPatch({ ...defaults, message_label_exclusions: [] }, defaults)).toEqual({
      message_label_exclusions: [],
    });
    const next = { ...styles, storm: { emoji: valid, color: "#AB0101" } };
    expect(presentationPatch({ ...defaults, message_status_styles: next }, defaults)).toEqual({
      message_status_styles: next,
    });
  });

  test("checks the generated input in code points with separate paths for emoji and colour", () => {
    const schema = z.object(presentationFields);
    expect(valid).toHaveLength(11);
    expect(schema.safeParse(value(valid, "#aB0123")).success).toBe(true);
    const invalid = schema.safeParse(value("👩🏿‍❤️‍💋‍👩", "#123"));
    expect(invalid.error?.issues.map((e) => e.path)).toEqual([
      ["message_status_styles", "storm", "emoji"],
      ["message_status_styles", "storm", "color"],
    ]);
  });

  test("offers no Team default and accepts the whole emoji without a UTF-16 maxlength", async () => {
    await i18n.changeLanguage("en");
    const router = createRouter({
      routeTree: createRootRoute({ component: Editor }),
      history: createMemoryHistory({ initialEntries: ["/"] }),
    });
    await render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={new QueryClient()}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </I18nextProvider>,
    );
    await expect
      .element(page.getByRole("combobox", { name: "Default Message profile" }))
      .toHaveValue(detailed.id);
    expect(page.getByRole("option", { name: "Payments" }).elements()).toHaveLength(0);
    const input = page.getByLabelText("Emoji for Storm");
    await userEvent.fill(input, valid);
    await expect.element(input).toHaveValue(valid);
    await userEvent.fill(page.getByLabelText("Colour of Storm"), "#abcdef");
    await expect.element(page.getByLabelText("Pick a colour for Storm")).toHaveValue("#abcdef");
  });
});
