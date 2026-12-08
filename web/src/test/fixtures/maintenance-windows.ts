// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Maintenance windows for the web tests (C-34): complete reads of a window and of the maintenance of an object, and a
// stand-in for the API of windows and for the read of their object. The stand-in keeps the windows of one object,
// answers the list with its filters, the latest start first, opens a window whose start is at most 5 minutes before
// its now from that now, plans a later one and refuses an earlier one at /start, as the server does; it changes, closes
// and deletes windows as the server does by their state, answers the read of the object with its active windows and
// the Alert Groups they keep back, names its now in the Date header of every answer, refuses the next save as a test
// scripts it, and records every request.

import { vi } from "vitest";

import type {
  ActorRef,
  MaintenanceObjectType,
  MaintenanceWindow,
  MaintenanceWindowInput,
  MaintenanceWindowState,
  ObjectMaintenance,
  ProblemError,
} from "../../api/gen/model";
import { problem, reply } from "./schedules";
import { team } from "./teams";

/** The Admin who opens the windows of the tests. */
export const ADMIN_ACTOR: ActorRef = {
  kind: "user",
  id: "SR0000000000AD",
  name: "admin",
  login: "admin",
  deactivated: false,
};

/** The Team of the tests, payments. */
export const PAYMENTS = { type: "team", id: "TM0000000000PA", name: "payments" } as const;

export function maintenanceWindow(overrides: Partial<MaintenanceWindow> = {}): MaintenanceWindow {
  return {
    id: "MW0000000000AA",
    object: { ...PAYMENTS },
    start: "2026-12-09T09:30:00Z",
    end: "2026-12-09T10:30:00Z",
    reason: "deploy",
    urgent_passes: false,
    state: "active",
    created_by: ADMIN_ACTOR,
    created_at: "2026-12-09T09:30:00Z",
    closed_at: null,
    kept_back_count: 0,
    etag: '"1"',
    ...overrides,
  };
}

export function objectMaintenance(
  windows: MaintenanceWindow[] = [],
  keptBack = 0,
): ObjectMaintenance {
  return { windows, kept_back_count: keptBack };
}

/** A request the stand-in received. */
export interface MaintenanceRequest {
  method: string;
  url: string;
  body?: MaintenanceWindowInput;
  ifMatch: string | null;
}

export interface MaintenanceApi {
  /** The business clock's now of the stand-in. */
  now: Date;
  object: { type: MaintenanceObjectType; id: string; name: string };
  windows: MaintenanceWindow[];
  /** The Alert Groups the active windows keep back, which the read of the object counts. */
  keptBack: number;
  requests: MaintenanceRequest[];
  /** The next save (create, update, end or delete) answers this refusal instead. */
  refuse?: { status: number; code?: string; errors?: ProblemError[] };
}

export function newMaintenanceApi(
  now: Date,
  object: MaintenanceApi["object"] = { ...PAYMENTS },
): MaintenanceApi {
  return { now, object, windows: [], keptBack: 0, requests: [] };
}

/** How long before its now a start still opens a window now (`maintenance.limits`). */
const START_GRACE_MS = 5 * 60 * 1000;

/** An instant without its fraction, as the server answers it. */
function utc(at: number): string {
  return new Date(Math.floor(at / 1000) * 1000).toISOString().replace(".000Z", "Z");
}

function stateAt(w: MaintenanceWindow, now: Date): MaintenanceWindowState {
  if (w.closed_at !== null || Date.parse(w.end) <= now.getTime()) {
    return "ended";
  }
  return Date.parse(w.start) > now.getTime() ? "planned" : "active";
}

function current(api: MaintenanceApi): MaintenanceWindow[] {
  return api.windows.map((w) => ({ ...w, state: stateAt(w, api.now) }));
}

/** The read of the object, with the maintenance of its active windows. */
function objectRead(api: MaintenanceApi): unknown {
  const maintenance = objectMaintenance(
    current(api).filter((w) => w.state === "active"),
    api.keptBack,
  );
  if (api.object.type === "team") {
    return team({ id: api.object.id, name: api.object.name, slug: api.object.name, maintenance });
  }
  return { id: api.object.id, name: api.object.name, maintenance };
}

/** Answers the scripted refusal once, if there is one. */
function refusal(api: MaintenanceApi): Response | undefined {
  const scripted = api.refuse;
  if (scripted === undefined) {
    return undefined;
  }
  api.refuse = undefined;
  return reply(
    scripted.status,
    problem(scripted.status, {
      ...(scripted.code === undefined ? {} : { code: scripted.code }),
      ...(scripted.errors === undefined ? {} : { errors: scripted.errors }),
    }),
  );
}

const OBJECT_PATHS: Record<MaintenanceObjectType, string> = {
  integration: "/api/v1/integrations/",
  route: "/api/v1/routes/",
  team: "/api/v1/teams/",
};

