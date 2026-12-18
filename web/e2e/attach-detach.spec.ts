// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Attach and Detach in the web UI against `muster dev` (C-37.FR-1, FR-12 to FR-14, AC-12): Verification steps 1 to 8 of
// their story. The fake Alertmanager fires PostgresPrimaryDown (warning) on the Route "att-databases" and
// CheckoutLatencyHigh (critical) on "att-payments", whose Escalation chain runs, plus three more of payments for the
// bulk Attach, one of them resolved. Ivan, a Responder, opens CheckoutLatencyHigh and attaches it to PostgresPrimaryDown
// through the dialog, which warns that its chains for critical stop; its page then has the notice with the link and
// "Detach" and no other command; the main one lists it with its Alerts; an acknowledgement of the main one is followed;
// the list marks it; a bulk Attach gives an outcome per Alert Group, a resolved one refused; a bulk Acknowledge names
// the main one of an attached one it refused; a Viewer sees no control; Detach brings the commands back with the
// status kept and names the main one in the Timeline with a link; and a resolve of the main one resolves another
// attached one, which reads "Resolved with #{M}". The numbers are those the run makes, not the PRD's #1287 and #1288.

import { expect, test, type Page } from "@playwright/test";

import {
  type SeededGroup,
  adminApi,
  dropAttach,
  ensureLocalUser,
  expectNoHorizontalScroll,
  TEAM_SPEC_PASSWORD,
  seedAttach,
  shot,
  signIn,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

const PREFIX = "att";
const IVAN = "att-ivan";
const VIEWER = "att-viewer";
const run = Math.random().toString(36).slice(2, 7);
const NAMES = {
  main: `PostgresPrimaryDown${run}`,
  attached: `CheckoutLatencyHigh${run}`,
  cart: `CartErrors${run}`,
  search: `SearchSlow${run}`,
  old: `OldCheckout${run}`,
};

let groups: Record<string, SeededGroup> = {};
const g = (key: keyof typeof NAMES): SeededGroup => {
  const found = groups[NAMES[key]];
  expect(found, NAMES[key]).toBeDefined();
  return found ?? { id: "", number: 0, title: "" };
};

test.beforeAll(async () => {
  test.setTimeout(180_000);
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, IVAN, "responder");
    await ensureLocalUser(admin, VIEWER, "viewer");
  } finally {
    await admin.dispose();
  }
  groups = await seedAttach(PREFIX, [
    { name: NAMES.main, route: "db", severity: "warning" },
    { name: NAMES.attached, route: "pay", severity: "critical" },
    { name: NAMES.cart, route: "pay", severity: "warning" },
    { name: NAMES.search, route: "pay", severity: "warning" },
    { name: NAMES.old, route: "pay", severity: "warning" },
  ]);
  const resolver = await adminApi();
  try {
    await resolver.call("POST", `/api/v1/alert-groups/${g("old").id}/resolve`, {});
  } finally {
    await resolver.dispose();
  }
});

test.afterAll(async () => {
  await dropAttach(PREFIX);
});

/** The rows of the desktop list. */
function rows(page: Page) {
  return page
    .getByRole("table", { name: "Alert Groups" })
    .getByRole("row")
    .filter({ has: page.getByRole("cell") });
}

function rowOf(page: Page, group: SeededGroup) {
  return rows(page).filter({ hasText: group.title });
}

