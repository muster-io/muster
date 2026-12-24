// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Organization settings pages against `muster dev`: Verification steps 1 to 7 of their story. The main navigation
// has one "Organization" entry whose sub-navigation leads to every settings page; General saves the time zone of
// messages, and the start of the working day and the first day of the week, which the Snooze dialog's presets then
// name in English and in Russian, and shows the API's refusal of an empty start at its field (step 4 of the story of
// the Snooze presets in the web UI); Retention shows the server's retention_order refusal at the summaries field;
// Severity levels lists the unmapped value P5 and maps it; Outbound addresses saves a denied network and refuses an
// entry that is not one; Keyring follows an activation by the CLI without a reload; Security saves the token grace and
// shows a conflict; Alert handling lists the buttons of Root messages, which a Destination that follows shows in the
// fake Mattermost server. A Responder sees the three reader pages. The spec puts the Organization, the Admin's
// language and the outbound address policy back as it found them, and no Content Security Policy violation occurs.

import { spawnSync } from "node:child_process";
import { resolve } from "node:path";

import { expect, test, type Page } from "@playwright/test";

import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  ensureLocalUser,
  fakeIntegration,
  fam,
  notify,
  removeIntegration,
  removeNamed,
  removeRoute,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

const SUB_ENTRIES = [
  "General",
  "Severity levels",
  "Alert handling",
  "Security",
  "Outbound addresses",
  "Retention",
  "Keyring",
  "Outgoing heartbeat",
  "Lookup tables",
  "Link rules",
  "Message profiles",
  "System status",
  "Audit log",
];
const MOVED = [
  "Security",
  "Outgoing heartbeat",
  "Lookup tables",
  "Link rules",
  "System status",
  "Audit log",
];
const STALE = "Someone else changed these settings. Reload to see them.";
const RETENTION_ORDER = "Keep Alert Group summaries at least as long as alert details.";
const P5_BANNER = "These values have no mapping and count as warning: P5.";
const NO_PERMISSION = "You do not have permission to see this page.";
const WORKING_WEEK_HINT = "Snooze presets end at this time and on this day.";
const INVALID_FORMAT = "This value has the wrong format.";
const WEEKDAYS = ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"];

type Organization = Record<string, unknown> & {
  outgoing_heartbeat: { proxy: Record<string, unknown> };
};
interface OutboundPolicy {
  policy: string;
  allowed: string[];
  denied: string[];
}
interface KeyringKey {
  id: string;
  active: boolean;
  held_by: string[];
  state: string;
}

let savedOrganization: Organization | undefined;
let savedPolicy: OutboundPolicy | undefined;

async function withAdmin<T>(run: (admin: Api) => Promise<T>): Promise<T> {
  const admin = await adminApi();
  try {
    return await run(admin);
  } finally {
    await admin.dispose();
  }
}

/** The Organization as an update: everything as read, the stored Secrets kept. */
function organizationInput(org: Organization): Record<string, unknown> {
  const { id: _id, etag: _etag, outgoing_heartbeat: heartbeat, ...rest } = org;
  const { password_status: _password, ...proxy } = heartbeat.proxy;
  return { ...rest, outgoing_heartbeat: { proxy } };
}

test.beforeAll(async () => {
  await withAdmin(async (admin) => {
    savedOrganization = await admin.call<Organization>("GET", "/api/v1/organization");
    savedPolicy = await admin.call<OutboundPolicy>("GET", "/api/v1/organization/outbound-policy");
  });
});

test.afterAll(async () => {
  await withAdmin(async (admin) => {
    if (savedOrganization !== undefined) {
      const current = await admin.call<{ etag: string }>("GET", "/api/v1/organization");
      await admin.call("PUT", "/api/v1/organization", organizationInput(savedOrganization), {
        "If-Match": current.etag,
      });
    }
    if (savedPolicy !== undefined) {
      const current = await admin.call<{ etag: string }>(
        "GET",
        "/api/v1/organization/outbound-policy",
      );
      const { policy, allowed, denied } = savedPolicy;
      await admin.call(
        "PUT",
        "/api/v1/organization/outbound-policy",
        { policy, allowed, denied },
        { "If-Match": current.etag },
      );
    }
  });
});

/** The language of a profile; null follows the browser. */
type Language = "en" | "ru" | null;

/** The start of the working day and the first day of the week of the Organization. */
interface WorkingWeek {
  workday_start: string;
  week_start: string;
}

/** Sets the language of the Admin's profile, keeping the rest of it. */
async function adminLanguage(language: Language): Promise<void> {
  await withAdmin(async (admin) => {
    const me = await admin.call<{ user: { name: string } }>("GET", "/api/v1/me");
    await admin.call("PUT", "/api/v1/me", { name: me.user.name, language });
  });
}

/** Sets the start of the working day and the first day of the week, keeping the rest of the Organization. */
async function setWorkingWeek({ workday_start, week_start }: WorkingWeek): Promise<void> {
  await withAdmin(async (admin) => {
    const org = await admin.call<Organization & { etag: string }>("GET", "/api/v1/organization");
    await admin.call(
      "PUT",
      "/api/v1/organization",
      { ...organizationInput(org), workday_start, week_start },
      { "If-Match": org.etag },
    );
  });
}

function nav(page: Page, name: string) {
  return page.getByRole("navigation", { name: "Main" }).getByRole("link", { name, exact: true });
}

function subNav(page: Page) {
  return page.getByRole("navigation", { name: "Organization" });
}

function sub(page: Page, name: string) {
  return subNav(page).getByRole("link", { name, exact: true });
}

function save(page: Page) {
  return page.getByRole("button", { name: "Save", exact: true }).click();
}

