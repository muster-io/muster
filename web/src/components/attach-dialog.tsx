// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The dialog "Attach #{N} to the main Alert Group" (C-37.FR-1, FR-12, FR-13): for one Alert Group from its page or its
// list row, and for the selected rows of the list. The search "Number or title" offers only open Alert Groups that may
// be a main one: open, below the limit, not attached (`attached=none`) and outside the selection. A number typed alone,
// "1287" or "#1287", is looked up as that number among the open ones; other text searches titles and summaries; an
// empty field lists the newest open ones. Once one is chosen, the dialog says what changes before "Attach": the status
// it takes with its Owner or Snooze end, its running Escalation chains that stop, its ack timeout and Reminders, and
// "#{N} is critical and #{M} is not: its Escalation chains for critical stop." for each critical one attached to a main
// one that is not. A refusal shows at the field and the dialog stays open. A phone shows it as a full-screen sheet.
// Titles come from alerts: text only.

import { hashKey, useInfiniteQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { TriangleAlertIcon } from "lucide-react";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getListAlertGroupsQueryKey,
  listAlertGroups,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import type { AlertGroup, AlertGroupStatus, ListAlertGroupsParams } from "../api/gen/model";
import { problemText } from "../lib/api";
import { ATTACH_MAX, SHEET } from "../lib/commands";
import { onHint } from "../lib/live";
import { useTimeFormat } from "../lib/time";
import { StatusBadge, statusLabel } from "./alert-group-header";
import { PageLearnMore } from "./docs-link";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "./ui/dialog";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { cn } from "./ui/utils";

/** How many Alert Groups the search offers at once. */
const CANDIDATES = 10;

/** How long the search waits for typing to pause. */
const SEARCH_DELAY_MS = 300;

/** The open statuses, which a search by number names itself: a number alone ignores the default status. */
const OPEN: AlertGroupStatus[] = ["firing", "acknowledged", "snoozed"];

/**
 * The request of the search for a text: a number alone, "1287" or "#1287", as that number among the open Alert Groups,
 * other text as a search of titles and summaries, nothing as the newest open ones; always without the attached ones.
 * Undefined for a number that names no Alert Group, such as 0.
 */
export function attachSearchParams(text: string): ListAlertGroupsParams | undefined {
  const typed = text.trim();
  const number = /^#?\s*(\d+)$/.exec(typed)?.[1];
  if (number !== undefined) {
    const n = Number(number);
    return n >= 1 && Number.isSafeInteger(n)
      ? { number: n, status: OPEN, attached: "none", limit: CANDIDATES }
      : undefined;
  }
  return typed === ""
    ? { attached: "none", limit: CANDIDATES }
    : { q: typed, attached: "none", limit: CANDIDATES };
}

/** The status a main Alert Group gives: "Acknowledged by Ivan", "Snoozed until …", "Snoozed with no end" or "Firing". */
function mainStatusText(t: TFunction, main: AlertGroup, dateTime: (iso: string) => string): string {
  if (main.status === "acknowledged" && main.owner !== undefined) {
    const { name, deactivated } = main.owner;
    return t("commands.attach.acknowledgedBy", {
      name: deactivated ? t("alertGroups.deactivated", { name }) : name,
    });
  }
  if (main.status === "snoozed") {
    return main.snooze_until
      ? t("alertGroups.snoozedUntil", { until: dateTime(main.snooze_until) })
      : t("alertGroups.snoozedNoEnd");
  }
  return statusLabel(t, main.status);
}

/** The names of the running Escalation chains of the Alert Groups, each once, in their order. */
function runningChains(groups: readonly AlertGroup[]): { count: number; names: string } {
  const runs = groups.flatMap((g) => g.escalation_chains.filter((c) => c.state === "running"));
  const names = [...new Set(runs.map((c) => c.chain?.name ?? c.chain_name))];
  return { count: runs.length, names: names.join(", ") };
}

/** What an Attach to the main Alert Group changes for the Alert Groups (C-37.FR-4, FR-12). */
function AttachPreview({
  groups,
  count,
  main,
}: {
  groups: readonly AlertGroup[];
  count: number;
  main: AlertGroup;
}) {
  const { t } = useTranslation();
  const { dateTime } = useTimeFormat();
  const one = count === 1 && groups.length === 1 ? groups[0] : undefined;
  const status = mainStatusText(t, main, dateTime);
  // The dispatcher visits the submitted ids in order. Keep sending every id for its own
  // outcome, but only preview the effects on the rows that can currently fit (C-37.FR-2).
  const eligible = groups
    .filter((g) => g.status !== "resolved" && !g.attached_to && !(g.attached_count > 0))
    .slice(0, ATTACH_MAX - (main.attached_count ?? 0));
  const chains = runningChains(eligible);
  const critical =
    main.severity_level === "critical"
      ? []
      : eligible.filter((g) => g.severity_level === "critical");
  return (
    <div className="flex min-w-0 flex-col gap-2" data-testid="attach-preview">
      <p className="text-sm font-medium">{t("commands.attach.changes")}</p>
      {eligible.length < count && (
        <p className="text-sm" data-testid="attach-preview-partial">
          {t("commands.attach.partial")}
        </p>
      )}
      {eligible.length > 0 && (
        <ul className="flex list-disc flex-col gap-1 pl-5 text-sm">
          <li className="wrap-anywhere" data-testid="attach-preview-status">
            {one === undefined
              ? t("commands.attach.statusBulk", {
                  count: eligible.length,
                  main: main.number,
                  status,
                })
              : t("commands.attach.status", { number: one.number, main: main.number, status })}
          </li>
          <li className="wrap-anywhere" data-testid="attach-preview-chains">
            {chains.count === 0
              ? one === undefined
                ? t("commands.attach.noChainsBulk")
                : t("commands.attach.noChains", { number: one.number })
              : one === undefined
                ? t("commands.attach.chainsStopBulk", { count: chains.count, names: chains.names })
                : t("commands.attach.chainsStop", { count: chains.count, names: chains.names })}
          </li>
          <li className="wrap-anywhere">
            {one === undefined ? t("commands.attach.timersBulk") : t("commands.attach.timers")}
          </li>
        </ul>
      )}
      {critical.map((g) => (
        <Alert key={g.id} role="note" data-testid="attach-critical-warning">
          <TriangleAlertIcon aria-hidden="true" className="text-amber-700 dark:text-warning" />
          <AlertDescription className="text-foreground wrap-anywhere">
            {t("commands.attach.critical", { number: g.number, main: main.number })}
          </AlertDescription>
        </Alert>
      ))}
    </div>
  );
}

/** A candidate main Alert Group: its number and title, with its status and Route. */
function Candidate({
  group,
  name,
  checked,
  onChoose,
}: {
  group: AlertGroup;
  name: string;
  checked: boolean;
  onChoose: () => void;
}) {
  const id = useId();
  return (
    <li
      className={cn(
        "flex min-w-0 items-start gap-2 rounded-md border px-2.5 py-2",
        checked && "border-primary bg-accent",
      )}
      data-testid="attach-candidate"
    >
      <input
        id={id}
        type="radio"
        name={name}
        className="mt-1 size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
        checked={checked}
        onChange={onChoose}
      />
      <Label htmlFor={id} className="flex min-w-0 flex-1 flex-col items-start gap-1 font-normal">
        <span className="min-w-0 font-medium wrap-anywhere">
          <span className="font-mono">#{group.number}</span> {group.title}
        </span>
        <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
          <StatusBadge status={group.status} />
          <span className="wrap-anywhere">{group.route.name}</span>
        </span>
      </Label>
    </li>
  );
}

/** The search, the choice and the preview, mounted only while the dialog is open: each opening starts afresh. */
function AttachForm({
  groups,
  ids,
  pending,
  error,
  refusal,
  onAttach,
}: {
  groups: readonly AlertGroup[];
  /** Every Alert Group being attached, also those whose rows are not at hand. */
  ids: ReadonlySet<string>;
  pending: boolean;
  error?: ReactNode;
  refusal?: Error | null;
  onAttach: (main: AlertGroup) => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  const [text, setText] = useState("");
  const [search, setSearch] = useState("");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const params = attachSearchParams(search);
  const queryKey = [...getListAlertGroupsQueryKey(params), "attach-search"];
  const query = useInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam, signal }) =>
      listAlertGroups({ ...params, cursor: pageParam }, { signal }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: params !== undefined,
    staleTime: 0,
  });
  const typing = text !== search;
  const candidates =
    typing || params === undefined || query.isError
      ? []
      : (query.data?.pages.flatMap((part) => part.items) ?? []).filter(
          (g) =>
            !ids.has(g.id) &&
            g.status !== "resolved" &&
            !g.attached_to &&
            (g.attached_count ?? 0) < ATTACH_MAX,
        );
  // A refresh can change the preview or make the chosen Alert Group ineligible.
  const chosen = candidates.find((g) => g.id === selectedId) ?? null;
  // The main list updates its rows in place. The dialog has its own paged search.
  const { data, refetch, isFetching } = query;
  // "1287" and "#1287" address the same request, even while it is in flight.
  const searchKey = hashKey(queryKey);
  const refreshAfterRead = useRef<string | null>(null);
  const enabled = params !== undefined;
  useEffect(() => {
    if (refreshAfterRead.current !== searchKey) {
      refreshAfterRead.current = null;
    }
    if (!enabled) {
      return undefined;
    }
    // A refetch during the first read shares the same request. Repeat once when that
    // read finishes, including when it returned no candidates.
    if (isFetching) {
      return onHint("alert-group", () => {
        refreshAfterRead.current = searchKey;
      });
    }
    if (refreshAfterRead.current === searchKey) {
      refreshAfterRead.current = null;
      void refetch();
    }
    // A Detach can make a previously absent candidate eligible. Coalesce hints for
    // other rows while refreshing a visible candidate immediately.
    let delayed: ReturnType<typeof setTimeout> | undefined;
    const refresh = () => {
      clearTimeout(delayed);
      delayed = undefined;
      void refetch();
    };
    const stop = onHint("alert-group", (changed) => {
      if (
        changed === null ||
        data?.pages.some((part) => part.items.some((g) => g.id === changed))
      ) {
        refresh();
      } else {
        delayed ??= setTimeout(refresh, SEARCH_DELAY_MS);
      }
    });
    return () => {
      clearTimeout(delayed);
      stop();
    };
  }, [enabled, data, isFetching, refetch, searchKey]);
  // A fast rejection can arrive before React renders the pending state.
  useEffect(() => {
    if (refusal) {
      void refetch();
    }
  }, [refusal, refetch]);
  const errorId = `${id}-error`;
  return (
    <form
      noValidate
      className="flex min-w-0 flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (chosen !== null && !pending) {
          onAttach(chosen);
        }
      }}
    >
      <div className="flex min-w-0 flex-col gap-1.5">
        <Label htmlFor={`${id}-search`}>{t("commands.attach.search")}</Label>
        <Input
          id={`${id}-search`}
          type="search"
          value={text}
          disabled={pending}
          autoComplete="off"
          aria-describedby={error === undefined ? undefined : errorId}
          aria-invalid={error === undefined ? undefined : true}
          onChange={(e) => {
            const next = e.target.value;
            setText(next);
            setSelectedId(null);
            clearTimeout(timer.current);
            timer.current = setTimeout(() => setSearch(next), SEARCH_DELAY_MS);
          }}
        />
        {error !== undefined && <div id={errorId}>{error}</div>}
      </div>
      <fieldset disabled={pending} className="flex min-w-0 flex-col gap-2">
        <legend className="mb-1.5 text-sm font-medium">{t("commands.attach.candidates")}</legend>
        {candidates.length === 0 ? (
          <p className="text-sm text-muted-foreground" role="status">
            {typing || (query.isPending && params !== undefined)
              ? t("common.loading")
              : query.isError
                ? problemText(t, query.error)
                : query.hasNextPage
                  ? null
                  : t("commands.attach.noCandidates")}
          </p>
        ) : (
          <ul className="flex max-h-64 min-w-0 flex-col gap-1.5 overflow-y-auto max-sm:max-h-none">
            {candidates.map((g) => (
              <Candidate
                key={g.id}
                group={g}
                name={`${id}-main`}
                checked={chosen?.id === g.id}
                onChoose={() => setSelectedId(g.id)}
              />
            ))}
          </ul>
        )}
        {!typing && params !== undefined && query.hasNextPage && (
          <Button
            type="button"
            variant="outline"
            disabled={query.isFetching}
            onClick={() => {
              void query.fetchNextPage();
            }}
          >
            {query.isFetchingNextPage ? t("common.loading") : t("table.loadMore")}
          </Button>
        )}
      </fieldset>
      {chosen !== null && <AttachPreview groups={groups} count={ids.size} main={chosen} />}
      <DialogFooter>
        <DialogClose render={<Button disabled={pending} variant="outline" type="button" />}>
          {t("common.cancel")}
        </DialogClose>
        <Button type="submit" disabled={chosen === null || pending} aria-busy={pending}>
          {t("commands.attach.submit")}
        </Button>
      </DialogFooter>
    </form>
  );
}