test("attaches a critical Alert Group to a warning one through the dialog, which warns that its chains for critical stop", async ({
  page,
}) => {
  const csp = watchCsp(page);
  const main = g("main");
  const attached = g("attached");
  await signIn(page, IVAN, TEAM_SPEC_PASSWORD);

  // 1. The command "Attach to #…" on the critical Alert Group.
  await page.goto(`/alert-groups/${attached.id}`);
  const bar = page.getByTestId("command-buttons");
  await expect(bar.getByRole("button", { name: "Attach to #…" })).toBeVisible();
  await bar.getByRole("button", { name: "Attach to #…" }).click();

  // 2. The dialog: the search offers the main one and not the Alert Group itself; the preview warns.
  const dialog = page.getByRole("dialog", {
    name: `Attach #${attached.number} to the main Alert Group`,
  });
  await expect(dialog).toBeVisible();
  await dialog.getByLabel("Number or title").fill(String(attached.number));
  await expect(
    dialog.getByText("No open Alert Group that may be a main one matches."),
  ).toBeVisible();
  await dialog.getByLabel("Number or title").fill(String(main.number));
  const choice = dialog.getByRole("radio", { name: new RegExp(`#${main.number} ${main.title}`) });
  await expect(choice).toBeVisible();
  await expect(dialog.getByRole("radio")).toHaveCount(1);
  await choice.check();
  await expect(dialog.getByTestId("attach-preview-status")).toHaveText(
    `#${attached.number} takes the status of #${main.number}: Firing.`,
  );
  await expect(dialog.getByTestId("attach-preview-chains")).toHaveText(
    `Its running Escalation chain stops: ${PREFIX}-payments.`,
  );
  await expect(dialog.getByTestId("attach-critical-warning")).toHaveText(
    `#${attached.number} is critical and #${main.number} is not: its Escalation chains for critical stop.`,
  );
  await shot(page, "attach-dialog");
  await dialog.getByRole("button", { name: "Attach", exact: true }).click();
  await expect(dialog).toHaveCount(0);

  // 3. The notice with its link and Detach, and no Acknowledge, Resolve or Snooze.
  const notice = page.getByTestId("notice-attached");
  await expect(notice.getByTestId("notice-attached-text")).toHaveText(
    `This Alert Group is attached to #${main.number} and follows its status.`,
  );
  await expect(notice.getByRole("link", { name: `#${main.number}` })).toHaveAttribute(
    "href",
    `/alert-groups/${main.id}`,
  );
  await expect(notice.getByRole("button", { name: "Detach" })).toBeVisible();
  await expect(page.getByTestId("command-buttons")).toHaveCount(0);
  for (const name of ["Acknowledge", "Resolve", "Snooze"]) {
    await expect(page.getByRole("button", { name, exact: true })).toHaveCount(0);
  }
  await expect(page.getByTestId("alert-group-header").getByTestId("attached-mark")).toHaveText(
    `→ #${main.number}`,
  );
  await shot(page, "attach-notice");

  // 4. The main Alert Group lists it with its Route, status and Alerts, and its Alerts under its number.
  await page.goto(`/alert-groups/${main.id}`);
  const section = page.getByTestId("attached-alert-groups");
  await expect(section.getByRole("heading", { name: "Attached Alert Groups" })).toBeVisible();
  const row = section.getByTestId("attached-alert-group");
  await expect(row).toHaveCount(1);
  await expect(row.getByTestId("attached-title")).toHaveText(
    `#${attached.number} ${attached.title}`,
  );
  await expect(row.getByTestId("attached-route")).toHaveText(`${PREFIX}-payments`);
  await expect(row.getByTestId("alert-group-status")).toHaveText("Firing");
  await expect(row.getByTestId("attached-alerts")).toHaveText("1 of 1 firing");
  await expect(row.getByRole("button", { name: `Detach #${attached.number}` })).toBeVisible();
  await expect(page.getByTestId("alert-group-header").getByTestId("attached-count")).toHaveText(
    "1 attached",
  );
  const alerts = page.getByTestId("alert-group-alerts");
  await expect(
    alerts.getByRole("list", { name: "Alerts", exact: true }).getByTestId("alert"),
  ).toHaveCount(1);
  const theirs = alerts.getByTestId("attached-alerts");
  await expect(
    theirs.getByRole("heading", { name: `#${attached.number} ${attached.title}` }),
  ).toBeVisible();
  await expect(theirs.getByTestId("alert")).toHaveCount(1);
  await shot(page, "attach-main-section");

  // An acknowledgement of the main Alert Group is followed by the attached one, by Ivan.
  await page.getByTestId("command-buttons").getByRole("button", { name: "Acknowledge" }).click();
  await expect(page.getByTestId("alert-group-header").getByTestId("alert-group-status")).toHaveText(
    "Acknowledged",
  );
  await expect(row.getByTestId("alert-group-status")).toHaveText("Acknowledged");
  await page.goto(`/alert-groups/${attached.id}`);
  await expect(page.getByTestId("alert-group-header").getByTestId("alert-group-status")).toHaveText(
    "Acknowledged",
  );
  await expect(page.getByTestId("alert-group-owner")).toContainText(IVAN);
  await expectNoHorizontalScroll(page);
  expect(csp).toEqual([]);
});

