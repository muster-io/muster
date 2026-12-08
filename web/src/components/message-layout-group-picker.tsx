// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Alert Group that the preview of the message layout editor renders (C-38.FR-11, AC-7): the Route's most recent
// Alert Groups, open ones first, then resolved ones, each newest first, at most `message.layout_preview_groups` (20),
// each with its number, title, status and number of Alerts. They come from two calls of listAlertGroups filtered by
// the Route: the open statuses, then `resolved` with `from` at `retention.alert_details` counted back from now, so
// that a summary row whose Alerts retention removed is never offered; one the server says lost its details since is
// left out. "Find by number" looks up an Alert Group of any Route by its number within the same bound, which the
// preview then renders as if this Route had taken it, keeping its own number and title in the picker; a number whose
// details are removed says "No Alert Group with this number keeps its details" and leaves the preview as it was. A
// Route with no Alert Group to offer renders the built-in example, marked "Example", until one is found by number; a
// list that cannot be read says why under the picker and offers no example in its place.
// The first one offered is shown by default.

import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useCallback, useId, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { listAlertGroups } from "../api/gen/endpoints/alert-groups/alert-groups";
import { useGetOrganization } from "../api/gen/endpoints/organization/organization";
import type { AlertGroup, AlertGroupStatus } from "../api/gen/model";
import { problemText } from "../lib/api";
import { statusLabel } from "./alert-group-header";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

/** `message.layout_preview_groups`: how many Alert Groups the picker offers. */
export const PREVIEW_GROUPS = 20;

const OPEN: AlertGroupStatus[] = ["firing", "acknowledged", "snoozed"];
const ALL: AlertGroupStatus[] = [...OPEN, "resolved"];
const DAY_MS = 24 * 60 * 60 * 1000;

/** The value of the select that stands for the built-in example. */
const EXAMPLE = "example";

/** What the preview renders: an Alert Group by its id, or the built-in example. */
export type PreviewSource = { kind: "example" } | { kind: "alert_group"; id: string };

/** The start of the details retention keeps: `retention.alert_details` counted back from now, in RFC 3339. */
export function detailsFrom(days: number, now: number): string {
  return new Date(now - days * DAY_MS).toISOString();
}

/** Whether an Alert Group still keeps its details: open, or resolved at or after the bound, and not marked removed. */
export function keepsDetails(group: AlertGroup, from: string | undefined): boolean {
  if (group.details_removed === true) {
    return false;
  }
  if (group.status !== "resolved" || from === undefined) {
    return true;
  }
  const resolved = group.resolved_at ?? null;
  return resolved === null || Date.parse(resolved) >= Date.parse(from);
}

/**
 * The Alert Groups offered: the open ones, then the resolved ones, each in the order listed (newest first), without
 * those whose details are gone, at most PREVIEW_GROUPS.
 */
export function offeredGroups(
  open: readonly AlertGroup[],
  resolved: readonly AlertGroup[],
  from: string | undefined,
  gone: ReadonlySet<string> = new Set(),
): AlertGroup[] {
  const seen = new Set<string>();
  return [...open, ...resolved]
    .filter((g) => {
      if (seen.has(g.id) || gone.has(g.id) || !keepsDetails(g, from)) {
        return false;
      }
      seen.add(g.id);
      return true;
    })
    .slice(0, PREVIEW_GROUPS);
}

/** The number typed in "Find by number", "#1287" or "1287"; NaN when it is not a whole number above zero. */
export function numberOf(text: string): number {
  const match = /^#?\s*(\d+)$/.exec(text.trim());
  const n = match === null ? Number.NaN : Number(match[1]);
  return Number.isSafeInteger(n) && n > 0 ? n : Number.NaN;
}

/** An Alert Group as the picker offers it: "#1287 KubernetesContainerOOMKilled · Firing · 3 Alerts". */
export function offerText(t: TFunction, g: AlertGroup): string {
  return t("routes.messageLayout.preview.offer", {
    number: g.number,
    title: g.title,
    status: statusLabel(t, g.status),
    count: g.firing_alert_count + g.resolved_alert_count,
  });
}

/** Where "Find by number" stands. */
type FindState =
  | { state: "idle" }
  | { state: "pending" }
  | { state: "gone" }
  | { state: "error"; error: unknown };

