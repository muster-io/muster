// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The step-by-step test of a Destination in a real browser: "Start" makes a run from the source and the Severity level
// and shows its first step; "Next: {step}" makes each step only when pressed, in order, and is disabled while one is
// being made; the last step ends the run. A failed step offers "Try again", which makes the same step again, and no
// "Next:"; "End the test" ends the run, and its Test messages stay. A 404 says the test ended after an hour without a
// step and offers "Start" again, whether a step or the reading of the run found it; a 409 reads the run again. While
// a messenger's run is open the page reads it for the presses that reached Muster; a Slack, Telegram or Bridge bot
// cannot press its own button, which the page says; an outgoing webhook's run is not read. Two runs on one page go on
// without touching each other. An Alert Group no longer offered sends the selector back to the example. In English and
// Russian, with the Russian plural of the presses.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type {
  Destination,
  DestinationTestPress,
  DestinationTestStepResult,
  Permission,
  Session,
} from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { TEST_RUN_STEPS } from "../lib/destination-test-run";
import {
  bridgeDestination,
  mattermostDestination,
  slackDestination,
  telegramDestination,
  webhookDestination,
} from "../test/fixtures/destinations";
import { runRequest, stepResult, testPress, testRun } from "../test/fixtures/destination-test-run";
import { DestinationStepTest, PRESS_POLL_MS } from "./destination-step-test";
import { EXAMPLE, type PickedSource } from "./test-source-picker";

const ID = "DS0000000000MM";
const RUN = "DT0000000000R1";
const RUNS = `/api/v1/destinations/${ID}/test-runs`;
const MM: Destination = mattermostDestination({ id: ID, name: "infra-critical" });

interface Call {
  method: string;
  url: string;
  body: string;
}

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function problem(status: number, code?: string): Response {
  return json(status, { type: "about:blank", title: "Refused", status, code });
}

/** Answers each call with answer's Response; a call it leaves unanswered never answers. */
function fakeApi(answer: (call: Call, calls: Call[]) => Promise<Response> | Response | undefined) {
  const calls: Call[] = [];
  vi.spyOn(window, "fetch").mockImplementation(async (input, init) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const call: Call = {
      method: (init?.method ?? "GET").toUpperCase(),
      url,
      body: typeof init?.body === "string" ? init.body : "",
    };
    calls.push(call);
    const res = await answer(call, calls);
    return res ?? new Promise<Response>(() => undefined);
  });
  return calls;
}

function isStep(c: Call, run = RUN): boolean {
  return c.method === "POST" && c.url === `${RUNS}/${run}/steps`;
}

function isRead(c: Call, run = RUN): boolean {
  return c.method === "GET" && c.url === `${RUNS}/${run}`;
}

function providers(
  children: ReactNode,
  permissions: Permission[] = ["destinations:read", "destinations:test"],
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  }),
) {
  const read: SessionRead = {
    session: {
      state: "active",
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the test reads only the Permissions
      user: { id: "SR0000000000AA", name: "Admin", time_zone: "UTC" } as Session["user"],
      csrf_token: "csrf",
      expires_at: "2026-12-09T12:00:00Z",
      idle_expires_at: "2026-12-09T12:00:00Z",
      docs_version: "latest",
      method: "local",
      permissions,
    },
    ended: false,
  };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </I18nextProvider>
  );
}

function StepTest({
  destination = MM,
  source = EXAMPLE,
  onSourceGone = () => undefined,
}: {
  destination?: Destination;
  source?: PickedSource;
  onSourceGone?: () => void;
}) {
  return (
    <DestinationStepTest destination={destination} source={source} onSourceGone={onSourceGone} />
  );
}

function titles(scope: ParentNode = document): string[] {
  return Array.from(scope.querySelectorAll('[data-testid="test-run-step-title"]')).map(
    (e) => e.textContent ?? "",
  );
}

function nextButtons(): number {
  return Array.from(document.querySelectorAll("button")).filter((b) =>
    (b.textContent ?? "").startsWith("Next:"),
  ).length;
}