test("the list marks the attached one, and a bulk Attach gives each Alert Group its outcome", async ({
  page,
}) => {
  const csp = watchCsp(page);
  const main = g("main");
  const attached = g("attached");
  const cart = g("cart");
  const search = g("search");
  const old = g("old");
  await signIn(page, IVAN, TEAM_SPEC_PASSWORD);

  // 5. The mark and the count in the list.
  await page.goto(`/alert-groups?tab=all&q=${run}`);
  await expect(rowOf(page, attached).getByTestId("attached-mark")).toHaveText(`→ #${main.number}`);
  await expect(rowOf(page, main).getByTestId("attached-count")).toHaveText("1 attached");

  // 6. Preview two eligible rows. Send both and a resolved one in bulk: an outcome each, the resolved one refused.
  await page.getByRole("button", { name: "Select", exact: true }).click();
  for (const x of [cart, search, old]) {
    await page.getByRole("checkbox", { name: `Select #${x.number}`, exact: true }).check();
  }
  const bar = page.getByTestId("bulk-bar");
  await expect(page.getByTestId("bulk-count")).toHaveText("3 selected");
  await bar.getByRole("button", { name: "Attach to #…" }).click();
  const dialog = page.getByRole("dialog", {
    name: "Attach 3 Alert Groups to the main Alert Group",
  });
  await dialog.getByLabel("Number or title").fill(`#${main.number}`);
  await dialog.getByRole("radio", { name: new RegExp(`#${main.number} ${main.title}`) }).check();
  await expect(dialog.getByTestId("attach-preview-status")).toHaveText(
    `2 Alert Groups take the status of #${main.number}: Acknowledged by ${IVAN}.`,
  );
  await dialog.getByRole("button", { name: "Attach", exact: true }).click();
  const result = page.getByRole("dialog", { name: `Result: Attach to #${main.number}` });
  await expect(result.getByTestId("bulk-result-item")).toHaveCount(3);
  expect((await result.getByTestId("bulk-result-item").allTextContents()).toSorted()).toEqual(
    [
      `#${cart.number}: done`,
      `#${search.number}: done`,
      `#${old.number}: This Alert Group is already resolved.`,
    ].toSorted(),
  );
  await expect(result.getByText("Done for 2 of 3 Alert Groups.")).toBeVisible();
  await shot(page, "attach-bulk-result");
  await result.getByRole("button", { name: "Close", exact: true }).last().click();
  await expect(rowOf(page, cart).getByTestId("attached-mark")).toHaveText(`→ #${main.number}`);
  await expect(rowOf(page, main).getByTestId("attached-count")).toHaveText("3 attached");

  // A bulk Acknowledge of an attached one is refused naming its main Alert Group.
  await page.getByRole("checkbox", { name: `Select #${cart.number}`, exact: true }).check();
  await bar.getByRole("button", { name: "Acknowledge", exact: true }).click();
  const refused = page.getByRole("dialog", { name: "Result: Acknowledge" });
  await expect(refused.getByTestId("bulk-result-item")).toHaveText(
    `#${cart.number}: This Alert Group follows #${main.number}; act on #${main.number}, or detach it first.`,
  );
  await refused.getByRole("button", { name: "Close", exact: true }).last().click();
  await expectNoHorizontalScroll(page);
  expect(csp).toEqual([]);
});