/** The picker's state, which the preview reads its source from. */
export interface GroupPicker {
  /** The Alert Groups offered, then the one found by number when it is not among them. */
  options: AlertGroup[];
  /** Whether the Route has no Alert Group to offer, so that the example is offered. */
  exampleOffered: boolean;
  /** What the preview renders; null while the lists are read, and when they failed with nothing to offer. */
  source: PreviewSource | null;
  /** Why a list of the offer, or the retention that bounds it, could not be read; null when they could. */
  error: unknown;
  select: (source: PreviewSource) => void;
  find: (number: number) => void;
  /** Whether "Find by number" may look up: the retention that bounds it has been read, or could not be. */
  canFind: boolean;
  findState: FindState;
  /** The server refused an Alert Group as past retention: it is offered no more. */
  markGone: (id: string) => void;
}

/** The state of the Alert Group picker of the Route's preview. */
export function useGroupPicker(routeId: string): GroupPicker {
  const queryClient = useQueryClient();
  const organization = useGetOrganization();
  const days = organization.data?.retention.alert_details_days;
  // The bound is taken once, when the retention is first read, so that the lists keep their query keys. It follows the
  // browser's clock, not the business clock of the server, so it only narrows the call: the server's `details_removed`
  // is the authority on whether an Alert Group keeps its details, and one it marks is never offered.
  const [now] = useState(() => Date.now());
  const from = days === undefined ? undefined : detailsFrom(days, now);
  const open = useQuery({
    queryKey: ["layout-preview-groups", routeId, "open"],
    queryFn: ({ signal }) =>
      listAlertGroups(
        { route: [routeId], status: OPEN, sort: "-started_at", limit: PREVIEW_GROUPS },
        { signal },
      ),
    staleTime: 30_000,
  });
  const resolved = useQuery({
    queryKey: ["layout-preview-groups", routeId, "resolved", from ?? null],
    queryFn: ({ signal }) =>
      listAlertGroups(
        {
          route: [routeId],
          status: ["resolved"],
          from,
          sort: "-started_at",
          limit: PREVIEW_GROUPS,
        },
        { signal },
      ),
    enabled: from !== undefined,
    staleTime: 30_000,
  });
  const [gone, setGone] = useState<ReadonlySet<string>>(() => new Set());
  const [found, setFound] = useState<AlertGroup | null>(null);
  const [chosen, setChosen] = useState<PreviewSource | null>(null);
  const [findState, setFindState] = useState<FindState>({ state: "idle" });

  const offered = useMemo(
    () => offeredGroups(open.data?.items ?? [], resolved.data?.items ?? [], from, gone),
    [open.data, resolved.data, from, gone],
  );
  const options = useMemo(
    () =>
      found !== null && !gone.has(found.id) && !offered.some((g) => g.id === found.id)
        ? [...offered, found]
        : offered,
    [offered, found, gone],
  );
  // Without the retention the resolved ones cannot be bounded: that read failing fails the offer as a list would.
  const settled =
    (open.isSuccess || open.isError) &&
    (resolved.isSuccess || resolved.isError || organization.isError);
  const error = open.error ?? resolved.error ?? organization.error ?? null;
  // The example stands in only for a Route that has no Alert Group, never for a list that could not be read.
  const exampleOffered = open.isSuccess && resolved.isSuccess && offered.length === 0;
  let source: PreviewSource | null = null;
  if (settled) {
    const kept =
      chosen !== null &&
      (chosen.kind === "example" ? exampleOffered : options.some((g) => g.id === chosen.id));
    const first = options[0];
    if (kept) {
      source = chosen;
    } else if (first !== undefined) {
      source = { kind: "alert_group", id: first.id };
    } else if (exampleOffered) {
      source = { kind: "example" };
    }
  }
  // A choice made while "Find by number" waits wins over its answer.
  const choices = useRef(0);

  const select = useCallback((next: PreviewSource) => {
    choices.current += 1;
    setChosen(next);
    setFindState({ state: "idle" });
  }, []);
  const markGone = useCallback(
    (id: string) => {
      setGone((prev) => (prev.has(id) ? prev : new Set([...prev, id])));
      if (found?.id === id) {
        setFound(null);
        setFindState({ state: "gone" });
      }
    },
    [found],
  );
  const find = (number: number) => {
    const asked = choices.current;
    setFindState({ state: "pending" });
    queryClient
      .fetchQuery({
        queryKey: ["layout-preview-find", number, from ?? null],
        // The number of any Route, whatever its status; the server finds it whatever its age, so the bound is kept here.
        queryFn: ({ signal }) =>
          listAlertGroups({ number, status: ALL, from, limit: 1 }, { signal }),
        staleTime: 0,
      })
      .then((list) => {
        if (choices.current !== asked) {
          return;
        }
        const group = list.items.find((g) => g.number === number);
        if (group === undefined || gone.has(group.id) || !keepsDetails(group, from)) {
          setFindState({ state: "gone" });
          return;
        }
        if (!offered.some((g) => g.id === group.id)) {
          setFound(group);
        }
        setChosen({ kind: "alert_group", id: group.id });
        setFindState({ state: "idle" });
      })
      .catch((err: unknown) => {
        if (choices.current === asked) {
          setFindState({ state: "error", error: err });
        }
      });
  };
  // A number is looked up within the bound of the retention, once it is read (or could not be).
  const canFind = organization.isSuccess || organization.isError;
  return {
    options,
    exampleOffered,
    source,
    error,
    select,
    find,
    canFind,
    findState,
    markGone,
  };
}

