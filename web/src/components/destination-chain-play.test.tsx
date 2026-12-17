// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Escalation chains of the Destination test in a real browser (C-42.FR-7 to FR-9): the chains offered for the
// source above and a Severity level of its own, each with its origin and the Destinations of its Pages, read again when
// either changes; none offered says so, with a link to the Escalation chains for those who may change them. "All chains"
// plays every offer with `plays` left out, one chain plays only it from its origin, "Start from" is "Now" or a date and
// time in the person's time zone, and the page makes no request but the two operations'. A 403 or a 422 shows its
// problem at the form, until the source or the Severity level changes, and keeps the last timeline; a chain changed
// since the offers were read reads them again, and Play waits for them; a refused read of the offers is shown and
// announced; an Alert Group no longer offered sends the selector back to the example. In English and Russian.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { type ReactNode, useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { ChainPlayOffers, Destination, Permission, Session } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import {
  DEVOPS_CHAIN,
  START,
  chainOffer,
  chainPlay,
  scenarioOffers,
  scenarioPlay,
} from "../test/fixtures/chain-play";
import { mattermostDestination } from "../test/fixtures/destinations";
import { DestinationChainPlay } from "./destination-chain-play";
import { EXAMPLE, type PickedSource } from "./test-source-picker";

const ID = "DS0000000000MM";
const OFFERS = `/api/v1/destinations/${ID}/chain-play-offers`;
const PLAYS = `/api/v1/destinations/${ID}/chain-plays`;
const MM: Destination = mattermostDestination({ id: ID, name: "infra-critical" });
const ADMIN: Permission[] = ["destinations:read", "destinations:test", "escalation-chains:write"];
const DISK_FULL: PickedSource = {
  kind: "alert_group",
  id: "AG0000000000K1",
  number: 12,
  title: "DiskFull",
};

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

function problem(status: number, errors: { pointer: string; code: string }[] = []): Response {
  return json(status, { type: "about:blank", title: "Refused", status, errors });
}

/** Answers each call with answer's Response, when it settles; a call it leaves unanswered never answers. */
function fakeApi(answer: (call: Call, calls: Call[]) => Response | Promise<Response> | undefined) {
  const calls: Call[] = [];
  vi.spyOn(window, "fetch").mockImplementation(async (input, init) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const call: Call = {
      method: (init?.method ?? "GET").toUpperCase(),
      url,
      body: typeof init?.body === "string" ? init.body : "",
    };
    calls.push(call);
    return answer(call, calls) ?? new Promise<Response>(() => undefined);
  });
  return calls;
}

/** The offers of scenario 5 for the level the query names, warning (the example's) when it names none. */
function offersOf(call: Call): ChainPlayOffers {
  const level = new URL(call.url, "http://localhost").searchParams.get("severity_level");
  return scenarioOffers(level === "critical" || level === "info" ? level : "warning");
}

function isPlay(c: Call): boolean {
  return c.method === "POST" && c.url === PLAYS;
}

function bodies(calls: Call[]): unknown[] {
  return calls.filter(isPlay).map((c): unknown => JSON.parse(c.body));
}

function Part({
  source = EXAMPLE,
  onSourceGone = () => undefined,
}: {
  source?: PickedSource;
  onSourceGone?: () => void;
}) {
  return <DestinationChainPlay destination={MM} source={source} onSourceGone={onSourceGone} />;
}

/** The part with the source chosen above it, which a button changes to the Alert Group #12. */
function Switcher() {
  const [source, setSource] = useState<PickedSource>(EXAMPLE);
  return (
    <>
      <button type="button" onClick={() => setSource(DISK_FULL)}>
        Choose DiskFull
      </button>
      <Part source={source} />
    </>
  );
}