test("a Viewer sees no Attach, no Detach and no bulk control", async ({ page }) => {
  const csp = watchCsp(page);
  const main = g("main");
  const attached = g("attached");
  await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);

  // 8. The attached one: the notice without Detach; the main one: the section without Detach; no bulk control.
  await page.goto(`/alert-groups/${attached.id}`);
  await expect(page.getByTestId("notice-attached-text")).toHaveText(
    `This Alert Group is attached to #${main.number} and follows its status.`,
  );
  await expect(page.getByRole("button", { name: "Detach" })).toHaveCount(0);
  await page.goto(`/alert-groups/${main.id}`);
  await expect(page.getByTestId("attached-alert-group")).toHaveCount(3);
  await expect(page.getByRole("button", { name: /^Detach/ })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Attach to #…" })).toHaveCount(0);
  await page.goto(`/alert-groups?q=${run}`);
  await expect(rowOf(page, attached)).toHaveCount(1);
  await expect(page.getByTestId("select-button")).toHaveCount(0);
  await expect(page.getByTestId("command-menu")).toHaveCount(0);
  expect(csp).toEqual([]);
});

test("Detach brings the commands back with the status kept and names the main one in the Timeline; a resolve of the main one resolves another", async ({
  page,
}) => {
  const csp = watchCsp(page);
  const main = g("main");
  const attached = g("attached");
  const cart = g("cart");
  await signIn(page, IVAN, TEAM_SPEC_PASSWORD);

  // 7. Detach: the commands come back with the status and Owner it kept.
  await page.goto(`/alert-groups/${attached.id}`);
  await page.getByTestId("notice-attached").getByRole("button", { name: "Detach" }).click();
  await expect(page.getByTestId("notice-attached")).toHaveCount(0);
  const bar = page.getByTestId("command-buttons");
  await expect(bar.getByRole("button", { name: "Unacknowledge" })).toBeVisible();
  await expect(bar.getByRole("button", { name: "Resolve" })).toBeVisible();
  await expect(bar.getByRole("button", { name: "Attach to #…" })).toBeVisible();
  await expect(page.getByTestId("alert-group-header").getByTestId("alert-group-status")).toHaveText(
    "Acknowledged",
  );
  await expect(page.getByTestId("alert-group-owner")).toContainText(IVAN);
  const timeline = page.getByTestId("timeline");
  const detached = timeline
    .getByTestId("timeline-entry")
    .filter({ hasText: `Detached from #${main.number}` });
  await expect(detached).toHaveCount(1);
  await expect(detached.getByRole("link", { name: `#${main.number}` })).toHaveAttribute(
    "href",
    `/alert-groups/${main.id}`,
  );
  const attachedEntry = timeline
    .getByTestId("timeline-entry")
    .filter({ hasText: `Attached to #${main.number}` });
  await expect(attachedEntry.getByRole("link", { name: `#${main.number}` })).toBeVisible();
  const followed = timeline
    .getByTestId("timeline-entry")
    .filter({ hasText: `Took the status of #${main.number}: Acknowledged` });
  await expect(followed.getByRole("link", { name: `#${main.number}` })).toBeVisible();
  // The person whose acknowledgement of the main Alert Group it followed.
  await expect(followed.getByTestId("timeline-text")).toHaveText(
    `Took the status of #${main.number}: Acknowledged · by ${IVAN}`,
  );
  await shot(page, "attach-detached-timeline");

  // A resolve of the main Alert Group by hand resolves the one still attached, which reads "Resolved with #M".
  await page.goto(`/alert-groups/${main.id}`);
  await expect(page.getByTestId("attached-alert-group")).toHaveCount(2);
  await page.getByTestId("command-buttons").getByRole("button", { name: "Resolve" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Resolve", exact: true }).click();
  await expect(page.getByTestId("alert-group-header").getByTestId("alert-group-status")).toHaveText(
    "Resolved",
  );
  await page.goto(`/alert-groups/${cart.id}`);
  await expect(page.getByTestId("alert-group-resolved-with")).toHaveText(
    `Resolved with #${main.number}`,
  );
  await expect(
    page.getByTestId("alert-group-resolved-with").getByRole("link", { name: `#${main.number}` }),
  ).toHaveAttribute("href", `/alert-groups/${main.id}`);
  await shot(page, "attach-resolved-with");
  expect(csp).toEqual([]);
});