export interface AttachDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  /** The Alert Groups to attach: one from its page or list row, or the selected rows of the list. */
  groups: readonly AlertGroup[];
  /** The ids of every Alert Group to attach, when not all their rows are in groups: none of them is offered. */
  excluded?: readonly string[];
  pending: boolean;
  /** The refusal of the last attempt, shown at the search field. */
  error?: ReactNode;
  /** The mutation error, stable across renders of its translated message. */
  refusal?: Error | null;
  onAttach: (main: AlertGroup) => void;
}

export function AttachDialog({
  open,
  onOpenChange,
  title,
  groups,
  excluded = [],
  pending,
  error,
  refusal,
  onAttach,
}: AttachDialogProps) {
  const { t } = useTranslation();
  const ids = new Set([...groups.map((g) => g.id), ...excluded]);
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!pending) {
          onOpenChange(next);
        }
      }}
    >
      <DialogContent closeLabel={t("common.close")} className={SHEET} data-testid="attach-dialog">
        <DialogHeader>
          <DialogTitle className="pr-8 wrap-anywhere">{title}</DialogTitle>
          <DialogDescription>{t("commands.attach.description")}</DialogDescription>
          <PageLearnMore to="page.attach_detach" />
        </DialogHeader>
        {open && (
          <AttachForm
            groups={groups}
            ids={ids}
            pending={pending}
            error={error}
            refusal={refusal}
            onAttach={onAttach}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
