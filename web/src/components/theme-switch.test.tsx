// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The theme switch in a real browser: the three buttons with the chosen one pressed and the line under them in English
// and Russian, a choice applied at once and saved with the newest name read just before, and a failed save put back.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { render } from "vitest-browser-react";

import type { Me, MeUpdate, Theme } from "../api/gen/model";
import i18n from "../i18n";
import { THEME_COPY_KEY, applyTheme } from "../lib/theme";
import { ThemeSwitch } from "./theme-switch";

/** The media query of the system's dark preference, which the test sets. */
let systemDark = false;

/** The profile on the server: what a read answers and an update changes. */
let profile: Me;
let requests: { method: string; body: unknown }[];
/** Holds the answer of the next update back until the test releases it. */
let holdUpdate: Promise<void> | undefined;
let failUpdate = false;

function me(theme: Theme, name = "Olga"): Me {
  return {
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the switch reads the name and the theme only
    user: { id: "US0000000000OL", name, login: "olga", time_zone: null } as Me["user"],
    permissions: [],
    theme,
  };
}

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": status < 300 ? "application/json" : "application/problem+json" },
  });
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  systemDark = false;
  profile = me("system");
  requests = [];
  holdUpdate = undefined;
  failUpdate = false;
  window.localStorage.removeItem(THEME_COPY_KEY);
  vi.spyOn(window, "matchMedia").mockImplementation((media) => {
    const query = { media, matches: systemDark, addEventListener() {}, removeEventListener() {} };
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the theme reads matches and the change event only
    return query as unknown as MediaQueryList;
  });
  vi.spyOn(window, "fetch").mockImplementation(async (input, init) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const method = (init?.method ?? "GET").toUpperCase();
    if (!url.endsWith("/api/v1/me")) {
      return json(404, { type: "not_found", title: "Not found", status: 404 });
    }
    const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    requests.push({ method, body });
    if (method === "GET") {
      return json(200, profile);
    }
    await holdUpdate;
    if (failUpdate) {
      return json(500, { type: "internal", title: "Internal error", status: 500 });
    }
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the switch sends a MeUpdate
    const change = body as MeUpdate;
    profile = {
      ...profile,
      user: { ...profile.user, name: change.name },
      theme: change.theme ?? profile.theme,
    };
    return json(200, profile);
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.removeItem(THEME_COPY_KEY);
  delete document.documentElement.dataset.theme;
});

async function renderSwitch(labelled = true) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <ThemeSwitch labelled={labelled} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