test("one Organization entry leads to General, which saves the time zone of messages", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);

  // 1. "Organization" and none of the moved entries → the thirteen sub-entries → General → "Europe/Berlin" → "Saved.".
  await expect(nav(page, "Organization")).toBeVisible();
  for (const entry of MOVED) {
    await expect(nav(page, entry)).toHaveCount(0);
  }
  await nav(page, "Organization").click();
  await expect(page).toHaveURL(/\/admin\/organization\/general$/);
  await expect(nav(page, "Organization")).toHaveAttribute("aria-current", "page");
  await expect(subNav(page).getByRole("link")).toHaveText(SUB_ENTRIES);
  await expect(page.getByRole("heading", { name: "General", level: 1 })).toBeVisible();
  const zone = page.getByLabel("Time zone of messages");
  await expect(zone).toHaveValue("UTC");
  await expect(zone).toHaveAccessibleDescription(
    "Times in messages use this time zone. Each user sees the web UI in their own time zone.",
  );
  await page.getByLabel("Search time zones").fill("berl");
  await expect(
    zone.locator("option", { hasText: /^Europe\/Berlin \(UTC\+0[12]:00\)$/ }),
  ).toHaveCount(1);
  await zone.selectOption("Europe/Berlin");
  const sending = page.waitForRequest(
    (req) => req.method() === "PUT" && req.url().endsWith("/api/v1/organization"),
  );
  await save(page);
  const body: unknown = (await sending).postDataJSON();
  expect(body).toMatchObject({ time_zone: "Europe/Berlin" });
  expect(body).not.toHaveProperty("default_message_profile_id");
  expect(body).not.toHaveProperty("message_status_styles");
  expect(body).not.toHaveProperty("message_label_exclusions");
  await expect(page.getByTestId("general-status")).toHaveText("Saved.");
  await shot(page, "organization-general");
  const org = await withAdmin((admin) =>
    admin.call<{ time_zone: string }>("GET", "/api/v1/organization"),
  );
  expect(org.time_zone).toBe("Europe/Berlin");

  await sub(page, "Audit log").click();
  await expect(page).toHaveURL(/\/admin\/audit-log$/);
  await expect(nav(page, "Organization")).toHaveAttribute("aria-current", "page");
  await page.getByLabel("Action", { exact: true }).fill("organization.updated");
  await page.getByLabel("Action", { exact: true }).press("Enter");
  await expect(page).toHaveURL(/[?&]action=organization\.updated/);
  const newest = page.getByRole("table", { name: "Audit log" }).getByRole("row").nth(1);
  await expect(newest).toContainText("organization.updated");
  await expect(newest.getByTestId("audit-diff")).toContainText("Europe/Berlin");
  expect(csp).toEqual([]);
});

test("General saves the working day and week, which the Snooze presets name, and refuses an empty start", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  // A firing Alert Group, whose Snooze dialog offers the presets.
  const integration = await fakeIntegration("org-week");
  await fam("PUT", "/groups/owk", {
    receiver: "org-week",
    route: "{}",
    labels: { alertname: "OrgWeek" },
  });
  await fam("PUT", "/groups/owk/alerts/w1", { labels: { team: "org-week" } });
  await notify(integration, "owk", { reason: "first notification" });
  const group = await withAdmin(
    async (admin) =>
      (
        await admin.call<{ items: { alert_group?: { id: string; number: number } }[] }>(
          "GET",
          `/api/v1/integrations/${integration}/alerts`,
        )
      ).items[0]?.alert_group ?? { id: "", number: 0 },
  );
  // What the test changes, read first and put back exactly as read.
  const saved = await withAdmin(async (admin) => {
    const me = await admin.call<{ user: { language?: Language } }>("GET", "/api/v1/me");
    const org = await admin.call<WorkingWeek>("GET", "/api/v1/organization");
    return {
      language: me.user.language ?? null,
      week: { workday_start: org.workday_start, week_start: org.week_start },
    };
  });
  await signInAdmin(page);
  try {
    // 4. "Start of the working day" 08:30 and "First day of the week" Sunday under the time zone → "Saved.".
    await page.goto("/admin/organization/general");
    const start = page.getByLabel("Start of the working day");
    const week = page.getByLabel("First day of the week");
    await expect(start).toHaveValue("09:00");
    await expect(week).toHaveValue("monday");
    await expect(week.locator("option")).toHaveText(WEEKDAYS);
    await expect(start).toHaveAccessibleDescription(WORKING_WEEK_HINT);
    await expect(week).toHaveAccessibleDescription(WORKING_WEEK_HINT);
    await start.fill("08:30");
    await week.selectOption("sunday");
    await save(page);
    await expect(page.getByTestId("general-status")).toHaveText("Saved.");
    await shot(page, "general-working-week-en");
    const org = await withAdmin((admin) =>
      admin.call<{ workday_start: string; week_start: string }>("GET", "/api/v1/organization"),
    );
    expect([org.workday_start, org.week_start]).toEqual(["08:30", "sunday"]);

    // The Snooze dialog of an Alert Group names them.
    await page.goto(`/alert-groups/${group.id}`);
    await page.getByRole("button", { name: "Snooze", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: `Snooze #${group.number}` });
    await expect(dialog.getByTestId("snooze-preset-end-week_start")).toContainText("08:30");
    for (const name of ["Until tomorrow 08:30", "Until Sunday 08:30"]) {
      await expect(dialog.getByRole("radio", { name, exact: true })).toBeAttached();
    }
    await shot(page, "general-working-week-snooze-en");

    // "Start of the working day" cleared → "Save" → the API's refusal at the field.
    await page.goto("/admin/organization/general");
    await start.fill("");
    await save(page);
    await expect(start).toHaveAttribute("aria-invalid", "true");
    await expect(start).toHaveAccessibleDescription(`${INVALID_FORMAT} ${WORKING_WEEK_HINT}`);
    await expect(page.getByText(INVALID_FORMAT, { exact: true })).toHaveCount(1);
    await expect(start).toBeFocused();
    await expect(page.getByTestId("general-status")).toHaveText("");
    await shot(page, "general-working-week-refused-en");

    // In Russian: the General page and «До завтра 08:30», «До воскресенья 08:30».
    await adminLanguage("ru");
    await page.reload();
    await expect(page.getByLabel("Начало рабочего дня")).toHaveValue("08:30");
    await expect(page.getByLabel("Первый день недели").locator("option:checked")).toHaveText(
      "Воскресенье",
    );
    await expect(
      page.getByText("В это время и в этот день заканчиваются пресеты откладывания."),
    ).toBeVisible();
    await shot(page, "general-working-week-ru");
    await page.goto(`/alert-groups/${group.id}`);
    await page.getByRole("button", { name: "Отложить", exact: true }).click();
    const russian = page.getByRole("dialog", { name: `Отложить #${group.number}` });
    await expect(russian.getByTestId("snooze-preset-end-tomorrow")).toContainText("Закончится");
    for (const name of ["До завтра 08:30", "До воскресенья 08:30"]) {
      await expect(russian.getByRole("radio", { name, exact: true })).toBeAttached();
    }
    await shot(page, "general-working-week-snooze-ru");
  } finally {
    await adminLanguage(saved.language);
    await setWorkingWeek(saved.week);
  }
  expect(csp).toEqual([]);
});