function answer(api: MaintenanceApi, method: string, url: URL, request: MaintenanceRequest) {
  const path = url.pathname;
  if (path === `${OBJECT_PATHS[api.object.type]}${api.object.id}` && method === "GET") {
    return reply(200, objectRead(api));
  }
  if (path === "/api/v1/maintenance-windows" && method === "GET") {
    const params = url.searchParams;
    const items = current(api)
      .filter((w) => !params.has("state") || w.state === params.get("state"))
      .filter((w) => !params.has("object_type") || w.object.type === params.get("object_type"))
      .filter((w) => !params.has("object_id") || w.object.id === params.get("object_id"))
      .toSorted((a, b) => Date.parse(b.start) - Date.parse(a.start));
    return reply(200, { items, next_cursor: null });
  }
  if (path === "/api/v1/maintenance-windows" && method === "POST" && request.body !== undefined) {
    const refused = refusal(api);
    if (refused !== undefined) {
      return refused;
    }
    const body = request.body;
    const now = api.now.getTime();
    // `maintenance.limits`: a start at most 5 minutes before now opens the window now; an earlier one is refused.
    if (Date.parse(body.start) < now - START_GRACE_MS) {
      return reply(422, problem(422, { errors: [{ pointer: "/start", code: "out_of_range" }] }));
    }
    const start = Date.parse(body.start) <= now ? utc(now) : utc(Date.parse(body.start));
    const created = maintenanceWindow({
      id: `MW00000000000${api.windows.length + 1}`,
      object: { ...api.object },
      start,
      end: utc(Date.parse(body.end)),
      reason: body.reason ?? "",
      urgent_passes: body.urgent_passes ?? false,
      created_at: utc(now),
    });
    api.windows.push(created);
    return reply(201, { ...created, state: stateAt(created, api.now) });
  }
  const match = /^\/api\/v1\/maintenance-windows\/([^/]+)(\/end)?$/.exec(path);
  const index = api.windows.findIndex((w) => w.id === match?.[1]);
  const found = api.windows[index];
  if (match === null || found === undefined) {
    return reply(404, problem(404));
  }
  const state = stateAt(found, api.now);
  if (match[2] === "/end" && method === "POST") {
    const refused = refusal(api);
    if (refused !== undefined) {
      return refused;
    }
    if (state !== "active") {
      return reply(
        409,
        problem(409, {
          code: state === "planned" ? "maintenance_window_planned" : "maintenance_window_ended",
        }),
      );
    }
    const ended = { ...found, end: utc(api.now.getTime()), closed_at: utc(api.now.getTime()) };
    api.windows[index] = ended;
    api.keptBack = 0;
    return reply(200, { ...ended, state: "ended" });
  }
  if (method === "PUT" && request.body !== undefined) {
    if (request.ifMatch !== found.etag) {
      return reply(412, problem(412));
    }
    const refused = refusal(api);
    if (refused !== undefined) {
      return refused;
    }
    const changed: MaintenanceWindow = {
      ...found,
      start: utc(Date.parse(request.body.start)),
      end: utc(Date.parse(request.body.end)),
      reason: request.body.reason ?? found.reason,
      urgent_passes: request.body.urgent_passes ?? found.urgent_passes,
      etag: `"${Number(found.etag.replaceAll('"', "")) + 1}"`,
    };
    api.windows[index] = changed;
    return reply(200, { ...changed, state: stateAt(changed, api.now) });
  }
  if (method === "DELETE") {
    const refused = refusal(api);
    if (refused !== undefined) {
      return refused;
    }
    if (state !== "planned") {
      return reply(
        409,
        problem(409, {
          code: state === "active" ? "maintenance_window_active" : "maintenance_window_ended",
        }),
      );
    }
    api.windows.splice(index, 1);
    return new Response(null, { status: 204 });
  }
  return reply(405, problem(405));
}

/** Answers the requests of the SPA from the stand-in, the session's own read included. */
export function installMaintenanceApi(api: MaintenanceApi): void {
  vi.spyOn(window, "fetch").mockImplementation((input, init) => {
    const href = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
    const url = new URL(href, "http://localhost");
    const method = (init?.method ?? "GET").toUpperCase();
    const headers = new Headers(init?.headers);
    const body: MaintenanceWindowInput | undefined =
      typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    const request: MaintenanceRequest = {
      method,
      url: `${url.pathname}${url.search}`,
      ifMatch: headers.get("If-Match"),
      ...(body === undefined ? {} : { body }),
    };
    api.requests.push(request);
    const res = answer(api, method, url, request);
    // The server's clock, which an HTTP Date names to the whole second.
    res.headers.set("Date", api.now.toUTCString());
    return Promise.resolve(res);
  });
}

/** The accessible description aria-describedby gives an element: the texts of the elements it names, in its order. */
export function describedText(el: Element): string {
  return (el.getAttribute("aria-describedby") ?? "")
    .split(/\s+/)
    .filter((id) => id !== "")
    .map((id) => document.getElementById(id)?.textContent?.trim() ?? "")
    .join(" ");
}

/** The one element of several whose accessible description is the text, as a screen reader tells them apart. */
export function describedAs(elements: readonly Element[], description: string): HTMLElement {
  const found = elements.filter((el) => describedText(el) === description);
  if (found.length !== 1 || !(found[0] instanceof HTMLElement)) {
    throw new Error(
      `expected one element described as "${description}", found ${found.length}: ${elements.map(describedText).join(" | ")}`,
    );
  }
  return found[0];
}

/** The requests of a method to a path, such as POST /api/v1/maintenance-windows. */
export function requestsTo(
  api: MaintenanceApi,
  method: string,
  path: string,
): MaintenanceRequest[] {
  return api.requests.filter((r) => r.method === method && r.url.split("?")[0] === path);
}
