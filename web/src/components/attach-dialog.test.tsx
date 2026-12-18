// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The dialog "Attach #{N} to the main Alert Group" in a real browser, against a stubbed API (C-37.FR-1, FR-12, AC-12):
// the search "Number or title" sends a number alone as that number among the open, not attached Alert Groups and other
// text as a search of titles, and offers only those that may be a main one — not itself, not resolved, not attached;
// once one is chosen, the preview names the status it takes, its running Escalation chains that stop and the warning
// "#{N} is critical and #{M} is not: its Escalation chains for critical stop."; "Attach" sends the chosen one; a
// refusal shows at the field; a bulk Attach speaks of the selected Alert Groups; and the Russian texts and plurals.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { AlertGroup, Session } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import { applyHint } from "../lib/live";
import { alertGroup, alertGroupChain, attachedAlertGroup } from "../test/fixtures/alert-groups";
// oxlint-disable-next-line import/no-unassigned-import -- the stylesheet is imported for its side effect
import "../styles.css";
import { AttachDialog, attachSearchParams } from "./attach-dialog";

/** #1288, critical, with its chain "payments" running: the Alert Group being attached. */
const ATTACHING = attachedAlertGroup({
  attached_to: null,
  allowed_commands: ["acknowledge", "resolve", "snooze", "add_note", "attach"],
  escalation_chains: [
    alertGroupChain({
      chain: { id: "EC000000000PAY", name: "payments", owning_team: null },
      chain_name: "payments",
    }),
  ],
});

/** #1287 PostgresPrimaryDown, warning, firing: the main Alert Group to choose. */
const MAIN = alertGroup({
  id: "AG000000001287",
  number: 1287,
  title: "PostgresPrimaryDown",
  route: { id: "RT00000000DATA", name: "databases" },
});

/** What the stubbed list answers: the main one, the Alert Group itself, a resolved one and an attached one. */
const LISTED: AlertGroup[] = [
  MAIN,
  ATTACHING,
  alertGroup({
    id: "AG000000001286",
    number: 1286,
    title: "PostgresReplicaLag",
    status: "resolved",
  }),
  alertGroup({
    id: "AG000000001290",
    number: 1290,
    title: "PostgresConnections",
    attached_to: { id: MAIN.id, number: MAIN.number },
  }),
];

function searchPage(items: AlertGroup[], next_cursor: string | null): Response {
  return new Response(JSON.stringify({ items, next_cursor }), {
    headers: { "Content-Type": "application/json" },
  });
}

let reads: URLSearchParams[] = [];

beforeEach(async () => {
  reads = [];
  await i18n.changeLanguage("en");
  vi.spyOn(window, "fetch").mockImplementation((input) => {
    const url = new URL(
      typeof input === "string" ? input : input instanceof URL ? input.href : input.url,
      window.location.origin,
    );
    if (url.pathname === "/api/v1/alert-groups") {
      reads.push(url.searchParams);
    }
    return Promise.resolve(searchPage(LISTED, null));
  });
});

afterEach(() => {
  vi.restoreAllMocks();
});

const SESSION: SessionRead = {
  session: {
    state: "active",
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the dialog reads only the user's time zone
    user: { id: "US0000000000ME", name: "Me", time_zone: "Europe/Berlin" } as Session["user"],
    csrf_token: "csrf",
    expires_at: "2026-10-13T09:00:00Z",
    idle_expires_at: "2026-10-13T09:00:00Z",
    docs_version: "latest",
    method: "local",
    permissions: ["alert-groups:attach"],
  },
  ended: false,
};

async function renderDialog(
  props: {
    groups?: AlertGroup[];
    excluded?: string[];
    title?: string;
    error?: string;
  } = {},
) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(SESSION_QUERY_KEY, SESSION);
  const onAttach = vi.fn();
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <AttachDialog
          open
          onOpenChange={() => {}}
          title={props.title ?? i18n.t("commands.attach.title", { number: 1288 })}
          groups={props.groups ?? [ATTACHING]}
          excluded={props.excluded}
          pending={false}
          error={props.error === undefined ? undefined : <p role="alert">{props.error}</p>}
          onAttach={onAttach}
        />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return { onAttach, queryClient };
}

const dialog = () => page.getByRole("dialog");
const candidates = () => page.getByTestId("attach-candidate");