/** The part in a router, as the page has it, with a query client of a person with the Permissions. */
function app(children: ReactNode, permissions: Permission[] = ADMIN) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const read: SessionRead = {
    session: {
      state: "active",
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the part reads only the Permissions and the time zone
      user: { id: "SR0000000000AA", name: "Admin", time_zone: "Europe/Berlin" } as Session["user"],
      csrf_token: "csrf",
      expires_at: "2026-12-12T12:00:00Z",
      idle_expires_at: "2026-12-12T12:00:00Z",
      docs_version: "latest",
      method: "local",
      permissions,
    },
    ended: false,
  };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  const router = createRouter({
    routeTree: createRootRoute({ component: () => children }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  );
}

function offerNames(): string[] {
  return Array.from(document.querySelectorAll('[data-testid="chain-play-offer-name"]')).map(
    (e) => e.textContent ?? "",
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

describe("the chains offered", () => {
  test("name each chain with its origin and Destinations, read again when the Severity level or the source changes", async () => {
    const calls = fakeApi((c) => (c.url.startsWith(OFFERS) ? json(200, offersOf(c)) : undefined));
    await render(app(<Switcher />));
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    expect(offerNames()).toEqual(["devops · Route Infrastructure", "payments · Team payments"]);
    await expect
      .element(page.getByTestId("chain-play-offer-destinations").first())
      .toHaveTextContent("Pages in the Threads of infra-critical and infra-notice");
    await expect
      .element(page.getByTestId("chain-play-offer-destinations").nth(1))
      .toHaveTextContent("Pages in the Threads of infra-critical");
    await expect.element(page.getByLabelText("All chains")).toBeChecked();
    expect(calls.map((c) => c.url)).toEqual([`${OFFERS}?source_kind=example`]);

    await userEvent.selectOptions(page.getByLabelText("Severity level"), "critical");
    await expect
      .poll(() => calls.map((c) => c.url))
      .toEqual([
        `${OFFERS}?source_kind=example`,
        `${OFFERS}?source_kind=example&severity_level=critical`,
      ]);
    await page.getByRole("button", { name: "Choose DiskFull" }).click();
    await expect
      .poll(() => calls.at(-1)?.url)
      .toBe(
        `${OFFERS}?source_kind=alert_group&source_alert_group_id=AG0000000000K1&severity_level=critical`,
      );
    expect(calls.every((c) => c.method === "GET")).toBe(true);
  });

  test("none offered says so, with the link to the Escalation chains for those who may change them", async () => {
    fakeApi((c) =>
      c.url.startsWith(OFFERS) ? json(200, { severity_level: "warning", items: [] }) : undefined,
    );
    const admin = await render(app(<Part />));
    await expect
      .element(page.getByTestId("chain-play-none-text"))
      .toHaveTextContent("No Escalation chain Pages in this Destination.");
    await expect
      .element(page.getByRole("link", { name: "Escalation chains" }))
      .toHaveAttribute("href", "/escalation-chains");
    await expect.element(page.getByRole("button", { name: "Play" })).toBeDisabled();
    await admin.unmount();

    await render(app(<Part />, ["destinations:read", "destinations:test"]));
    await expect.element(page.getByTestId("chain-play-none")).toBeVisible();
    await expect
      .element(page.getByRole("link", { name: "Escalation chains" }))
      .not.toBeInTheDocument();
  });

  test("an Alert Group no longer offered sends the selector back to the example", async () => {
    const gone = vi.fn();
    fakeApi((c) =>
      c.url.startsWith(OFFERS)
        ? problem(422, [{ pointer: "/query/source_alert_group_id", code: "unknown_id" }])
        : undefined,
    );
    await render(app(<Part source={DISK_FULL} onSourceGone={gone} />));
    await expect.poll(() => gone.mock.calls.length).toBe(1);
    await expect.element(page.getByTestId("chain-play-offers-error")).not.toBeInTheDocument();
    // The selector says why; the part announces nothing of its own.
    await expect.element(page.getByTestId("chain-play-offers-status")).toBeEmptyDOMElement();
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  test("a refused read of the offers is shown and announced", async () => {
    fakeApi((c) => {
      if (!c.url.startsWith(OFFERS)) {
        return undefined;
      }
      return c.url.includes("severity_level=critical") ? problem(500) : problem(403);
    });
    await render(app(<Part />));
    const shown = page.getByTestId("chain-play-offers-error");
    const announced = page.getByTestId("chain-play-offers-status");
    await expect.element(shown).toHaveTextContent("You do not have permission to do this.");
    // A live region that stays mounted, so that a screen reader announces the refusal when it comes; a status, so
    // that it does not compete with the selector's alert for an Alert Group no longer offered.
    await expect.element(announced).toHaveAttribute("role", "status");
    await expect.element(announced).toHaveTextContent("You do not have permission to do this.");
    await expect.element(page.getByRole("button", { name: "Play" })).toBeDisabled();

    await userEvent.selectOptions(page.getByLabelText("Severity level"), "critical");
    await expect.element(announced).toHaveTextContent("Something went wrong. Try again.");
    await expect.element(shown).toHaveTextContent("Something went wrong. Try again.");
  });
});

describe("Play", () => {
  test("plays all chains with plays left out, one chain from its origin, from now or a chosen time, with no other request", async () => {
    const calls = fakeApi((c) => {
      if (c.url.startsWith(OFFERS)) {
        return json(200, offersOf(c));
      }
      return isPlay(c) ? json(200, scenarioPlay()) : undefined;
    });
    await render(app(<Part />));
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    await expect.element(page.getByRole("radio", { name: "Now" })).toBeChecked();
    await expect.element(page.getByText("In your time zone, Europe/Berlin.")).toBeVisible();

    // "All chains", from now: every offer, the plays left out, no start.
    await page.getByRole("button", { name: "Play" }).click();
    await expect.element(page.getByTestId("chain-play-timeline")).toBeVisible();
    expect(bodies(calls)).toEqual([{ source: { kind: "example" } }]);
    await expect
      .element(page.getByTestId("chain-play-played"))
      .toHaveTextContent(
        "Played: Example · Severity level: warning · Start: Sat, Dec 12, 03:00 · 3 moments",
      );
    await expect
      .element(page.getByTestId("chain-play-entry").first())
      .toHaveTextContent(
        "devops · Step 1 · would Page @ivan (On-call of devops, Main) normally in the Threads of infra-critical and infra-notice",
      );
    await expect
      .element(page.getByTestId("chain-play-unclaimed-text"))
      .toHaveTextContent("the chains have run out: Unclaimed");

    // One chain, at critical, from Saturday 03:00 in Berlin: devops from its Route.
    await userEvent.selectOptions(page.getByLabelText("Severity level"), "critical");
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    await page.getByRole("checkbox", { name: /^payments · Team payments/ }).click();
    const all = page.getByLabelText("All chains");
    await expect.element(all).toBePartiallyChecked();
    await page.getByRole("radio", { name: "A date and time" }).click();
    const when = page.getByLabelText("Date and time of the start");
    await expect.element(when).toBeEnabled();
    await userEvent.fill(when, "2026-12-12T03:00");
    await page.getByRole("button", { name: "Play" }).click();
    await expect.poll(() => bodies(calls).length).toBe(2);
    expect(bodies(calls)[1]).toEqual({
      source: { kind: "example" },
      severity_level: "critical",
      plays: [{ chain_id: DEVOPS_CHAIN.id, route_id: "RT0000000INFRA" }],
      start: START,
    });
    // Both checked again is "All chains" again: the plays left out.
    await page.getByRole("checkbox", { name: /^payments · Team payments/ }).click();
    await expect.element(all).toBeChecked();
    await page.getByRole("radio", { name: "Now" }).click();
    await page.getByRole("button", { name: "Play" }).click();
    await expect.poll(() => bodies(calls).length).toBe(3);
    expect(bodies(calls)[2]).toEqual({ source: { kind: "example" }, severity_level: "critical" });

    // Playing makes no request but the operation's own: the offers' reads and the plays.
    expect(
      calls
        .filter((c) => !c.url.startsWith(OFFERS) && !isPlay(c))
        .map((c) => `${c.method} ${c.url}`),
    ).toEqual([]);
  });

  test("a time that does not exist in the person's time zone is refused at the form", async () => {
    const calls = fakeApi((c) => (c.url.startsWith(OFFERS) ? json(200, offersOf(c)) : undefined));
    await render(app(<Part />));
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    await page.getByRole("radio", { name: "A date and time" }).click();
    // The clocks of Berlin skip 02:00 to 03:00 on 29 March 2026.
    await userEvent.fill(page.getByLabelText("Date and time of the start"), "2026-03-29T02:30");
    await expect
      .element(page.getByTestId("chain-play-start-invalid"))
      .toHaveTextContent("Choose a date and time that exists in Europe/Berlin.");
    await expect.element(page.getByRole("button", { name: "Play" })).toBeDisabled();
    expect(calls.some(isPlay)).toBe(false);
  });

  test("a 403 or a 422 shows its problem at the form and keeps the last timeline; a changed chain reads the offers again", async () => {
    const answers = [
      json(200, scenarioPlay()),
      problem(422, [{ pointer: "/plays", code: "too_long" }]),
      problem(403),
      problem(422, [{ pointer: "/plays/0/chain_id", code: "unknown_id" }]),
      json(200, chainPlay()),
    ];
    const calls = fakeApi((c) => {
      if (c.url.startsWith(OFFERS)) {
        return json(200, offersOf(c));
      }
      return isPlay(c) ? answers.shift() : undefined;
    });
    await render(app(<Part />));
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    const play = page.getByRole("button", { name: "Play" });
    const moments = page.getByTestId("chain-play-moment");
    await play.click();
    await expect.element(moments.nth(2)).toBeVisible();

    await play.click();
    await expect
      .element(page.getByTestId("chain-play-error"))
      .toHaveTextContent("More than 50 chains would be played: choose the chains to play.");
    await expect.element(page.getByTestId("chain-play-timeline")).toBeVisible();
    await expect.element(moments.nth(2)).toBeVisible();

    await play.click();
    await expect
      .element(page.getByTestId("chain-play-error"))
      .toHaveTextContent("You do not have permission to do this.");
    await expect.element(moments.nth(2)).toBeVisible();

    const reads = calls.filter((c) => c.url.startsWith(OFFERS)).length;
    await play.click();
    await expect
      .element(page.getByTestId("chain-play-error"))
      .toHaveTextContent("A chain has changed. Check your selection after the list refreshes.");
    await expect.poll(() => calls.filter((c) => c.url.startsWith(OFFERS)).length).toBe(reads + 1);
    await expect.element(moments.nth(2)).toBeVisible();

    // A play that succeeds clears the problem and shows its own timeline.
    await play.click();
    await expect.element(page.getByTestId("chain-play-error")).not.toBeInTheDocument();
    await expect
      .element(page.getByTestId("chain-play-played"))
      .toHaveTextContent(
        "Played: Example · Severity level: warning · Start: Sat, Dec 12, 03:00 · 0 moments",
      );
  });

  test("after a chain changed, Play waits for the offers read again and plays those", async () => {
    const held: { release?: (answer: Response) => void } = {};
    const again = new Promise<Response>((resolve) => {
      held.release = resolve;
    });
    const answers = [
      problem(422, [{ pointer: "/plays/0/chain_id", code: "unknown_id" }]),
      json(200, scenarioPlay()),
    ];
    const calls = fakeApi((c, all) => {
      if (c.url.startsWith(OFFERS)) {
        // The first read offers devops and payments; the read after the refusal answers when the test lets it.
        return all.filter((r) => r.url.startsWith(OFFERS)).length === 1
          ? json(200, offersOf(c))
          : again;
      }
      return isPlay(c) ? answers.shift() : undefined;
    });
    await render(app(<Part />));
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    await page.getByRole("checkbox", { name: /^payments · Team payments/ }).click();
    const play = page.getByRole("button", { name: "Play" });
    await play.click();
    await expect
      .element(page.getByTestId("chain-play-error"))
      .toHaveTextContent("A chain has changed. Check your selection after the list refreshes.");
    expect(bodies(calls)).toEqual([
      {
        source: { kind: "example" },
        plays: [{ chain_id: DEVOPS_CHAIN.id, route_id: "RT0000000INFRA" }],
      },
    ]);
    // While the offers are read again, those shown may be stale: Play and the checks wait.
    await expect.poll(() => calls.filter((c) => c.url.startsWith(OFFERS)).length).toBe(2);
    await expect.element(play).toBeDisabled();
    await expect.element(page.getByLabelText("All chains")).toBeDisabled();

    // payments is no longer offered: devops, still checked, is every offer, so the plays are left out.
    held.release?.(json(200, { severity_level: "warning", items: [chainOffer()] }));
    await expect.element(play).toBeEnabled();
    expect(offerNames()).toEqual(["devops · Route Infrastructure"]);
    await play.click();
    await expect.poll(() => bodies(calls).length).toBe(2);
    expect(bodies(calls)[1]).toEqual({ source: { kind: "example" } });
    await expect.element(page.getByTestId("chain-play-error")).not.toBeInTheDocument();
  });

  test("a failed refresh cannot make the old offers playable again", async () => {
    let reads = 0;
    fakeApi((c) => {
      if (c.url.startsWith(OFFERS)) return ++reads === 1 ? json(200, offersOf(c)) : problem(500);
      return isPlay(c)
        ? problem(422, [{ pointer: "/plays/0/chain_id", code: "unknown_id" }])
        : undefined;
    });
    await render(app(<Part />));
    const play = page.getByRole("button", { name: "Play" });
    await play.click();
    await expect.element(page.getByTestId("chain-play-offers-error")).toBeVisible();
    await expect
      .element(page.getByTestId("chain-play-error"))
      .toHaveTextContent("A chain has changed. Check your selection after the list refreshes.");
    await expect.element(play).toBeDisabled();
    await expect.element(page.getByLabelText("All chains")).toBeDisabled();
  });

  test("a play keeps the level of an Alert Group's offers if its severity has changed", async () => {
    const calls = fakeApi((c) => {
      if (c.url.startsWith(OFFERS)) return json(200, scenarioOffers("warning"));
      return isPlay(c) ? json(200, scenarioPlay()) : undefined;
    });
    await render(app(<Part source={DISK_FULL} />));
    await page.getByRole("button", { name: "Play" }).click();
    await expect
      .poll(() => bodies(calls))
      .toEqual([
        {
          source: { kind: "alert_group", alert_group_id: DISK_FULL.id },
          severity_level: "warning",
        },
      ]);
  });

  test("a late refusal cannot reset a different source or report a problem for a different level", async () => {
    const gone = vi.fn();
    const held: { release?: (answer: Response) => void } = {};
    fakeApi((c) => {
      if (c.url.startsWith(OFFERS)) return json(200, offersOf(c));
      return isPlay(c)
        ? new Promise<Response>((resolve) => {
            held.release = resolve;
          })
        : undefined;
    });
    function ChangingSource() {
      const [source, setSource] = useState<PickedSource>(DISK_FULL);
      return (
        <>
          <button type="button" onClick={() => setSource(EXAMPLE)}>
            Choose example
          </button>
          <Part source={source} onSourceGone={gone} />
        </>
      );
    }
    await render(app(<ChangingSource />));
    const play = page.getByRole("button", { name: "Play", exact: true });
    await play.click();
    await expect.poll(() => typeof held.release).toBe("function");
    await page.getByRole("button", { name: "Choose example" }).click();
    held.release?.(problem(422, [{ pointer: "/source/alert_group_id", code: "unknown_id" }]));
    await expect.element(play).toBeEnabled();
    expect(gone).not.toHaveBeenCalled();
    const first = held.release;
    await play.click();
    await expect.poll(() => held.release !== first).toBe(true);
    await userEvent.selectOptions(page.getByLabelText("Severity level"), "critical");
    held.release?.(problem(403));
    await expect.element(play).toBeEnabled();
    await expect.element(page.getByTestId("chain-play-error")).not.toBeInTheDocument();
  });

  test("a problem goes when the source or the Severity level changes", async () => {
    fakeApi((c) => {
      if (c.url.startsWith(OFFERS)) {
        return json(200, offersOf(c));
      }
      return isPlay(c) ? problem(403) : undefined;
    });
    await render(app(<Switcher />));
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    const play = page.getByRole("button", { name: "Play" });
    const error = page.getByTestId("chain-play-error");
    await play.click();
    await expect.element(error).toHaveTextContent("You do not have permission to do this.");

    await userEvent.selectOptions(page.getByLabelText("Severity level"), "critical");
    await expect.element(error).not.toBeInTheDocument();
    await play.click();
    await expect.element(error).toHaveTextContent("You do not have permission to do this.");

    await page.getByRole("button", { name: "Choose DiskFull" }).click();
    await expect.element(error).not.toBeInTheDocument();
  });

  test("reads in Russian", async () => {
    await i18n.changeLanguage("ru");
    fakeApi((c) => {
      if (c.url.startsWith(OFFERS)) {
        return json(200, offersOf(c));
      }
      return isPlay(c) ? json(200, scenarioPlay()) : undefined;
    });
    await render(app(<Part />));
    await expect.element(page.getByTestId("chain-play-offer").first()).toBeVisible();
    expect(offerNames()).toEqual([
      "devops · маршрут Infrastructure",
      "payments · команда payments",
    ]);
    await expect.element(page.getByLabelText("Все цепочки")).toBeChecked();
    await expect.element(page.getByRole("group", { name: "Начиная с" })).toBeVisible();
    await expect.element(page.getByRole("radio", { name: "Сейчас" })).toBeChecked();
    await page.getByRole("button", { name: "Проиграть" }).click();
    await expect
      .element(page.getByTestId("chain-play-played"))
      .toHaveTextContent(
        "Проиграно: Пример · уровень важности: warning · начало: сб, 12 дек., 03:00 · 3 момента",
      );
    // As C-42 scenario 5 writes it: the person a Page would not reach at the end of its line.
    await expect
      .element(page.getByTestId("chain-play-entry").nth(3))
      .toHaveTextContent(
        "payments · Шаг 3 · вызвал бы @petr важно в тредах infra-critical: Призыв не доставлен, у @petr нет привязки к Mattermost",
      );
    await expect
      .element(page.getByTestId("chain-play-entry").nth(5))
      .toHaveTextContent(
        "payments · Шаг 3 · Призыв не доставлен: у @petr нет привязки к Mattermost",
      );
  });
});