/** The select of the Alert Group shown and "Find by number". */
export function MessageLayoutGroupPicker({
  id,
  labelledBy,
  picker,
}: {
  id: string;
  /** The id of the heading that names the select, "Preview on real Alert Groups". */
  labelledBy: string;
  picker: GroupPicker;
}) {
  const { t } = useTranslation();
  const [typed, setTyped] = useState("");
  const numberId = useId();
  const messageId = `${id}-find-message`;
  const number = numberOf(typed);
  const { source, findState } = picker;
  const failed = picker.error === null ? null : problemText(t, picker.error);
  const errorId = `${id}-error`;
  const value = source === null ? "" : source.kind === "example" ? EXAMPLE : source.id;
  const message =
    findState.state === "gone"
      ? t("routes.messageLayout.preview.notKept")
      : findState.state === "error"
        ? problemText(t, findState.error)
        : null;
  return (
    <div className="flex min-w-0 flex-col gap-3" data-testid="layout-group-picker">
      <NativeSelect
        id={id}
        className="w-full min-w-0"
        aria-labelledby={labelledBy}
        aria-describedby={failed === null ? undefined : errorId}
        value={value}
        disabled={source === null}
        data-testid="layout-group-select"
        onChange={(e) => {
          const v = e.target.value;
          picker.select(v === EXAMPLE ? { kind: "example" } : { kind: "alert_group", id: v });
        }}
      >
        {source === null && failed === null && (
          <NativeSelectOption value="">{t("common.loading")}</NativeSelectOption>
        )}
        {source !== null && picker.exampleOffered && (
          <NativeSelectOption value={EXAMPLE}>
            {t("routes.messageLayout.preview.example")}
          </NativeSelectOption>
        )}
        {picker.options.map((g) => (
          <NativeSelectOption key={g.id} value={g.id}>
            {offerText(t, g)}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {failed !== null && (
        <p
          id={errorId}
          className="text-sm text-destructive wrap-anywhere"
          data-testid="layout-group-error"
        >
          {failed}
        </p>
      )}
      <form
        className="flex min-w-0 flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (!Number.isNaN(number) && picker.canFind && findState.state !== "pending") {
            picker.find(number);
          }
        }}
      >
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label htmlFor={numberId}>{t("routes.messageLayout.preview.number")}</Label>
          <Input
            id={numberId}
            className="w-32"
            inputMode="numeric"
            autoComplete="off"
            value={typed}
            aria-describedby={message === null ? undefined : messageId}
            data-testid="layout-find-number"
            onChange={(e) => setTyped(e.target.value)}
          />
        </div>
        <Button
          type="submit"
          variant="outline"
          disabled={Number.isNaN(number) || !picker.canFind || findState.state === "pending"}
          data-testid="layout-find"
        >
          {t("routes.messageLayout.preview.findByNumber")}
        </Button>
      </form>
      <p
        id={messageId}
        role="status"
        aria-live="polite"
        className={message === null ? "sr-only" : "text-sm text-destructive wrap-anywhere"}
        data-testid="layout-find-message"
      >
        {message ?? ""}
      </p>
    </div>
  );
}