test("General sets the Team label, and refuses a label that an Internal alert sets", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  const saved = await withAdmin(async (admin) => {
    const me = await admin.call<{ user: { language?: Language } }>("GET", "/api/v1/me");
    return me.user.language ?? null;
  });
  await signInAdmin(page);
  try {
    // 8. "Team label" is `team` by default, under the time zone.
    await page.goto("/admin/organization/general");
    const label = page.getByLabel("Team label", { exact: true });
    await expect(label).toHaveValue("team");
    await expect(page.getByText("Team label", { exact: true })).toHaveCount(1);
    await expect(label).toHaveAccessibleDescription(
      /The label whose value names the Team of an Alert, by the Team's slug\./,
    );

    // `team_id` is set by an Internal alert: the API refuses it at the field and nothing is saved.
    await label.fill("team_id");
    await save(page);
    await expect(label).toHaveAttribute("aria-invalid", "true");
    await expect(
      page.getByText(
        "An Internal alert sets this label itself, so it cannot be the Team label. Choose another.",
      ),
    ).toHaveCount(1);
    await expect(label).toBeFocused();
    await expect(page.getByTestId("general-status")).toHaveText("");
    await shot(page, "general-team-label-refused-en");
    const kept = await withAdmin((admin) =>
      admin.call<{ team_label: string }>("GET", "/api/v1/organization"),
    );
    expect(kept.team_label).toBe("team");

    // A name that is no label is stopped before it is sent.
    await label.fill("my label");
    await save(page);
    await expect(label).toHaveAttribute("aria-invalid", "true");
    await expect(page.getByText(INVALID_FORMAT, { exact: true })).toHaveCount(1);

    // `service_team` is saved, and the Teams page names the label.
    await label.fill("service_team");
    await save(page);
    await expect(page.getByTestId("general-status")).toHaveText("Saved.");
    await page.goto("/teams");
    await expect(page.getByTestId("team-label-name")).toHaveText("service_team");
    await shot(page, "teams-team-label-changed");

    // In Russian: the field and the refusal.
    await adminLanguage("ru");
    await page.goto("/admin/organization/general");
    const russian = page.getByLabel("Метка команды", { exact: true });
    await expect(russian).toHaveValue("service_team");
    await russian.fill("schedule");
    await page.getByRole("button", { name: "Сохранить", exact: true }).click();
    await expect(
      page.getByText(
        "Эту метку выставляет сам внутренний алерт, поэтому она не может быть меткой команды. Выберите другую.",
      ),
    ).toHaveCount(1);
    await shot(page, "general-team-label-refused-ru");
  } finally {
    await adminLanguage(saved);
    await withAdmin(async (admin) => {
      const org = await admin.call<Organization & { etag: string }>("GET", "/api/v1/organization");
      await admin.call(
        "PUT",
        "/api/v1/organization",
        { ...organizationInput(org), team_label: "team" },
        { "If-Match": org.etag },
      );
    });
  }
  expect(csp).toEqual([]);
});