async function start(name = "Start"): Promise<void> {
  await page.getByRole("button", { name, exact: true }).click();
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

describe("DestinationStepTest", () => {
  test("starts a run from the source and the Severity level and makes each step only when pressed, in order", async () => {
    let release: (() => void) | undefined;
    const calls = fakeApi((c, all) => {
      if (c.method === "POST" && c.url === RUNS) {
        return json(201, testRun());
      }
      if (isStep(c)) {
        const name = TEST_RUN_STEPS[all.filter((x) => isStep(x)).length] ?? "unresolve";
        if (name === "new_alert") {
          return new Promise<void>((resolve) => {
            release = resolve;
          }).then(() => json(201, stepResult(name)));
        }
        return json(201, stepResult(name));
      }
      if (isRead(c)) {
        return json(200, testRun());
      }
      return undefined;
    });
    await render(providers(<StepTest />));
    const severity = page.getByLabelText("Severity level");
    await expect.element(severity).toHaveDisplayValue("The source's");
    await userEvent.selectOptions(severity, "critical");
    await start();
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("Created: Sent");
    expect(JSON.parse(calls.find((c) => c.method === "POST")?.body ?? "")).toEqual({
      source: { kind: "example" },
      severity_level: "critical",
    });
    await expect
      .element(page.getByTestId("test-run-source"))
      .toHaveTextContent("Based on: Example · Severity level: critical");
    // The form gives way to the run; no step is made on its own.
    await expect
      .element(page.getByRole("button", { name: "Start", exact: true }))
      .not.toBeInTheDocument();
    expect(calls.filter((c) => isStep(c))).toHaveLength(0);

    await page.getByRole("button", { name: "Next: New Alert" }).click();
    await expect.element(page.getByRole("button", { name: "Next: New Alert" })).toBeDisabled();
    await expect.element(page.getByRole("button", { name: "End the test" })).toBeDisabled();
    await expect.element(page.getByTestId("test-run-making")).toHaveTextContent("Making the step…");
    release?.();
    await expect.element(page.getByRole("button", { name: "Next: Acknowledge" })).toBeEnabled();
    expect(titles()).toEqual(["Created: Sent", "New Alert: Sent"]);
    for (const next of ["Acknowledge", "Reminder", "Takeover", "Snooze", "Resolve", "Unresolve"]) {
      await page.getByRole("button", { name: `Next: ${next}` }).click();
      await expect.poll(() => titles().at(-1)).toBe(`${next}: Sent`);
    }
    expect(titles()).toEqual([
      "Created: Sent",
      "New Alert: Sent",
      "Acknowledge: Sent",
      "Reminder: Sent",
      "Takeover: Sent",
      "Snooze: Sent",
      "Resolve: Sent",
      "Unresolve: Sent",
    ]);
    expect(calls.filter((c) => isStep(c))).toHaveLength(7);
    // The last step ended the run: "Next:" stops, and "Start" is offered again.
    await expect
      .element(page.getByTestId("test-run-ended"))
      .toHaveTextContent(
        "Every step was made, so the test has ended. Its Test messages stay in the Destination.",
      );
    expect(nextButtons()).toBe(0);
    await expect.element(page.getByRole("button", { name: "Start", exact: true })).toBeVisible();
    await expect
      .element(page.getByRole("button", { name: "End the test" }))
      .not.toBeInTheDocument();
  });

  test("a failed step offers Try again, which makes the same step, and End the test ends the run", async () => {
    const answers: DestinationTestStepResult[] = [
      stepResult("new_alert", {
        requests: [runRequest({ name: "update", error_class: "transient", response_status: 500 })],
      }),
      stepResult("new_alert"),
      stepResult("acknowledge", {
        requests: [runRequest({ name: "update", error_class: "limited", request: undefined })],
      }),
    ];
    const calls = fakeApi((c) => {
      if (c.method === "POST" && c.url === RUNS) {
        return json(201, testRun());
      }
      if (isStep(c)) {
        const next = answers.shift();
        return next === undefined ? problem(500) : json(201, next);
      }
      if (c.method === "DELETE" && c.url === `${RUNS}/${RUN}`) {
        return new Response(null, { status: 204 });
      }
      if (isRead(c)) {
        return json(200, testRun());
      }
      return undefined;
    });
    await render(providers(<StepTest />));
    await start();
    await page.getByRole("button", { name: "Next: New Alert" }).click();
    await expect
      .element(page.getByTestId("test-run-step-title").nth(1))
      .toHaveTextContent("New Alert: No answer or a temporary error");
    await expect
      .element(page.getByTestId("test-run-failed"))
      .toHaveTextContent(
        "This step failed, so the test stops here: try the step again or end the test.",
      );
    expect(nextButtons()).toBe(0);
    await page.getByRole("button", { name: "Try again" }).click();
    await expect.element(page.getByRole("button", { name: "Next: Acknowledge" })).toBeVisible();
    // The step tried again took the failed one's place.
    expect(titles()).toEqual(["Created: Sent", "New Alert: Sent"]);
    expect(calls.filter((c) => isStep(c))).toHaveLength(2);
    await expect.element(page.getByTestId("test-run-failed")).not.toBeInTheDocument();

    // limited is a failed step too.
    await page.getByRole("button", { name: "Next: Acknowledge" }).click();
    await expect
      .element(page.getByTestId("test-run-step-title").nth(2))
      .toHaveTextContent(
        "Acknowledge: The messenger is busy; nothing was sent. Try again in a few seconds.",
      );
    await expect.element(page.getByRole("button", { name: "Try again" })).toBeVisible();

    await page.getByRole("button", { name: "End the test" }).click();
    await expect
      .element(page.getByTestId("test-run-ended"))
      .toHaveTextContent("The test is ended. Its Test messages stay in the Destination.");
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.url)).toEqual([
      `${RUNS}/${RUN}`,
    ]);
    await expect.element(page.getByRole("button", { name: "Start", exact: true })).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    // The steps made stay on the page.
    expect(titles()).toHaveLength(3);
  });

  test("a 404 says the test ended after an hour without a step and offers Start again; a 409 reads the run", async () => {
    let stepCalls = 0;
    const second = testRun({ id: "DT0000000000R2" });
    const calls = fakeApi((c) => {
      if (c.method === "POST" && c.url === RUNS) {
        return json(201, stepCalls === 0 ? testRun() : second);
      }
      if (isRead(c, second.id)) {
        return json(200, { ...second, presses: [testPress({ person: "ivan" })] });
      }
      if (isStep(c)) {
        stepCalls++;
        return stepCalls === 1 ? problem(409, "test_step_in_progress") : problem(404);
      }
      if (isRead(c)) {
        if (stepCalls === 0) return json(200, testRun());
        return json(200, testRun({ steps: [stepResult("created"), stepResult("new_alert")] }));
      }
      return undefined;
    });
    await render(providers(<StepTest />));
    await start();
    await page.getByRole("button", { name: "Next: New Alert" }).click();
    await expect
      .element(page.getByTestId("test-run-error"))
      .toHaveTextContent(
        "Another call was making a step of this test, so nothing was sent. The page read the test again.",
      );
    await expect.element(page.getByRole("button", { name: "Next: Acknowledge" })).toBeVisible();
    expect(titles()).toEqual(["Created: Sent", "New Alert: Sent"]);

    await page.getByRole("button", { name: "Next: Acknowledge" }).click();
    await expect
      .element(page.getByTestId("test-run-ended"))
      .toHaveTextContent(
        "The test ended after an hour without a step. Its Test messages stay in the Destination.",
      );
    await expect.element(page.getByTestId("test-run-error")).not.toBeInTheDocument();
    await expect.element(page.getByRole("button", { name: "Start", exact: true })).toBeVisible();
    expect(nextButtons()).toBe(0);
    // The restarted run has its own id. Check its first read before asserting the actions.
    const runs = calls.filter((c) => c.method === "POST" && c.url === RUNS).length;
    await start();
    await expect
      .element(page.getByTestId("test-run-press-text"))
      .toHaveTextContent("A press reached Muster: @ivan, Acknowledge");
    expect(titles()).toEqual(["Created: Sent"]);
    await expect.element(page.getByRole("button", { name: "Next: New Alert" })).toBeVisible();
    expect(calls.filter((c) => c.method === "POST" && c.url === RUNS)).toHaveLength(runs + 1);
  });

  for (const destination of [MM, webhookDestination({ id: ID })]) {
    test(`a failed retry on ${destination.type} wins over a cached failure from a faster clock`, async () => {
      const limited = stepResult("created", {
        made_at: "2026-12-09T10:00:01Z",
        requests: [runRequest({ error_class: "limited", request: undefined })],
      });
      const temporary = stepResult("created", {
        made_at: "2026-12-09T10:00:00Z",
        requests: [runRequest({ error_class: "transient", response_status: 500 })],
      });
      let calls = 0;
      fakeApi((c) => {
        if (c.method === "POST" && c.url === RUNS) return json(201, testRun({ steps: [limited] }));
        if (isStep(c)) {
          return ++calls === 1 ? json(201, temporary) : problem(409, "test_step_in_progress");
        }
        if (isRead(c)) {
          return json(
            200,
            testRun({ steps: [calls < 2 ? limited : { ...limited, made_at: temporary.made_at }] }),
          );
        }
        return undefined;
      });
      await render(providers(<StepTest destination={destination} />));
      await start();
      const retry = page.getByRole("button", { name: "Try again" });
      await expect.element(retry).toBeEnabled();
      const first = titles()[0];
      await retry.click();
      await expect.element(retry).toBeEnabled();
      expect(titles()).toEqual(["Created: No answer or a temporary error"]);
      // A fresh read after a conflict can contain a new failure even at the same timestamp.
      await retry.click();
      await expect.element(page.getByTestId("test-run-error")).toBeVisible();
      await expect.element(retry).toBeEnabled();
      expect(titles()[0]).toBe(first);
    });

    test(`the final conflict read on ${destination.type} applies a failed retry before unlocking`, async () => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      const limited = stepResult("created", {
        requests: [runRequest({ error_class: "limited", request: undefined })],
      });
      const temporary = stepResult("created", {
        requests: [runRequest({ error_class: "transient", response_status: 500 })],
      });
      let committed = false;
      fakeApi((c) => {
        if (c.method === "POST" && c.url === RUNS) return json(201, testRun({ steps: [limited] }));
        if (isStep(c)) return problem(409, "test_step_in_progress");
        if (isRead(c)) return json(200, testRun({ steps: [committed ? temporary : limited] }));
        return undefined;
      });
      await render(providers(<StepTest destination={destination} />));
      await start();
      const retry = page.getByRole("button", { name: "Try again" });
      await retry.click();
      await expect.element(page.getByTestId("test-run-error")).toBeVisible();
      await vi.advanceTimersByTimeAsync(19_999);
      await expect.element(retry).toBeDisabled();
      committed = true;
      await vi.advanceTimersByTimeAsync(1);
      await expect.element(retry).toBeEnabled();
      expect(titles()).toEqual(["Created: No answer or a temporary error"]);
    });

    test(`a conflict waits for the committed step on ${destination.type}`, async () => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      const client = new QueryClient();
      let conflict = false;
      let committed = false;
      let reads = 0;
      const calls = fakeApi((c) => {
        if (c.method === "POST" && c.url === RUNS) return json(201, testRun());
        if (isStep(c)) {
          conflict = true;
          return problem(409, "test_step_in_progress");
        }
        if (isRead(c)) {
          // Enabling a webhook's query after a 409 can itself read the run as well as refetch().
          // Every read sees the same old step until the other transaction commits.
          if (conflict) reads++;
          if (committed) {
            return json(200, testRun({ steps: [stepResult("created"), stepResult("new_alert")] }));
          }
          return json(200, testRun());
        }
        return undefined;
      });
      await render(providers(<StepTest destination={destination} />, undefined, client));
      await start();
      const next = page.getByRole("button", { name: "Next: New Alert" });
      await next.click();
      await expect.element(page.getByTestId("test-run-error")).toBeVisible();
      await expect.poll(() => reads).toBeGreaterThan(0);
      await expect.poll(() => client.isMutating() + client.isFetching()).toBe(0);
      await expect.element(next).toBeDisabled();
      expect(titles()).toEqual(["Created: Sent"]);
      committed = true;
      await vi.advanceTimersByTimeAsync(PRESS_POLL_MS);
      await expect.element(page.getByRole("button", { name: "Next: Acknowledge" })).toBeEnabled();
      expect(titles()).toEqual(["Created: Sent", "New Alert: Sent"]);
      expect(calls.filter((c) => isStep(c))).toHaveLength(1);
    });
  }

  test("an unchanged step can be retried after a conflict rolls back", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    const calls = fakeApi((c) => {
      if (c.method === "POST" && c.url === RUNS) return json(201, testRun());
      if (isStep(c)) return problem(409, "test_step_in_progress");
      if (isRead(c)) return json(200, testRun());
      return undefined;
    });
    await render(providers(<StepTest />));
    await start();
    const next = page.getByRole("button", { name: "Next: New Alert" });
    await next.click();
    await expect.element(page.getByTestId("test-run-error")).toBeVisible();
    await expect.element(next).toBeDisabled();
    await vi.advanceTimersByTimeAsync(20_000);
    await expect.element(next).toBeEnabled();
    expect(calls.filter((c) => isStep(c))).toHaveLength(1);
  });

  test("a second run has its own folded requests and answers", async () => {
    let starts = 0;
    fakeApi((c) => {
      if (c.method === "POST" && c.url === RUNS) {
        starts++;
        return json(201, testRun({ id: starts === 1 ? RUN : "DT0000000000R2" }));
      }
      if (c.method === "DELETE") return new Response(null, { status: 204 });
      return undefined;
    });
    await render(providers(<StepTest />));
    await start();
    const request = page.getByTestId("test-run-request").first();
    await request.getByText("Request", { exact: true }).click();
    await request.getByText("Answer", { exact: true }).click();
    expect(document.querySelectorAll("details[open]")).toHaveLength(2);
    await page.getByRole("button", { name: "End the test" }).click();
    await start();
    await expect.element(page.getByRole("button", { name: "Next: New Alert" })).toBeVisible();
    expect(document.querySelectorAll("details[open]")).toHaveLength(0);
  });

  test("lists the presses that reached Muster while the run is open, and a read that answers 404 ends it", async () => {
    // The polling interval is fake, so that each read comes when the test moves the clock; setTimeout stays real for
    // the browser's assertions.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    const bot = testPress({ person: "muster-dev-bot", step: "created" });
    const ivan = testPress({ person: "ivan", step: "created", pressed_at: "2026-12-09T10:02:00Z" });
    let reads = 0;
    let gone = false;
    const calls = fakeApi((c) => {
      if (c.method === "POST" && c.url === RUNS) {
        return json(201, testRun({ presses: [] }));
      }
      if (isRead(c)) {
        reads++;
        if (gone) {
          return problem(404);
        }
        return json(200, testRun({ presses: reads === 1 ? [bot] : [bot, ivan] }));
      }
      return undefined;
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await render(providers(<StepTest />, undefined, client));
    await start();
    await expect
      .element(page.getByTestId("test-run-press-text").first())
      .toHaveTextContent("A press reached Muster: @muster-dev-bot, Acknowledge");
    await expect
      .element(page.getByTestId("test-run-presses-count"))
      .toHaveTextContent("1 press has reached Muster.");
    expect(reads).toBe(1);
    // Read again one polling interval later.
    await vi.advanceTimersByTimeAsync(PRESS_POLL_MS);
    await expect
      .element(page.getByTestId("test-run-press-text").nth(1))
      .toHaveTextContent("A press reached Muster: @ivan, Acknowledge");
    expect(reads).toBe(2);
    await expect
      .element(page.getByTestId("test-run-presses-count"))
      .toHaveTextContent("2 presses have reached Muster.");
    await expect
      .element(page.getByTestId("test-run-presses-note").getByText(/^A press on a button/))
      .toHaveTextContent(
        "A press on a button of a Test message changes nothing: Muster answers the person that it is a test message, and the press shows under the step whose message was pressed.",
      );
    // Mattermost's bot presses the first button itself.
    await expect.element(page.getByTestId("test-run-bot-cannot-press")).not.toBeInTheDocument();
    expect(calls.filter((c) => isStep(c))).toHaveLength(0);

    gone = true;
    await vi.advanceTimersByTimeAsync(PRESS_POLL_MS);
    await expect
      .element(page.getByTestId("test-run-ended"))
      .toHaveTextContent(
        "The test ended after an hour without a step. Its Test messages stay in the Destination.",
      );
    expect(reads).toBe(3);
    // An ended run is read no more, even when reconnecting invalidates every query.
    await client.invalidateQueries({ queryKey: [`${RUNS}/${RUN}`] });
    expect(reads).toBe(3);
    await vi.advanceTimersByTimeAsync(10 * PRESS_POLL_MS);
    expect(reads).toBe(3);
  });

  test("says that a Slack, Telegram or Bridge bot cannot press its own button; a webhook's run is not read", async () => {
    const presses: DestinationTestPress[] = [
      testPress({ person: "alice", step: "created" }),
      testPress({ person: "bob", action: "resolve", step: "created" }),
    ];
    const calls = fakeApi((c) => {
      if (c.method === "POST" && c.url.endsWith("/test-runs")) {
        return json(201, testRun({ presses }));
      }
      if (c.method === "GET" && c.url.includes("/test-runs/")) {
        return json(200, testRun({ presses }));
      }
      return undefined;
    });
    const cases: [Destination, string][] = [
      [
        slackDestination({ id: "DS0000000000SL" }),
        "Slack does not let a bot press its own button: press a button of a Test message in Slack to check that presses reach Muster.",
      ],
      [
        telegramDestination({ id: "DS0000000000TG" }),
        "Telegram does not let a bot press its own button: press a button of a Test message in Telegram to check that presses reach Muster.",
      ],
      [
        bridgeDestination({ id: "DS0000000000BR" }),
        "The bridge's bot cannot press its own button: press a button of a Test message in the messenger, or write a Text command in its Thread, to check that presses reach Muster.",
      ],
    ];
    for (const [destination, note] of cases) {
      const screen = await render(providers(<StepTest destination={destination} />));
      await start();
      await expect.element(page.getByTestId("test-run-bot-cannot-press")).toHaveTextContent(note);
      await screen.unmount();
    }

    const webhook = webhookDestination({ id: "DS0000000000WH" });
    const screen = await render(providers(<StepTest destination={webhook} />));
    await start();
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("Created: Sent");
    await expect.element(page.getByTestId("test-run-presses-note")).not.toBeInTheDocument();
    expect(calls.some((c) => c.method === "GET" && c.url.includes("DS0000000000WH"))).toBe(false);
    await screen.unmount();

    await i18n.changeLanguage("ru");
    await render(providers(<StepTest destination={slackDestination({ id: "DS0000000000SL" })} />));
    await start("Начать");
    await expect
      .element(page.getByTestId("test-run-presses-count"))
      .toHaveTextContent("До Muster дошли 2 нажатия.");
    await expect
      .element(page.getByTestId("test-run-bot-cannot-press"))
      .toHaveTextContent(
        "Slack не даёт боту нажимать собственные кнопки: нажмите кнопку тестового сообщения в Slack, чтобы проверить, что нажатия доходят до Muster.",
      );
  });

  test("two runs on one page go on without touching each other", async () => {
    const ids = ["DT0000000000AA", "DT0000000000BB"];
    let made = 0;
    const calls = fakeApi((c) => {
      if (c.method === "POST" && c.url === RUNS) {
        return json(201, testRun({ id: ids[made++] ?? "DT0000000000CC" }));
      }
      if (c.method === "POST" && c.url.endsWith("/steps")) {
        return json(201, stepResult("new_alert"));
      }
      if (c.method === "GET" && c.url.includes("/test-runs/")) {
        const id = c.url.split("/").at(-1) ?? "";
        return json(200, testRun({ id }));
      }
      return undefined;
    });
    await render(
      providers(
        <>
          <StepTest />
          <StepTest />
        </>,
      ),
    );
    const first = page.getByTestId("test-run").nth(0);
    const second = page.getByTestId("test-run").nth(1);
    await first.getByRole("button", { name: "Start", exact: true }).click();
    await expect
      .element(first.getByTestId("test-run-step-title"))
      .toHaveTextContent("Created: Sent");
    await second.getByRole("button", { name: "Start", exact: true }).click();
    await expect
      .element(second.getByTestId("test-run-step-title"))
      .toHaveTextContent("Created: Sent");
    await first.getByRole("button", { name: "Next: New Alert" }).click();
    await expect.element(first.getByRole("button", { name: "Next: Acknowledge" })).toBeVisible();
    expect(
      calls.filter((c) => c.method === "POST" && c.url.endsWith("/steps")).map((c) => c.url),
    ).toEqual([`${RUNS}/DT0000000000AA/steps`]);
    const panels = document.querySelectorAll('[data-testid="test-run"]');
    expect(titles(panels[0] ?? document)).toEqual(["Created: Sent", "New Alert: Sent"]);
    expect(titles(panels[1] ?? document)).toEqual(["Created: Sent"]);
    await expect.element(second.getByRole("button", { name: "Next: New Alert" })).toBeEnabled();
  });

  test("sends the selector back to the example for an Alert Group no longer offered, and shows other refusals", async () => {
    let answer = json(422, {
      title: "Validation failed",
      status: 422,
      errors: [{ pointer: "/source/alert_group_id", code: "unknown_id" }],
    });
    const calls = fakeApi((c) => (c.method === "POST" ? answer : undefined));
    const gone = vi.fn();
    await render(
      providers(
        <StepTest
          source={{ kind: "alert_group", id: "AG0000000000K1", number: 12, title: "DiskFull" }}
          onSourceGone={gone}
        />,
      ),
    );
    await start();
    await expect.poll(() => gone.mock.calls.length).toBe(1);
    expect(JSON.parse(calls[0]?.body ?? "")).toEqual({
      source: { kind: "alert_group", alert_group_id: "AG0000000000K1" },
    });
    await expect.element(page.getByTestId("test-run-error")).not.toBeInTheDocument();

    answer = json(429, { title: "Too many requests", status: 429, retry_after_seconds: 3 });
    await start();
    await expect
      .element(page.getByTestId("test-run-error"))
      .toHaveTextContent("Too many attempts. Try again in 3 seconds.");
  });

  test("runs in Russian", async () => {
    fakeApi((c) => {
      if (c.method === "POST" && c.url === RUNS) {
        return json(201, testRun({ severity_level: "warning" }));
      }
      if (isStep(c)) {
        return json(201, stepResult("new_alert"));
      }
      if (isRead(c)) {
        return json(200, testRun());
      }
      return undefined;
    });
    await i18n.changeLanguage("ru");
    await render(providers(<StepTest />));
    await expect
      .element(page.getByLabelText("Уровень важности"))
      .toHaveDisplayValue("Как у источника");
    await start("Начать");
    await expect
      .element(page.getByTestId("test-run-step-title"))
      .toHaveTextContent("Создан: Отправлено");
    await expect
      .element(page.getByTestId("test-run-source"))
      .toHaveTextContent("На основе: Пример · Уровень важности: warning");
    await page.getByRole("button", { name: "Дальше: Новый алерт" }).click();
    await expect.element(page.getByRole("button", { name: "Дальше: Подтверждение" })).toBeVisible();
    expect(titles()).toEqual(["Создан: Отправлено", "Новый алерт: Отправлено"]);
    await expect.element(page.getByRole("button", { name: "Завершить тест" })).toBeVisible();
    await expect
      .element(page.getByTestId("test-run-presses-count"))
      .toHaveTextContent("Пока ни одно нажатие не дошло до Muster.");
  });
});
