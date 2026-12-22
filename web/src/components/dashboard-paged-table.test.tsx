// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Who was Paged" in a real browser, against a stubbed API (C-40.FR-6, FR-8, FR-9, C-40.AC-4, AC-7): with the data of
// C-40.AC-4 Petr reads Paged 2, Calls 2, Outside Working hours 2, Not reached 1 and Acknowledged first 1; the rows go by
// total Pages, then by name, and every header sorts both ways with aria-sort on it; the hint and the notes say what
// the table counts, from when Outside Working hours counts and why time On-call is not shown; nobody Paged says so, and
// while no Escalation chain exists says that too, with the link to Escalation chains only for escalation-chains:write;
// a read that answers 500 shows its error and "Try again"; and the Russian texts with their plurals.

import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";

import type { Permission } from "../api/gen/model";
import i18n from "../i18n";
import { pageStatisticsQuery } from "../lib/dashboard";
import { formatDateTime } from "../lib/time";
import {
  ANNA_DIRECT,
  OUTSIDE_SINCE,
  acceptancePetr,
  pageItem,
  pageRead,
} from "../test/fixtures/dashboard";
import { renderWithApp } from "../test/fixtures/escalation-chains";
import { hasText, reply } from "../test/fixtures/schedules";
import { actor } from "../test/fixtures/statistics";
// The layout is by classes, as in the application.
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { DashboardPagedTable } from "./dashboard-paged-table";

const ADMIN: Permission[] = [
  "alert-groups:read",
  "escalation-chains:read",
  "escalation-chains:write",
];
const VIEWER: Permission[] = ["alert-groups:read", "escalation-chains:read"];
const OLGA = pageItem({
  user: actor({ id: "SR0000000000OL", name: "olga", login: "olga" }),
  paged_count: 3,
  calls_count: 0,
  outside_working_hours_count: 1,
});

let answer: () => Response;
let chains: unknown[];
let requests: URL[] = [];

beforeEach(async () => {
  answer = () => reply(200, pageRead([acceptancePetr(1), OLGA]));
  chains = [{ id: "EC00000000PAYS", name: "payments" }];
  requests = [];
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    requests.push(url);
    switch (url.pathname) {
      case "/api/v1/page-statistics":
        return Promise.resolve(answer());
      case "/api/v1/escalation-chains":
        return Promise.resolve(reply(200, { items: chains, next_cursor: null }));
      default:
        return Promise.resolve(reply(404, {}));
    }
  });
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
  await page.viewport(1280, 800);
});

function Table() {
  return <DashboardPagedTable query={pageStatisticsQuery({ team: "TM0000000000PA" })} />;
}

const part = () => page.getByTestId("dashboard-paged-part");
const names = () =>
  part()
    .getByTestId("paged-name")
    .elements()
    .map((el) => el.textContent);
const header = (name: string) => part().getByRole("columnheader", { name });
const reads = (path: string) => requests.filter((u) => u.pathname === `/api/v1/${path}`);