describe("the theme switch", () => {
  test("three buttons, the profile's theme pressed, and the line under them", async () => {
    const screen = await renderSwitch();
    const group = screen.getByRole("group", { name: "Theme" });
    await expect
      .element(group.getByRole("button", { name: "System" }))
      .toHaveAttribute("aria-pressed", "true");
    expect(
      group
        .getByRole("button")
        .elements()
        .map((b) => [b.textContent, b.getAttribute("aria-pressed")]),
    ).toEqual([
      ["System", "true"],
      ["Light", "false"],
      ["Dark", "false"],
    ]);
    await expect
      .element(screen.getByTestId("theme-status"))
      .toHaveTextContent("As in the system: now light.");
  });

  test("inside a labelled group, as in the user menu, it names no group of its own", async () => {
    const screen = await renderSwitch(false);
    await expect.element(screen.getByRole("button", { name: "System" })).toBeVisible();
    expect(screen.getByRole("group").elements()).toHaveLength(0);
  });

  test("System says what the system shows now", async () => {
    systemDark = true;
    const screen = await renderSwitch();
    await expect
      .element(screen.getByTestId("theme-status"))
      .toHaveTextContent("As in the system: now dark.");
  });

  test("a choice applies at once, then saves with the name read just before", async () => {
    let release: (() => void) | undefined;
    const screen = await renderSwitch();
    await expect
      .element(screen.getByRole("button", { name: "System" }))
      .toHaveAttribute("aria-pressed", "true");
    // Another tab renames the person after this one read the profile.
    profile = me("system", "Olga Petrova");
    requests = [];
    holdUpdate = new Promise((done) => {
      release = done;
    });

    await screen.getByRole("button", { name: "Dark" }).click();
    // Applied before the server answers.
    await vi.waitFor(() => expect(document.documentElement.dataset.theme).toBe("dark"));
    await expect
      .element(screen.getByRole("button", { name: "Dark" }))
      .toHaveAttribute("aria-pressed", "true");
    await expect.element(screen.getByTestId("theme-status")).toHaveTextContent("Always dark.");
    // While it is saved, the buttons take no other choice, and the clicked one keeps the focus.
    const light = screen.getByRole("button", { name: "Light" });
    await expect.element(light).toHaveAttribute("aria-disabled", "true");
    await expect.element(screen.getByRole("button", { name: "Dark" })).toHaveFocus();
    light.element().dispatchEvent(new MouseEvent("click", { bubbles: true }));
    expect(document.documentElement.dataset.theme).toBe("dark");
    release?.();

    await vi.waitFor(() => expect(window.localStorage.getItem(THEME_COPY_KEY)).toBe("dark"));
    await expect.element(light).not.toHaveAttribute("aria-disabled", "true");
    expect(requests).toEqual([
      { method: "GET", body: undefined },
      { method: "PUT", body: { name: "Olga Petrova", theme: "dark" } },
    ]);

    await screen.getByRole("button", { name: "Light" }).click();
    await expect.element(screen.getByTestId("theme-status")).toHaveTextContent("Always light.");
    await vi.waitFor(() => expect(window.localStorage.getItem(THEME_COPY_KEY)).toBe("light"));
    expect(document.documentElement.dataset.theme).toBe("light");

    await screen.getByRole("button", { name: "System" }).click();
    await expect
      .element(screen.getByTestId("theme-status"))
      .toHaveTextContent("As in the system: now light.");
    await vi.waitFor(() => expect(window.localStorage.getItem(THEME_COPY_KEY)).toBeNull());
    expect(profile.theme).toBe("system");
  });

  test("a failed save puts the profile's theme back and says why", async () => {
    profile = me("light");
    applyTheme("light");
    failUpdate = true;
    const screen = await renderSwitch();
    await expect
      .element(screen.getByRole("button", { name: "Light" }))
      .toHaveAttribute("aria-pressed", "true");
    await screen.getByRole("button", { name: "Dark" }).click();
    await expect.element(screen.getByRole("alert")).toBeVisible();
    await expect
      .element(screen.getByRole("button", { name: "Light" }))
      .toHaveAttribute("aria-pressed", "true");
    expect(document.documentElement.dataset.theme).toBe("light");
    expect(window.localStorage.getItem(THEME_COPY_KEY)).toBeNull();
  });

  test("in Russian", async () => {
    await i18n.changeLanguage("ru");
    const screen = await renderSwitch();
    const group = screen.getByRole("group", { name: "Тема" });
    await expect
      .element(group.getByRole("button", { name: "Как в системе" }))
      .toHaveAttribute("aria-pressed", "true");
    expect(
      group
        .getByRole("button")
        .elements()
        .map((b) => b.textContent),
    ).toEqual(["Как в системе", "Светлая", "Тёмная"]);
    await expect
      .element(screen.getByTestId("theme-status"))
      .toHaveTextContent("Как в системе: сейчас светлая.");
    await screen.getByRole("button", { name: "Тёмная" }).click();
    await expect.element(screen.getByTestId("theme-status")).toHaveTextContent("Всегда тёмная.");
    await screen.getByRole("button", { name: "Светлая" }).click();
    await expect.element(screen.getByTestId("theme-status")).toHaveTextContent("Всегда светлая.");
  });

  test("every text in both languages", () => {
    const en = i18n.getFixedT("en");
    const ru = i18n.getFixedT("ru");
    const keys = [
      "theme.title",
      "theme.system",
      "theme.light",
      "theme.dark",
      "theme.hint",
      "theme.status.systemLight",
      "theme.status.systemDark",
      "theme.status.light",
      "theme.status.dark",
    ] as const;
    expect(keys.map((k) => en(k))).toEqual([
      "Theme",
      "System",
      "Light",
      "Dark",
      "Applies at once, on this device and in your profile.",
      "As in the system: now light.",
      "As in the system: now dark.",
      "Always light.",
      "Always dark.",
    ]);
    expect(keys.map((k) => ru(k))).toEqual([
      "Тема",
      "Как в системе",
      "Светлая",
      "Тёмная",
      "Применяется сразу, на этом устройстве и в вашем профиле.",
      "Как в системе: сейчас светлая.",
      "Как в системе: сейчас тёмная.",
      "Всегда светлая.",
      "Всегда тёмная.",
    ]);
  });
});
