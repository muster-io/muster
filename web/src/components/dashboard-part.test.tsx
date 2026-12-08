// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A part of the dashboard in a real browser (C-40.FR-8, C-40.AC-7): its heading and hint, a skeleton while its read is
// pending, its own error with "Try again" that reads it again while another part keeps its numbers, and the reads again
// every refresh interval while the page is visible, held while it is hidden.

import { QueryClient, QueryClientProvider, focusManager } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { DashboardPart, useDashboardRead } from "./dashboard-part";

const MINUTE = 60 * 1000;

function Part({ name, read }: { name: string; read: () => Promise<number> }) {
  const query = useDashboardRead({ queryKey: ["part", name], queryFn: read });
  return (
    <DashboardPart
      title={name}
      hint={`What ${name} counts.`}
      reads={[query]}
      testId={`part-${name}`}
    >
      {() => <p data-testid={`value-${name}`}>{query.data}</p>}
    </DashboardPart>
  );
}

async function renderParts(parts: { name: string; read: () => Promise<number> }[]) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        {parts.map((p) => (
          <Part key={p.name} name={p.name} read={p.read} />
        ))}
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return queryClient;
}

function problem(status: number): Error {
  return Object.assign(new Error(`HTTP ${status}`), {
    type: "about:blank",
    title: `HTTP ${status}`,
    status,
  });
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  focusManager.setFocused(undefined);
});

afterEach(async () => {
  vi.useRealTimers();
  focusManager.setFocused(undefined);
  await i18n.changeLanguage("en");
});

describe("DashboardPart", () => {
  test("shows its heading and hint, a skeleton while it reads, then its numbers", async () => {
    let answer: ((value: number) => void) | undefined;
    await renderParts([{ name: "Alerts", read: () => new Promise((done) => (answer = done)) }]);
    const part = page.getByTestId("part-Alerts");
    await expect.element(part.getByRole("heading", { name: "Alerts", level: 3 })).toBeVisible();
    await expect.element(part.getByText("What Alerts counts.")).toBeVisible();
    await expect.element(part.getByTestId("dashboard-part-loading")).toBeVisible();
    answer?.(5);
    await expect.element(page.getByTestId("value-Alerts")).toHaveTextContent("5");
    await expect.element(part.getByTestId("dashboard-part-loading")).not.toBeInTheDocument();
  });

  test("a failing part shows its own error with Try again, and the others their numbers", async () => {
    let fail = true;
    let reads = 0;
    await renderParts([
      {
        name: "Broken",
        read: () => {
          reads++;
          return fail ? Promise.reject(problem(500)) : Promise.resolve(7);
        },
      },
      { name: "Fine", read: () => Promise.resolve(3) },
    ]);
    const broken = page.getByTestId("part-Broken");
    await expect.element(broken.getByTestId("dashboard-part-error")).toBeVisible();
    await expect
      .element(broken.getByRole("alert"))
      .toHaveTextContent("Something went wrong. Try again.");
    await expect.element(page.getByTestId("value-Fine")).toHaveTextContent("3");
    expect(
      page.getByTestId("part-Fine").getByTestId("dashboard-part-error").elements(),
    ).toHaveLength(0);

    fail = false;
    const before = reads;
    await broken.getByRole("button", { name: "Try again" }).click();
    await expect.element(page.getByTestId("value-Broken")).toHaveTextContent("7");
    expect(reads).toBe(before + 1);
  });

  test("a failure inside a read that answered is the part's error, and Try again reads it again", async () => {
    let reads = 0;
    function Partial() {
      const query = useDashboardRead({
        queryKey: ["part", "inner"],
        queryFn: () => {
          reads++;
          return Promise.resolve(reads);
        },
      });
      return (
        <DashboardPart
          title="Inner"
          hint="Fails inside."
          reads={[query]}
          error={query.data === 1 ? problem(500) : undefined}
          testId="part-inner"
        >
          {() => <p data-testid="value-inner">{query.data}</p>}
        </DashboardPart>
      );
    }
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={queryClient}>
          <Partial />
        </QueryClientProvider>
      </I18nextProvider>,
    );
    const part = page.getByTestId("part-inner");
    await expect.element(part.getByTestId("dashboard-part-error")).toBeVisible();
    await part.getByRole("button", { name: "Try again" }).click();
    await expect.element(page.getByTestId("value-inner")).toHaveTextContent("2");
  });

  test("says Try again in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderParts([{ name: "Broken", read: () => Promise.reject(problem(500)) }]);
    await expect.element(page.getByRole("button", { name: "Повторить" })).toBeVisible();
  });

  test("reads again every dashboard.refresh_interval while the page is visible, and not while it is hidden", async () => {
    // The interval and the clock of the reads' age are fake; setTimeout stays real for the browser's assertions.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    let reads = 0;
    await renderParts([
      {
        name: "Live",
        read: () => {
          reads++;
          return Promise.resolve(reads);
        },
      },
    ]);
    const value = page.getByTestId("value-Live");
    await expect.element(value).toHaveTextContent("1");
    await vi.advanceTimersByTimeAsync(4 * MINUTE);
    expect(reads).toBe(1);
    await vi.advanceTimersByTimeAsync(MINUTE);
    await expect.element(value).toHaveTextContent("2");

    // Hidden: TanStack Query holds the interval, however long.
    focusManager.setFocused(false);
    await vi.advanceTimersByTimeAsync(15 * MINUTE);
    expect(reads).toBe(2);

    // Shown again: the read, older than the interval, is read at once, and the interval goes on.
    focusManager.setFocused(true);
    await expect.element(value).toHaveTextContent("3");
    await vi.advanceTimersByTimeAsync(5 * MINUTE);
    await expect.element(value).toHaveTextContent("4");
  });

  test("uses dashboard.refresh_interval, 5 minutes, by default", async () => {
    const queryClient = await renderParts([{ name: "Slow", read: () => Promise.resolve(1) }]);
    await expect.element(page.getByTestId("value-Slow")).toHaveTextContent("1");
    const query = queryClient.getQueryCache().find({ queryKey: ["part", "Slow"] });
    const options = query?.observers[0]?.options;
    expect(options?.refetchInterval).toBe(5 * 60 * 1000);
    expect(options?.refetchIntervalInBackground).toBe(false);
  });
});