test("General edits the working days and the end of the working day, which a Team without its own follows", async ({
  page,
}) => {
  const csp = watchCsp(page);
  const teamId = await withAdmin(
    async (admin) =>
      (
        await admin.call<{ id: string }>("POST", "/api/v1/teams", {
          name: "org-hours",
          slug: "org-hours",
          own_working_hours: false,
        })
      ).id,
  );
  await signInAdmin(page);
  try {
    // 6. "Working days" Monday to Friday and "End of the working day" 18:00 are shown with the start.
    await page.goto("/admin/organization/general");
    const end = page.getByLabel("End of the working day", { exact: true });
    const days = page.getByTestId("organization-working-days-days");
    await expect(page.getByLabel("Start of the working day")).toHaveValue("09:00");
    await expect(end).toHaveValue("18:00");
    await expect(days.getByRole("checkbox")).toHaveCount(7);
    for (const [day, checked] of [
      ["Mon", true],
      ["Tue", true],
      ["Wed", true],
      ["Thu", true],
      ["Fri", true],
      ["Sat", false],
      ["Sun", false],
    ] as const) {
      await expect(days.getByRole("checkbox", { name: day })).toBeChecked({ checked });
    }
    await expect(
      page.getByText(
        "The Working hours of the Organization, which every Team without its own follows.",
      ),
    ).toBeVisible();
    await shot(page, "general-working-hours-en");

    // An end that is not later than the start shows the message at the field.
    await end.fill("08:00");
    await save(page);
    await expect(end).toHaveAttribute("aria-invalid", "true");
    await expect(page.getByText("The end must be later than the start.")).toBeVisible();
    await expect(page.getByTestId("general-status")).toHaveText("");
    await shot(page, "general-working-hours-refused-en");

    // Thursday at the latest, until 17:00 → "Saved."; a Team without its own Working hours follows.
    await end.fill("17:00");
    await days.getByRole("checkbox", { name: "Fri" }).uncheck();
    await save(page);
    await expect(page.getByTestId("general-status")).toHaveText("Saved.");
    const org = await withAdmin((admin) =>
      admin.call<{ working_days: string[]; workday_end: string }>("GET", "/api/v1/organization"),
    );
    expect(org.working_days).toEqual(["monday", "tuesday", "wednesday", "thursday"]);
    expect(org.workday_end).toBe("17:00");
    await page.goto(`/teams/${teamId}`);
    // The time zone is the Organization's, which an earlier test of the file may have changed.
    await expect(page.getByTestId("working-hours-summary")).toHaveText(
      /^Organization default: Mon–Thu 09:00–17:00, \S+$/,
    );
    // No day is refused at the field.
    await page.goto("/admin/organization/general");
    for (const day of ["Mon", "Tue", "Wed", "Thu"]) {
      await days.getByRole("checkbox", { name: day }).uncheck();
    }
    await save(page);
    await expect(page.getByText("Fill in this field.")).toBeVisible();
    await expect(page.getByTestId("general-status")).toHaveText("");
  } finally {
    await withAdmin(async (admin) => {
      await admin.call("DELETE", `/api/v1/teams/${teamId}`);
    });
  }
  expect(csp).toEqual([]);
});

test("Retention shows the order refusal at the summaries field, then saves", async ({ page }) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/admin/organization/retention");

  // 2. "Alert Group summaries" 30 while "Alert details" is 90 → the refusal at the field → 90 → "Saved.".
  const details = page.getByLabel("Alert details (days)");
  const summaries = page.getByLabel("Alert Group summaries (days)");
  await details.fill("90");
  await summaries.fill("30");
  await save(page);
  await expect(summaries).toHaveAttribute("aria-invalid", "true");
  await expect(summaries).toHaveAccessibleDescription(
    new RegExp(RETENTION_ORDER.replace(".", "\\.")),
  );
  await expect(page.getByText(RETENTION_ORDER)).toHaveCount(1);
  await expect(summaries).toBeFocused();
  await shot(page, "organization-retention-order");
  await summaries.fill("90");
  await save(page);
  await expect(page.getByTestId("retention-status")).toHaveText("Saved.");
  await expect(page.getByText(RETENTION_ORDER)).toHaveCount(0);
  expect(csp).toEqual([]);
});

test("Alert handling saves Direct messages with If-Match and shows its Audit log diff; default rules reject the action", async ({
  page,
}) => {
  await signInAdmin(page);
  const org = await withAdmin((admin) =>
    admin.call<Organization & { etag: string }>("GET", "/api/v1/organization"),
  );
  try {
    await page.goto("/admin/organization/alert-handling");
    const toggle = page.getByRole("switch", { name: "Direct messages", exact: true });
    await expect(toggle).toBeChecked();
    await expect(toggle).toHaveAccessibleDescription(
      "Muster may Page people by direct message from its bot. Alert titles then appear in personal chats.",
    );
    await toggle.uncheck();
    const sending = page.waitForRequest(
      (req) => req.method() === "PUT" && req.url().endsWith("/api/v1/organization"),
    );
    await save(page);
    const update = await sending;
    expect(await update.headerValue("If-Match")).toBe(org.etag);
    expect(update.postDataJSON()).toMatchObject({
      direct_messages: false,
      instance_labels: org.instance_labels,
    });
    await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
    await page.goto("/admin/audit-log?action=organization.updated");
    const change = page
      .getByRole("table", { name: "Audit log" })
      .getByRole("row")
      .nth(1)
      .getByTestId("audit-diff");
    await expect(change).toContainText(/Direct messages:.*yes.*→.*no/);
    await page.goto("/admin/organization/alert-handling");
    await expect(toggle).not.toBeChecked();
    const card = page.getByTestId("default-notification-rules");
    await card.getByRole("button", { name: "Edit sequences" }).click();
    const normal = card.getByTestId("editor-normal");
    await expect(normal).toBeVisible();
    await expect(card.locator("option[value=direct_message]")).toHaveCount(0);
    await normal.getByRole("button", { name: "Add action", exact: true }).click();
    await page.route("**/api/v1/organization", async (route) => {
      if (route.request().method() !== "PUT") return route.continue();
      const body: { notification_rules: { normal: unknown[] } } = route.request().postDataJSON();
      body.notification_rules.normal[1] = { kind: "direct_message" };
      await route.continue({ postData: JSON.stringify(body) });
    });
    await card.getByRole("button", { name: "Save", exact: true }).click();
    await expect(
      normal.getByTestId("rule-action").nth(1).getByTestId("rule-action-problems"),
    ).toHaveText("Default rules cannot include direct messages.");
    await card.getByRole("button", { name: "Cancel", exact: true }).click();
  } finally {
    await withAdmin(async (admin) => {
      const current = await admin.call<{ etag: string }>("GET", "/api/v1/organization");
      await admin.call("PUT", "/api/v1/organization", organizationInput(org), {
        "If-Match": current.etag,
      });
    });
  }
});