describe("attachSearchParams", () => {
  test("sends a number alone as that number among the open Alert Groups, other text as a search, never attached ones", () => {
    const open = ["firing", "acknowledged", "snoozed"];
    expect(attachSearchParams("1287")).toEqual({
      number: 1287,
      status: open,
      attached: "none",
      limit: 10,
    });
    expect(attachSearchParams(" #1287 ")).toEqual({
      number: 1287,
      status: open,
      attached: "none",
      limit: 10,
    });
    expect(attachSearchParams("Postgres")).toEqual({ q: "Postgres", attached: "none", limit: 10 });
    expect(attachSearchParams("")).toEqual({ attached: "none", limit: 10 });
    expect(attachSearchParams("#0")).toBeUndefined();
  });
});

describe("AttachDialog", () => {
  test("offers by number only what may be a main Alert Group, previews what changes with the critical warning, and attaches", async () => {
    const { onAttach } = await renderDialog();
    await expect
      .element(dialog().getByRole("heading", { name: "Attach #1288 to the main Alert Group" }))
      .toBeVisible();
    // An empty field lists the newest open ones that are not attached.
    await expect.poll(() => reads.length).toBeGreaterThan(0);
    expect(reads[0]?.get("attached")).toBe("none");

    await page.getByLabelText("Number or title").fill("1287");
    await expect.poll(() => reads.at(-1)?.get("number")).toBe("1287");
    const last = reads.at(-1);
    expect(last?.getAll("status")).toEqual(["firing", "acknowledged", "snoozed"]);
    expect(last?.get("attached")).toBe("none");
    // Not itself, not the resolved one, not the attached one.
    await expect.poll(() => candidates().elements().length).toBe(1);
    const radio = page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ });
    await expect.element(radio).toBeVisible();
    expect(page.getByRole("radio", { name: /#1288/ }).elements()).toHaveLength(0);
    await expect
      .element(dialog().getByRole("button", { name: "Attach", exact: true }))
      .toBeDisabled();

    await radio.click();
    const preview = page.getByTestId("attach-preview");
    await expect
      .element(preview.getByTestId("attach-preview-status"))
      .toHaveTextContent("#1288 takes the status of #1287: Firing.");
    await expect
      .element(preview.getByTestId("attach-preview-chains"))
      .toHaveTextContent("Its running Escalation chain stops: payments.");
    await expect
      .element(preview.getByText("Its ack timeout and Reminders stop until it is detached."))
      .toBeVisible();
    await expect
      .element(page.getByTestId("attach-critical-warning"))
      .toHaveTextContent(
        "#1288 is critical and #1287 is not: its Escalation chains for critical stop.",
      );

    await dialog().getByRole("button", { name: "Attach", exact: true }).click();
    expect(onAttach).toHaveBeenCalledTimes(1);
    expect(onAttach.mock.calls[0]?.[0]).toMatchObject({ id: MAIN.id, number: 1287 });
  });

  test("searches titles with other text, and names the Owner the main Alert Group gives without the critical warning for a critical main one", async () => {
    LISTED[0] = {
      ...MAIN,
      status: "acknowledged",
      severity_level: "critical",
      owner: { id: "SR0000000IVAN", name: "Ivan Petrov", login: "ivan", deactivated: false },
    };
    try {
      await renderDialog();
      await page.getByLabelText("Number or title").fill("Postgres");
      await expect.poll(() => reads.at(-1)?.get("q")).toBe("Postgres");
      await page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
      await expect
        .element(page.getByTestId("attach-preview-status"))
        .toHaveTextContent("#1288 takes the status of #1287: Acknowledged by Ivan Petrov.");
      expect(page.getByTestId("attach-critical-warning").elements()).toHaveLength(0);
    } finally {
      LISTED[0] = MAIN;
    }
  });

  test("offers open candidates from a replica without attachment fields", async () => {
    const legacy = {
      ...MAIN,
      attached_count: undefined,
      attached_to: undefined,
      resolved_with: undefined,
    };
    vi.mocked(window.fetch).mockResolvedValueOnce(
      new Response(JSON.stringify({ items: [legacy], next_cursor: null }), {
        headers: { "Content-Type": "application/json" },
      }),
    );
    await renderDialog();
    await expect
      .element(page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }))
      .toBeVisible();
  });

  test("remembers a Detach while the first search is still in flight", async () => {
    let release!: (value: Response) => void;
    const held = new Promise<Response>((resolve) => {
      release = resolve;
    });
    vi.mocked(window.fetch).mockReturnValueOnce(held);
    const { queryClient } = await renderDialog();
    await vi.waitFor(() => expect(queryClient.isFetching()).toBe(1));
    applyHint(queryClient, { type: "alert-group", id: MAIN.id });
    release(searchPage([], null));
    await expect
      .element(page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }))
      .toBeVisible();
    expect(window.fetch).toHaveBeenCalledTimes(2);
  });

  test("offers a newly detached target without changing an empty search result", async () => {
    vi.mocked(window.fetch).mockResolvedValueOnce(searchPage([], null));
    const { queryClient } = await renderDialog();
    await expect.element(page.getByText(i18n.t("commands.attach.noCandidates"))).toBeVisible();
    applyHint(queryClient, { type: "alert-group", id: MAIN.id });
    await expect
      .element(page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }))
      .toBeVisible();
  });

  test("updates the warning when the main Alert Group stops being critical", async () => {
    try {
      LISTED[0] = { ...MAIN, severity_level: "critical" };
      const { queryClient } = await renderDialog();
      await page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
      expect(page.getByTestId("attach-critical-warning").elements()).toHaveLength(0);
      LISTED[0] = MAIN;
      applyHint(queryClient, { type: "alert-group", id: MAIN.id });
      await expect.element(page.getByTestId("attach-critical-warning")).toBeVisible();
    } finally {
      LISTED[0] = MAIN;
    }
  });

  test("limits a mixed preview to open, independent Alert Groups that fit", async () => {
    vi.mocked(window.fetch).mockResolvedValueOnce(
      searchPage([{ ...MAIN, attached_count: 99 }], null),
    );
    const groups = [
      alertGroup({ id: "AG000000001292", status: "resolved" }),
      alertGroup({ id: "AG000000001293", attached_count: 1 }),
      ATTACHING,
      alertGroup({ id: "AG000000001294", escalation_chains: [alertGroupChain()] }),
    ];
    await renderDialog({ groups });
    await page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
    await expect
      .element(page.getByTestId("attach-preview-status"))
      .toHaveTextContent("1 Alert Group takes the status of #1287: Firing.");
    await expect
      .element(page.getByTestId("attach-preview-chains"))
      .toHaveTextContent("Their running Escalation chain stops: payments.");
    await expect
      .element(page.getByTestId("attach-preview-partial"))
      .toHaveTextContent(
        "This preview covers only Alert Groups that can be attached now, up to the limit. Each selected Alert Group gets its own result.",
      );
  });

  test("offers the next page when every result on the first page is excluded", async () => {
    vi.mocked(window.fetch)
      .mockResolvedValueOnce(searchPage([ATTACHING, { ...MAIN, attached_count: 100 }], "more"))
      .mockResolvedValueOnce(searchPage([{ ...MAIN, id: "AG000000001295", number: 1295 }], null));
    await renderDialog();
    await page.getByRole("button", { name: "Load more" }).click();
    await expect
      .element(page.getByRole("radio", { name: /#1295 PostgresPrimaryDown/ }))
      .toBeVisible();
    expect(candidates().elements()).toHaveLength(1);
  });

  test("drops a selection that fills up on refresh and clears it when another search starts", async () => {
    const { onAttach, queryClient } = await renderDialog();
    const submit = dialog().getByRole("button", { name: "Attach", exact: true });
    const radio = page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ });
    await radio.click();
    await expect.element(submit).toBeEnabled();
    try {
      LISTED[0] = { ...MAIN, attached_count: 100 };
      applyHint(queryClient, { type: "alert-group", id: MAIN.id });
      await expect.element(submit).toBeDisabled();
      expect(candidates().elements()).toHaveLength(0);
      expect(page.getByTestId("attach-preview").elements()).toHaveLength(0);
    } finally {
      LISTED[0] = MAIN;
    }
    await page.getByLabelText("Number or title").fill("1287");
    await radio.click();
    await page.getByLabelText("Number or title").fill("0");
    await expect.element(submit).toBeDisabled();
    expect(onAttach).not.toHaveBeenCalled();
  });

  test("shows a refusal at the search field", async () => {
    await renderDialog({
      error: "That Alert Group is attached itself: attach to its main Alert Group #1287 instead.",
    });
    const field = page.getByLabelText("Number or title");
    await expect.element(field).toHaveAttribute("aria-invalid", "true");
    await expect
      .element(field)
      .toHaveAccessibleDescription(
        "That Alert Group is attached itself: attach to its main Alert Group #1287 instead.",
      );
  });

  test("speaks of the selected Alert Groups in a bulk Attach, leaving them all out of the search", async () => {
    const other = alertGroup({ id: "AG000000001291", number: 1291, title: "CartErrors" });
    await renderDialog({
      groups: [ATTACHING, other],
      excluded: [ATTACHING.id, other.id, MAIN.id],
      title: i18n.t("commands.attach.titleBulk", { count: 2 }),
    });
    await expect
      .element(
        dialog().getByRole("heading", { name: "Attach 2 Alert Groups to the main Alert Group" }),
      )
      .toBeVisible();
    // The main one is among those being attached here: nothing may be offered.
    await expect
      .element(dialog().getByText("No open Alert Group that may be a main one matches."))
      .toBeVisible();
  });

  test("previews a bulk Attach with the plural of the Alert Groups and their chains", async () => {
    const other = alertGroup({
      id: "AG000000001291",
      number: 1291,
      title: "CartErrors",
      escalation_chains: [alertGroupChain({ run_id: "ER0000000000BB" })],
    });
    await renderDialog({
      groups: [ATTACHING, other],
      title: i18n.t("commands.attach.titleBulk", { count: 2 }),
    });
    await page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
    await expect
      .element(page.getByTestId("attach-preview-status"))
      .toHaveTextContent("2 Alert Groups take the status of #1287: Firing.");
    await expect
      .element(page.getByTestId("attach-preview-chains"))
      .toHaveTextContent("Their 2 running Escalation chains stop: payments, devops.");
    await expect
      .element(page.getByTestId("attach-critical-warning"))
      .toHaveTextContent(
        "#1288 is critical and #1287 is not: its Escalation chains for critical stop.",
      );
  });

  test("speaks Russian, with the plurals", async () => {
    await i18n.changeLanguage("ru");
    await renderDialog({ title: i18n.t("commands.attach.title", { number: 1288 }) });
    await expect
      .element(
        dialog().getByRole("heading", { name: "Присоединить #1288 к основной группе алертов" }),
      )
      .toBeVisible();
    await userEvent.fill(page.getByLabelText("Номер или заголовок"), "1287");
    await page.getByRole("radio", { name: /#1287 PostgresPrimaryDown/ }).click();
    await expect
      .element(page.getByTestId("attach-preview-status"))
      .toHaveTextContent("#1288 примет статус #1287: Горит.");
    await expect
      .element(page.getByTestId("attach-preview-chains"))
      .toHaveTextContent("Её 1 запущенная цепочка эскалации останавливается: payments.");
    await expect
      .element(page.getByTestId("attach-critical-warning"))
      .toHaveTextContent(
        "#1288 критическая, а #1287 нет: её цепочки эскалации для критических останавливаются.",
      );
    await expect
      .element(dialog().getByRole("button", { name: "Присоединить", exact: true }))
      .toBeEnabled();
    expect(i18n.t("commands.attach.titleBulk", { count: 5 })).toBe(
      "Присоединить 5 групп алертов к основной",
    );
    expect(i18n.t("commands.attach.titleBulk", { count: 3 })).toBe(
      "Присоединить 3 группы алертов к основной",
    );
    // 21 and 31 take the form of one, and still name their number.
    expect(i18n.t("commands.attach.chainsStop", { count: 21, names: "a" })).toBe(
      "Её 21 запущенная цепочка эскалации останавливается: a.",
    );
    expect(i18n.t("commands.attach.chainsStopBulk", { count: 31, names: "a" })).toBe(
      "Их 31 запущенная цепочка эскалации останавливается: a.",
    );
    expect(i18n.t("commands.attach.chainsStopBulk", { count: 5, names: "a" })).toBe(
      "Их 5 запущенных цепочек эскалации останавливаются: a.",
    );
  });
});
