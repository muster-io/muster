// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";

import type { MessageProfileDraft } from "../api/gen/model";
import { operations, opsRoute } from "../test/fixtures/message-profiles";
import { initialFields, type PreviewFields, simulatedDraft } from "./message-preview";

const root: MessageProfileDraft = {
  channel: "bridge",
  document: operations.document,
  route_id: opsRoute.id,
  route_etag: opsRoute.etag,
  route_override: opsRoute.message_profile?.route_override,
};
const fields: PreviewFields = { ...initialFields, source: "mixed_statuses" };
const alert = {
  status: "firing",
  labels: { alertname: "Queue" },
  startsAt: "2026-09-01T18:10:00+02:00",
};
const payload = { status: "firing", groupKey: "ops", alerts: [alert] };

test.each(["single_alert", "mixed_statuses", "long_content", "unavailable_link"] as const)(
  "%s replaces the original sample without changing the draft or the send input",
  (source) => {
    const previous: MessageProfileDraft = {
      ...root,
      event: "reminder",
      timeline_entry_id: "TE000000000001",
      stored_snapshot_id: "SS000000000001",
      republication: true,
      alert_group_id: "AG000000000001",
    };
    const copy = structuredClone(previous);
    expect(
      simulatedDraft(previous, { ...fields, source, group: "unused", json: "{" }).request,
    ).toEqual({ ...root, source: { example: source }, simulation: {} });
    expect(previous).toEqual(copy);
  },
);

test("an Alert Group may be larger than a resized sample and independent of its presentation", () => {
  const input: PreviewFields = {
    ...fields,
    source: "alert_group",
    group: "AG000000000002",
    membership: "count",
    count: "1001",
    positions: "4,6",
    status: "resolved",
    start: "2026-09-01T20:15",
    end: "2026-09-01T21:00:10",
    event: "reminder",
  };
  expect(simulatedDraft(root, input).request).toEqual({
    ...root,
    source: { alert_group_id: input.group },
    simulation: {
      started_at: "2026-09-01T20:15:00Z",
      resolved_at: "2026-09-01T21:00:10Z",
      status: "resolved",
      event: "reminder",
      resolved_count: 1001,
    },
  });
  expect(simulatedDraft(root, { ...input, group: "" }).issue?.pointer).toBe(
    "/source/alert_group_id",
  );
  const changed = { ...input, status: "firing", membership: "positions", total: "6" } as const;
  expect(simulatedDraft(root, changed).request?.simulation).toEqual({
    started_at: "2026-09-01T20:15:00Z",
    status: "firing",
    event: "reminder",
    alert_count: 6,
    resolved_indices: [3, 5],
  });
  expect(
    simulatedDraft(root, { ...changed, positions: "" }).request?.simulation?.resolved_indices,
  ).toEqual([]);
});

function parse(json: string) {
  return simulatedDraft(root, { ...fields, source: "alertmanager", json });
}

function field(change: object) {
  return parse(JSON.stringify({ ...payload, alerts: [{ ...alert, ...change }] })).issue?.pointer;
}

test("pasted Alertmanager JSON reports the nested field, escapes its pointer and bounds bytes", () => {
  expect(parse("{").issue).toEqual({ pointer: "/source/alertmanager", reason: "json" });
  expect(parse("я".repeat(524289)).issue?.reason).toBe("size");
  expect(parse(JSON.stringify(payload)).request?.source).toEqual({ alertmanager: payload });
  expect(parse(JSON.stringify({ ...payload, alerts: [] })).issue?.pointer).toBe(
    "/source/alertmanager/alerts",
  );
  expect(field({ labels: { "a/b~": 4 } })).toBe("/source/alertmanager/alerts/0/labels/a~1b~0");
  expect(field({ startsAt: "2026-02-30T03:00:00Z" })).toBe(
    "/source/alertmanager/alerts/0/startsAt",
  );
  expect(field({ annotations: { summary: "x".repeat(1048300) } })).toBe("/source");
});

function pointer(change: Partial<PreviewFields>) {
  return simulatedDraft(root, { ...fields, ...change }).issue?.pointer;
}

test("count, positions and resolution errors point at the active control", () => {
  for (const total of ["0", "1.5", "1001"]) {
    expect(pointer({ total })).toBe("/simulation/alert_count");
  }
  expect(pointer({ total: "1000", membership: "count", count: "1000" })).toBeUndefined();
  expect(pointer({ membership: "count", count: "4" })).toBe("/simulation/resolved_count");
  for (const positions of ["0", "3, 3", "2, 4", "2,"]) {
    expect(pointer({ membership: "positions", positions })).toBe("/simulation/resolved_indices");
  }
  expect(pointer({ status: "resolved", start: "2026-01-02T03:00", end: "2026-01-01T00:00" })).toBe(
    "/simulation/resolved_at",
  );
});