test("Alert handling has no Critical is Urgent, and saves the Instance labels without it", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/admin/organization/alert-handling");
  await expect(page.getByRole("heading", { name: "Alert handling", level: 1 })).toBeVisible();
  await expect(page.getByText("Critical is Urgent")).toHaveCount(0);
  await expect(page.getByRole("switch", { name: "Critical is Urgent" })).toHaveCount(0);
  await expect(page.getByRole("switch", { name: "Direct messages" })).toBeChecked();

  await page.getByRole("button", { name: "Add label" }).click();
  await page
    .getByRole("textbox", { name: /^Instance labels, entry \d+$/ })
    .last()
    .fill("zone");
  const request = page.waitForRequest(
    (r) => r.url().endsWith("/api/v1/organization") && r.method() === "PUT",
  );
  await save(page);
  const body: unknown = (await request).postDataJSON();
  expect(body).not.toHaveProperty("critical_is_urgent");
  expect(body).not.toHaveProperty("default_message_profile_id");
  expect(body).not.toHaveProperty("message_status_styles");
  expect(body).not.toHaveProperty("message_label_exclusions");
  expect(body).toMatchObject({ instance_labels: expect.arrayContaining(["zone"]) });
  await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
  expect(csp).toEqual([]);
});

/** The Organization's default Notification rules with a wait of the important rule in minutes. */
function rules(minutes: number) {
  return {
    normal: [{ kind: "mention" }],
    important: [
      { kind: "mention" },
      { kind: "wait", wait_seconds: minutes * 60 },
      { kind: "mention" },
    ],
  };
}

test("Alert handling shows the default Notification rules in words, and a change through the API shows there and in a profile that follows them", async ({
  page,
  browser,
}) => {
  test.setTimeout(120_000);
  const login = "nr-ivan";
  const admin = await adminApi();
  const me = await admin.call<{ user: { language?: Language } }>("GET", "/api/v1/me");
  const language = me.user.language ?? null;
  try {
    const userId = await ensureLocalUser(admin, login, "responder");
    await admin.setUserNotificationRules(userId, { state: "organization" });
    await admin.setNotificationRules(rules(5));
    await signInAdmin(page);
    await page.goto("/admin/organization/alert-handling");
    const card = page.getByTestId("default-notification-rules");
    await expect(card.getByRole("heading", { name: "Default notification rules" })).toBeVisible();
    await expect(card.getByTestId("default-rule-normal")).toHaveText(
      "Normal: a Mention in the Thread of the Root message.",
    );
    await expect(card.getByTestId("default-rule-important")).toHaveText(
      "Important: a Mention in the Thread and again after 5 minutes if you did not answer.",
    );
    await expect(card).toContainText("The rules every User follows until they choose others.");
    await expect(card.getByTestId("default-rules-note")).toHaveText(
      "Change them here or through the API (updateOrganization, field notification_rules), with the same checks; a User who follows the Organization's rules gets the change at once.",
    );
    await expect(card.getByRole("button", { name: "Edit sequences" })).toBeVisible();
    await expect(
      card.getByRole("link", { name: /^Learn more: Notification rules/ }),
    ).toHaveAttribute(
      "href",
      "https://muster-io.github.io/muster/latest/concepts/notification-rules/",
    );
    await shot(page, "organization-default-rules");

    // The wait of the important rule changes through the API: the page and a profile that follows it show it.
    await admin.setNotificationRules(rules(10));
    await page.reload();
    await expect(card.getByTestId("default-rule-important")).toHaveText(
      "Important: a Mention in the Thread and again after 10 minutes if you did not answer.",
    );
    const context = await browser.newContext();
    const ivan = await context.newPage();
    await signIn(ivan, login, TEAM_SPEC_PASSWORD);
    await ivan.goto("/profile");
    await expect(ivan.getByTestId("rule-important")).toHaveText(
      "Important: a Mention in the Thread and again after 10 minutes if you did not answer.",
    );
    await context.close();

    // Russian.
    await adminLanguage("ru");
    await page.goto("/admin/organization/alert-handling");
    await expect(
      card.getByRole("heading", { name: "Правила уведомлений по умолчанию" }),
    ).toBeVisible();
    await expect(card.getByTestId("default-rule-important")).toHaveText(
      "Важное: упоминание в треде и ещё раз через 10 минут, если вы не ответили.",
    );
    await expect(card).toContainText(
      "Правила, которым следует каждый пользователь, пока не выберет другие.",
    );
    await expect(card.getByRole("button", { name: "Редактировать цепочки" })).toBeVisible();
  } finally {
    await admin.setNotificationRules(rules(5));
    await adminLanguage(language);
    await admin.dispose();
  }
});

test("Severity levels lists the unmapped value P5 and maps it", async ({ page }) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  // An Alert with severity="P5", which the default mapping does not name.
  const integration = await fakeIntegration("org-sev");
  await fam("PUT", "/groups/osv", {
    receiver: "org-sev",
    route: "{}",
    labels: { alertname: "OrgSeverity" },
  });
  await fam("PUT", "/groups/osv/alerts/p5", {
    labels: { team: "org-sev", severity: "P5" },
  });
  await notify(integration, "osv", { reason: "first notification" });
  await signInAdmin(page);
  await page.goto("/admin/organization/severity-levels");

  // 3. The banner and the row "P5 · 1 · warning · No mapping — counts as warning" → "Map" → "info" → "Saved." → the
  // row shows info and the banner is gone.
  await expect(page.getByText(P5_BANNER, { exact: true })).toBeVisible();
  const values = page.getByRole("table", { name: "Values seen" });
  await expect(
    page.getByRole("heading", { name: "Values seen in the last 14 days" }),
  ).toBeVisible();
  const p5 = values.getByRole("row").filter({ hasText: "P5" });
  await expect(p5.getByRole("cell").nth(1)).toHaveText("1");
  await expect(p5.getByText("warning", { exact: true })).toBeVisible();
  await expect(p5.getByText("No mapping — counts as warning")).toBeVisible();
  await shot(page, "organization-severity-unmapped");
  await p5.getByRole("button", { name: "Map" }).click();
  const level = page.getByLabel("Level of P5");
  await expect(level).toBeFocused();
  await level.selectOption("info");
  await save(page);
  await expect(page.getByTestId("severity-levels-status")).toHaveText("Saved.");
  await expect(p5.getByText("info", { exact: true })).toBeVisible();
  await expect(p5.getByText("No mapping — counts as warning")).toHaveCount(0);
  await expect(page.getByText(P5_BANNER)).toHaveCount(0);

  // A value mapped twice is refused next to it.
  await page.getByRole("button", { name: "Add value" }).click();
  await page
    .getByRole("textbox", { name: /^Value \d+$/ })
    .last()
    .fill("P5");
  await expect(page.getByText("This value is already mapped.")).toHaveCount(1);
  await save(page);
  await expect(page.getByTestId("severity-levels-status")).toHaveText("");
  await page.reload();
  await expect(page.getByText("This value is already mapped.")).toHaveCount(0);
  expect(csp).toEqual([]);
});