describe("Who was Paged", () => {
  test("counts direct messages in the default order and sorts their column both ways", async () => {
    answer = () => reply(200, pageRead([acceptancePetr(), ANNA_DIRECT]));
    await renderWithApp(<Table />, ADMIN);
    await expect.poll(names).toEqual(["Anna", "Petr"]);
    await hasText(part().getByTestId("paged-direct-messages").first(), "5");
    const button = part().getByRole("button", { name: "Direct messages" });
    await button.click();
    await expect.element(header("Direct messages")).toHaveAttribute("aria-sort", "descending");
    await button.click();
    await expect.element(header("Direct messages")).toHaveAttribute("aria-sort", "ascending");
    expect(names()).toEqual(["Petr", "Anna"]);
  });
  test("shows Petr with the numbers of C-40.AC-4, the people by total Pages", async () => {
    await renderWithApp(<Table />, ADMIN);
    await expect.element(part().getByRole("heading", { name: "Who was Paged" })).toBeVisible();
    const table = part().getByRole("table", {
      name: "Who was Paged: 2 people, by total Pages, most first, then by name",
    });
    await expect.element(table).toBeVisible();
    expect(
      table
        .getByRole("columnheader")
        .elements()
        .map((el) => el.textContent),
    ).toEqual([
      "Name",
      "Paged",
      "Calls",
      "Direct messages",
      "Outside Working hours",
      "Not reached",
      "Acknowledged first",
    ]);
    expect(names()).toEqual(["Petr", "olga"]);
    const petr = part().getByTestId("paged-row").first();
    await expect.element(petr.getByTestId("paged-paged")).toHaveTextContent("2");
    await expect.element(petr.getByTestId("paged-calls")).toHaveTextContent("2");
    await expect.element(petr.getByTestId("paged-outside")).toHaveTextContent("2");
    await expect.element(petr.getByTestId("paged-not-reached")).toHaveTextContent("1");
    await expect.element(petr.getByTestId("paged-first")).toHaveTextContent("1");
    // No header is sorted while the rows go by total Pages.
    expect(
      table
        .getByRole("columnheader")
        .elements()
        .filter((el) => el.hasAttribute("aria-sort")),
    ).toHaveLength(0);
    // The read takes the dashboard's filters, and no Escalation chain is read while somebody was Paged.
    expect(reads("page-statistics")[0]?.searchParams.get("team")).toBe("TM0000000000PA");
    expect(reads("escalation-chains")).toHaveLength(0);
  });

  test("every header sorts its column both ways, which aria-sort says", async () => {
    await renderWithApp(<Table />, ADMIN);
    await expect.poll(names).toEqual(["Petr", "olga"]);

    await part().getByRole("button", { name: "Calls" }).click();
    await expect.element(header("Calls")).toHaveAttribute("aria-sort", "descending");
    expect(names()).toEqual(["Petr", "olga"]);
    await part().getByRole("button", { name: "Calls" }).click();
    await expect.element(header("Calls")).toHaveAttribute("aria-sort", "ascending");
    expect(names()).toEqual(["olga", "Petr"]);
    // The caption no longer names the order of total Pages.
    await expect
      .element(part().getByRole("table", { name: "Who was Paged: 2 people", exact: true }))
      .toBeVisible();

    await part().getByRole("button", { name: "Paged", exact: true }).click();
    await expect.element(header("Paged")).toHaveAttribute("aria-sort", "descending");
    expect(header("Calls").element().hasAttribute("aria-sort")).toBe(false);
    expect(names()).toEqual(["olga", "Petr"]);

    await part().getByRole("button", { name: "Name" }).click();
    await expect.element(header("Name")).toHaveAttribute("aria-sort", "ascending");
    expect(names()).toEqual(["olga", "Petr"]);
    await part().getByRole("button", { name: "Name" }).click();
    expect(names()).toEqual(["Petr", "olga"]);

    for (const [name, first] of [
      ["Outside Working hours", "Petr"],
      ["Not reached", "Petr"],
      ["Acknowledged first", "Petr"],
    ] as const) {
      await part().getByRole("button", { name }).click();
      await expect.element(header(name)).toHaveAttribute("aria-sort", "descending");
      expect(names()[0]).toBe(first);
      await part().getByRole("button", { name }).click();
      await expect.element(header(name)).toHaveAttribute("aria-sort", "ascending");
      expect(names()[0]).toBe("olga");
    }
  });

  test("the hint and the notes say what it counts, from when Outside Working hours counts, and why no time On-call", async () => {
    await renderWithApp(<Table />, ADMIN);
    await expect
      .element(part().getByTestId("dashboard-part-hint"))
      .toHaveTextContent(
        "The table counts Pages of every kind that named a person on the Alert Groups of the period, whenever the Pages were made. Paged counts Mentions. Calls through a Notification gateway and direct messages have separate columns. A combined call counts once per Page. Pages of a Team or of everyone in the chat are excluded.",
      );
    const since = formatDateTime(OUTSIDE_SINCE, "Europe/Berlin", "en");
    const note = part().getByTestId("paged-outside-note");
    await expect
      .element(note)
      .toHaveTextContent(
        `Outside Working hours: by the Working hours of the chain's owning Team, else the Organization's, as they were when the Page was made. It counts from ${since}; Pages made before then count as inside Working hours.`,
      );
    // The note describes the header of its column.
    await expect
      .element(part().getByRole("button", { name: "Outside Working hours" }))
      .toHaveAccessibleDescription(note.element().textContent ?? "");
    const notes = part().getByRole("list", { name: "About the columns" });
    await hasText(
      notes,
      "Acknowledged first: the Alert Groups whose first acknowledgement the person made. Only people who were Paged are listed here; By people on the statistics page lists everyone who acknowledged.",
    );
    await hasText(
      notes,
      "Time On-call is not shown: for a past period it would be computed from the current Rotation layers and Overrides, so it would change whenever a Schedule changes.",
    );
  });

  test("before any Page records it, the note says that Outside Working hours counts none yet", async () => {
    answer = () => reply(200, pageRead([acceptancePetr()], { outside_working_hours_since: null }));
    await renderWithApp(<Table />, ADMIN);
    await hasText(
      part().getByTestId("paged-outside-note"),
      "No Page has recorded yet whether it was made outside Working hours; Pages made before Muster recorded it count as inside Working hours.",
    );
  });

  test("nobody Paged says so, and while no chain exists says that too, with the link for escalation-chains:write", async () => {
    answer = () => reply(200, pageRead([]));
    chains = [];
    await renderWithApp(<Table />, ADMIN);
    const empty = part().getByTestId("paged-empty");
    await expect.element(empty.getByText("Nobody was Paged in this period.")).toBeVisible();
    await expect
      .element(empty.getByTestId("paged-no-chains"))
      .toHaveTextContent("No Escalation chain Pages anyone yet. Escalation chains");
    await expect
      .element(empty.getByRole("link", { name: "Escalation chains" }))
      .toHaveAttribute("href", "/escalation-chains");
    expect(reads("escalation-chains")[0]?.searchParams.get("limit")).toBe("1");
    expect(part().getByRole("table").elements()).toHaveLength(0);
  });

  test("a Viewer reads the sentence without the link", async () => {
    answer = () => reply(200, pageRead([]));
    chains = [];
    await renderWithApp(<Table />, VIEWER);
    await expect
      .element(part().getByTestId("paged-no-chains"))
      .toHaveTextContent("No Escalation chain Pages anyone yet.");
    expect(part().getByRole("link").elements()).toHaveLength(0);
  });

  test("with a chain, or without escalation-chains:read, nobody Paged says only that", async () => {
    answer = () => reply(200, pageRead([]));
    await renderWithApp(<Table />, ADMIN);
    await expect.element(part().getByTestId("paged-empty")).toBeVisible();
    await expect.poll(() => reads("escalation-chains")).toHaveLength(1);
    expect(part().getByTestId("paged-no-chains").elements()).toHaveLength(0);
  });

  test("without escalation-chains:read no chain is read", async () => {
    answer = () => reply(200, pageRead([]));
    chains = [];
    await renderWithApp(<Table />, ["alert-groups:read"]);
    await expect
      .element(part().getByTestId("paged-empty"))
      .toHaveTextContent("Nobody was Paged in this period.");
    expect(reads("escalation-chains")).toHaveLength(0);
    expect(part().getByTestId("paged-no-chains").elements()).toHaveLength(0);
  });

  test("a read that answers 500 shows its error and Try again, which reads it again", async () => {
    answer = () => reply(500, { type: "about:blank", title: "Boom", status: 500 });
    await renderWithApp(<Table />, ADMIN);
    await expect
      .element(part().getByRole("alert"))
      .toHaveTextContent("Something went wrong. Try again.");
    answer = () => reply(200, pageRead([acceptancePetr()]));
    await part().getByRole("button", { name: "Try again" }).click();
    await expect.element(part().getByTestId("paged-name")).toHaveTextContent("Petr");
    expect(reads("page-statistics")).toHaveLength(2);
  });

  test("at 360 CSS pixels the table scrolls inside its region", async () => {
    await page.viewport(360, 740);
    await renderWithApp(<Table />, ADMIN);
    const region = part().getByRole("region", { name: "Who was Paged" });
    await expect.element(region).toBeVisible();
    const el = region.element();
    expect(el.scrollWidth).toBeGreaterThan(el.clientWidth);
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
      document.documentElement.clientWidth,
    );
  });

  test("reads in Russian, with the plural of the people", async () => {
    await i18n.changeLanguage("ru");
    await renderWithApp(<Table />, ADMIN);
    await expect.element(part().getByRole("heading", { name: "Кого звали" })).toBeVisible();
    await expect
      .element(
        part().getByRole("table", {
          name: "Кого звали: 2 человека, по сумме призывов всех видов, по убыванию, затем по имени",
        }),
      )
      .toBeVisible();
    expect(
      part()
        .getByRole("columnheader")
        .elements()
        .map((el) => el.textContent),
    ).toEqual([
      "Имя",
      "Призывов",
      "Звонков",
      "Личные сообщения",
      "Вне рабочего времени",
      "Не дошли",
      "Подтверждено первым",
    ]);
    await hasText(
      part().getByTestId("paged-outside-note"),
      "призывы до этого момента считаются сделанными в рабочее время.",
    );
    for (const [count, text] of [
      [1, "Кого звали: 1 человек"],
      [3, "Кого звали: 3 человека"],
      [5, "Кого звали: 5 человек"],
      [21, "Кого звали: 21 человек"],
    ] as const) {
      expect(i18n.t("dashboard.paged.people", { count })).toBe(text);
    }
  });

  test("nobody Paged reads in Russian", async () => {
    await i18n.changeLanguage("ru");
    answer = () => reply(200, pageRead([]));
    chains = [];
    await renderWithApp(<Table />, VIEWER);
    await expect
      .element(part().getByTestId("paged-empty"))
      .toHaveTextContent(
        "За этот период никого не звали.Ни одна цепочка эскалации пока никого не зовёт.",
      );
  });
});