interface FakePost {
  root_id: string;
  channel_id: string;
  props: { attachments?: { title_link?: string; actions?: { name: string }[] }[] };
}

/** The names of the buttons of the newest Root message of an Alert Group in a channel of the fake Mattermost server. */
async function rootActions(group: string, channel: string): Promise<string[]> {
  const res = await fetch("http://127.0.0.1:18065/_fake/posts");
  expect(res.ok).toBe(true);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the fake's own list of posts
  const posts = (await res.json()) as FakePost[];
  const roots = posts.filter(
    (p) =>
      p.root_id === "" &&
      p.channel_id === channel &&
      p.props.attachments?.[0]?.title_link?.includes(group),
  );
  return (roots.at(-1)?.props.attachments?.[0]?.actions ?? []).map((a) => a.name);
}

test("Alert handling lists the buttons of Root messages, which a Destination that follows shows", async ({
  page,
}) => {
  test.setTimeout(150_000);
  const csp = watchCsp(page);
  const all = [
    "Ack",
    "Resolve",
    "Snooze 1 h",
    "Snooze 4 h",
    "Snooze 24 h",
    "Until tomorrow 09:00",
    "Until Monday 09:00",
  ];
  const nobody = { everyone: "none", user_ids: [], groups: [] };
  const mentions = Object.fromEntries(
    [
      "new_alert_group",
      "new_alerts",
      "reopen",
      "ack_timeout",
      "snooze_ended",
      "rise_to_urgent",
    ].map((k) => [k, nobody]),
  );
  const language = await withAdmin(async (admin) => {
    const me = await admin.call<{ user: { language?: Language } }>("GET", "/api/v1/me");
    return me.user.language ?? null;
  });
  // A Mattermost Destination that follows the Organization, on a Route with the Paging policy, and a firing Alert Group.
  const integration = await fakeIntegration("org-btn");
  const member = await fetch(
    "http://127.0.0.1:18065/_fake/channels/ch-alerts-prod/members/musterdevbotuserfake000000",
    { method: "PUT" },
  );
  expect(member.ok, `the bot's membership: ${member.status}`).toBe(true);
  const group = await withAdmin(async (admin) => {
    await admin.call("POST", "/api/v1/connections", {
      type: "mattermost",
      name: "org-btn-mm",
      server_url: "http://127.0.0.1:18065",
      bot_token: "mm-dev-token",
      proxy: { enabled: false },
      limiter: { limit: 50, per_seconds: 1 },
    });
    const connections = await admin.call<{ items: { id: string; name: string }[] }>(
      "GET",
      "/api/v1/connections?limit=500",
    );
    const created = await admin.call<{ destination: { id: string } }>(
      "POST",
      "/api/v1/destinations",
      {
        type: "mattermost",
        name: "org-btn",
        connection_id: connections.items.find((c) => c.name === "org-btn-mm")?.id,
        team_id: "team-dev",
        channel_id: "ch-alerts-prod",
        mentions,
        limiter: { limit: 50, per_seconds: 1 },
      },
    );
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name: "org-btn",
      matchers: [{ label: "team", op: "=", value: "org-btn" }],
      group_key: ["alertname", "cluster"],
      destination_ids: [created.destination.id],
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
    await fam("PUT", "/groups/obt", {
      receiver: "org-btn",
      route: "{}",
      labels: { alertname: "OrgButtons" },
    });
    await fam("PUT", "/groups/obt/alerts/b1", { labels: { team: "org-btn", cluster: "b1" } });
    await notify(integration, "obt", { reason: "first notification" });
    const found = await admin.call<{ items: { alert_group?: { id: string } }[] }>(
      "GET",
      `/api/v1/integrations/${integration}/alerts`,
    );
    return found.items[0]?.alert_group?.id ?? "";
  });
  expect(group).not.toBe("");
  try {
    await expect.poll(() => rootActions(group, "ch-alerts-prod"), { timeout: 30_000 }).toEqual(all);

    // 4. Alert handling → "Buttons of Root messages" → "All buttons" → "Only the buttons I tick" → untick Resolve → Save.
    await signInAdmin(page);
    await page.goto("/admin/organization/alert-handling");
    await expect(page.getByText("Buttons of Root messages", { exact: true })).toBeVisible();
    await expect(page.getByTestId("button-set-source")).toHaveAttribute("data-value", "all");
    await expect(page.getByLabel("All buttons")).toBeChecked();
    await expect(page.getByText("What a Root message shows")).toBeVisible();
    const firing = page.getByTestId("button-set-preview-firing").getByRole("listitem");
    await expect(firing).toHaveText(all);
    await page.getByLabel("Only the buttons I tick").check();
    await page.getByTestId("button-set-item-resolve").uncheck();
    const without = all.filter((name) => name !== "Resolve");
    await expect(firing).toHaveText(without);
    await expect(
      page.getByTestId("button-set-preview-acknowledged").getByRole("listitem"),
    ).toHaveText(["Unack", ...without.slice(1)]);
    await shot(page, "organization-alert-handling-buttons");
    await save(page);
    await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
    const stored = await withAdmin((admin) =>
      admin.call<{ buttons: unknown }>("GET", "/api/v1/organization"),
    );
    expect(stored.buttons).toEqual({
      all: false,
      items: [
        { button: "acknowledge" },
        { button: "snooze", snooze_seconds: 3600 },
        { button: "snooze", snooze_seconds: 14400 },
        { button: "snooze", snooze_seconds: 86400 },
        { button: "snooze_preset", preset: "tomorrow" },
        { button: "snooze_preset", preset: "week_start" },
      ],
    });
    // The Root message of the Destination that follows loses Resolve within seconds.
    await expect
      .poll(() => rootActions(group, "ch-alerts-prod"), { timeout: 30_000 })
      .toEqual(without);

    // 5. The Audit log names the field.
    await page.goto("/admin/audit-log?action=organization.updated");
    const newest = page.getByRole("table", { name: "Audit log" }).getByRole("row").nth(1);
    await expect(newest).toContainText("organization.updated");
    await expect(newest.getByTestId("audit-diff")).toContainText("Buttons:");

    // 6. In Russian the section reads «Кнопки корневых сообщений» with «Только отмеченные».
    await adminLanguage("ru");
    await page.goto("/admin/organization/alert-handling");
    await expect(page.getByText("Кнопки корневых сообщений", { exact: true })).toBeVisible();
    await expect(page.getByLabel("Только отмеченные")).toBeChecked();
    await expect(page.getByText("Так выглядит корневое сообщение")).toBeVisible();
    await expect(page.getByTestId("button-set-preview-firing").getByRole("listitem")).toHaveText([
      "Подтвердить",
      "Отложить на 1 ч",
      "Отложить на 4 ч",
      "Отложить на 24 ч",
      "До завтра 09:00",
      "До понедельника 09:00",
    ]);
    await adminLanguage(language);

    // Back to "All buttons": the Root message shows every button again.
    await page.goto("/admin/organization/alert-handling");
    await page.getByLabel("All buttons").check();
    await save(page);
    await expect(page.getByTestId("alert-handling-status")).toHaveText("Saved.");
    await expect.poll(() => rootActions(group, "ch-alerts-prod"), { timeout: 30_000 }).toEqual(all);
    expect(csp).toEqual([]);
  } finally {
    await adminLanguage(language);
    await withAdmin(async (admin) => {
      await removeRoute(admin, "org-btn");
      await removeNamed(admin, "/api/v1/destinations", "org-btn", "?limit=500");
      await removeNamed(admin, "/api/v1/connections", "org-btn-mm", "?limit=500");
      await removeIntegration(admin, "org-btn");
    });
  }
});

test("Outbound addresses saves a denied network and refuses an entry that is not one", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/admin/organization/outbound");

  // 4. "Always blocked" → 10.20.0.0/16 denied → "Saved." → removed → "Saved."; "not a network" is refused next to it.
  // 127.0.0.0/8 is never touched: the fake servers listen on loopback.
  const blocked = page.getByRole("region", { name: "Always blocked" });
  for (const rule of [/link-local/i, /cloud metadata/i, /unspecified/i, /multicast/i]) {
    await expect(blocked).toContainText(rule);
  }
  await expect(page.getByText("A denied entry always wins.")).toBeVisible();
  await expect(
    page.getByRole("radio", { name: "Standard — private addresses allowed, loopback blocked" }),
  ).toBeChecked();
  await expect(
    page.getByRole("radio", { name: "Strict — only public addresses and the allowed entries" }),
  ).toBeVisible();

  await page.getByRole("button", { name: "Add denied entry" }).click();
  const denied = page.getByRole("textbox", { name: /^Denied, entry \d+$/ }).last();
  await expect(denied).toBeFocused();
  await denied.fill("10.20.0.0/16");
  await save(page);
  await expect(page.getByTestId("outbound-status")).toHaveText("Saved.");
  const saved = await withAdmin((admin) =>
    admin.call<OutboundPolicy>("GET", "/api/v1/organization/outbound-policy"),
  );
  expect(saved.denied).toContain("10.20.0.0/16");
  await shot(page, "organization-outbound");

  const deniedName = await denied.getAttribute("aria-label");
  await page.getByRole("button", { name: `Remove ${deniedName ?? ""}`, exact: true }).click();
  await save(page);
  await expect(page.getByTestId("outbound-status")).toHaveText("Saved.");
  const removed = await withAdmin((admin) =>
    admin.call<OutboundPolicy>("GET", "/api/v1/organization/outbound-policy"),
  );
  expect(removed.denied).not.toContain("10.20.0.0/16");

  await page.getByRole("button", { name: "Add allowed entry" }).click();
  const allowed = page.getByRole("textbox", { name: /^Allowed, entry \d+$/ }).last();
  await allowed.fill("not a network");
  await save(page);
  await expect(allowed).toHaveAttribute("aria-invalid", "true");
  await expect(allowed).toHaveAccessibleDescription("This value has the wrong format.");
  await expect(page.getByText("This value has the wrong format.")).toHaveCount(1);
  await shot(page, "organization-outbound-refused");
  const allowedName = await allowed.getAttribute("aria-label");
  await page.getByRole("button", { name: `Remove ${allowedName ?? ""}`, exact: true }).click();
  expect(csp).toEqual([]);
});

test("Keyring follows the activation of a key without a reload", async ({ page }) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  await signInAdmin(page);
  await nav(page, "Organization").click();
  await sub(page, "Keyring").click();
  await expect(page).toHaveURL(/\/admin\/organization\/keyring$/);

  // 5. Two keys: one active and held by the one replica, the other not active yet and not removable.
  const keyring = await withAdmin((admin) =>
    admin.call<{ keys: KeyringKey[] }>("GET", "/api/v1/organization/keyring"),
  );
  expect(keyring.keys).toHaveLength(2);
  const first = keyring.keys.find((k) => k.active);
  const other = keyring.keys.find((k) => !k.active);
  if (first === undefined || other === undefined) {
    throw new Error(`no active and inactive key: ${JSON.stringify(keyring)}`);
  }
  expect(first.held_by).toHaveLength(1);
  const table = page.getByRole("table", { name: "Keys" });
  const row = (id: string) => table.getByRole("row").filter({ hasText: id });
  await expect(table.getByTestId("keyring-key")).toHaveCount(2);
  await expect(row(first.id).getByTestId("keyring-key-state")).toHaveText("Active");
  await expect(row(first.id)).toContainText(`Held by ${first.held_by.join(", ")}`);
  await expect(row(other.id).getByTestId("keyring-key-state")).toHaveText("Not active yet");
  await expect(table).not.toContainText("can be removed");
  await expect(
    page.getByText("muster secrets rotate-key --activate <id> --actor <your name>"),
  ).toBeVisible();
  await shot(page, "organization-keyring");

  // The activation through the CLI, with the environment of the server.
  const run = spawnSync(
    resolve(process.env.MUSTER_E2E_BINARY ?? "../bin/muster"),
    ["dev", "secrets", "rotate-key", "--activate", other.id, "--actor", "ops"],
    {
      env: {
        ...process.env,
        MUSTER_DATABASE_URL: process.env.MUSTER_E2E_WEB_DATABASE_URL,
        MUSTER_SECRET_KEYS: process.env.MUSTER_E2E_SECRET_KEYS,
      },
      encoding: "utf8",
      timeout: 60_000,
    },
  );
  expect(run.status, run.stderr).toBe(0);
  expect(run.stderr).toContain(`key ${other.id} is active`);

  // Without a reload: the other key is active, and the first one is still needed until the open Root messages are
  // edited, then removable.
  await expect(row(other.id).getByTestId("keyring-key-state")).toHaveText("Active", {
    timeout: 30_000,
  });
  // The removable key's sentence is matched on its own element, apart from its "How to fix" link, which
  // keyring-status.test.tsx checks.
  const state = row(first.id).getByTestId("keyring-key-state");
  await expect(
    state
      .getByText("Still needed", { exact: true })
      .or(
        state.getByText(
          `Key ${first.id} is no longer used and can be removed from MUSTER_SECRET_KEYS.`,
          { exact: true },
        ),
      ),
  ).toBeVisible();
  await shot(page, "organization-keyring-activated");
  expect(csp).toEqual([]);
});

test("Security saves the token grace and shows a save over a newer version", async ({
  browser,
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/admin/organization/security");

  // 6. "Token grace for OIDC users without an offline token" 3 days → "Saved."; a save made meanwhile elsewhere → the
  // conflict.
  const grace = page.getByLabel("Token grace for OIDC users without an offline token");
  await expect(grace).toHaveValue("7");
  await expect(page.getByRole("radio", { name: "Nobody" })).toBeChecked();
  await grace.fill("3");
  await save(page);
  await expect(page.getByTestId("security-status")).toHaveText("Saved.");
  const org = await withAdmin((admin) =>
    admin.call<{ oidc_token_grace_seconds: number }>("GET", "/api/v1/organization"),
  );
  expect(org.oidc_token_grace_seconds).toBe(3 * 86_400);
  await shot(page, "organization-security");

  const context = await browser.newContext();
  try {
    const second = await context.newPage();
    await signInAdmin(second);
    await second.goto("/admin/organization/security");
    const otherGrace = second.getByLabel("Token grace for OIDC users without an offline token");
    await expect(otherGrace).toHaveValue("3");
    await otherGrace.fill("5");
    await save(second);
    await expect(second.getByTestId("security-status")).toHaveText("Saved.");
  } finally {
    await context.close();
  }
  await grace.fill("4");
  await save(page);
  await expect(page.getByText(STALE)).toBeVisible();
  await page.getByRole("button", { name: "Reload", exact: true }).click();
  await expect(grace).toHaveValue("5");
  await expect(page.getByText(STALE)).toHaveCount(0);
  expect(csp).toEqual([]);
});

test("a Responder sees the three reader pages under Organization", async ({ page }) => {
  const csp = watchCsp(page);
  await withAdmin(async (admin) => {
    const { token } = await admin.createUser("org-rita", "responder");
    await admin.call("POST", "/api/v1/password-setups", { token, password: "org-rita-password-1" });
  });
  await signIn(page, "org-rita", "org-rita-password-1");

  // 7. Organization leads to Lookup tables. General refuses.
  await expect(nav(page, "Organization")).toBeVisible();
  await nav(page, "Organization").click();
  await expect(page).toHaveURL(/\/admin\/organization\/lookup-tables$/);
  await expect(subNav(page).getByRole("link")).toHaveText([
    "Lookup tables",
    "Link rules",
    "Message profiles",
  ]);
  await page.goto("/admin/organization");
  await expect(page).toHaveURL(/\/admin\/organization\/lookup-tables$/);
  await page.goto("/admin/organization/general");
  await expect(page.getByText(NO_PERMISSION)).toBeVisible();
  await expect(subNav(page).getByRole("link")).toHaveText([
    "Lookup tables",
    "Link rules",
    "Message profiles",
  ]);
  // Alert handling, with the default Notification rules and their editor, is not theirs either.
  await page.goto("/admin/organization/alert-handling");
  await expect(page.getByText(NO_PERMISSION)).toBeVisible();
  await expect(page.getByTestId("default-notification-rules")).toHaveCount(0);
  expect(csp).toEqual([]);
});
