// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The form of the message layout editor (C-38.FR-2, FR-5, FR-9, FR-15, C-38 UI): the draft of the Route's layout with
// its blocks and fields, "Labels in the message" in place under Key labels, and "Up to {N} values" under Alert list,
// checked from 1 to 20 before a save. "Apply to the Route" saves the layout, and the labels when they changed, in one
// updateRoute with the Route's ETag in If-Match; a Route that follows Muster's default keeps following it until its
// layout changes. "Reset to default" sets `own_message_layout` false and shows Muster's default read back, keeping the
// labels and any unsaved change of them. On a Route with a Root message template, Text, Key labels and Alert list say
// that the template renders them, with a link to its editor and "Remove the template", which the next save sends with
// the layout. Leaving with unsaved changes asks first, through the router's blocker and the browser's beforeunload. A
// refused save (412), or a newer version read while the draft has changes, offers "Reload the Route", which drops the
// draft. Hiding the Alert list puts a number that cannot be saved back to the last one that can; a refusal of a hidden
// block shows above the blocks, naming the block. Without routes:write the same blocks are read-only. Beside the
// blocks, below them at phone width, "Preview on real Alert Groups" renders the draft before it is saved, with the
// Route's template unless the draft removes it, and "Send test message" sends it (message-layout-preview-pane.tsx).

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker } from "@tanstack/react-router";
import { useCallback, useEffect, useRef, useState } from "react";
import { Trans, useTranslation } from "react-i18next";

import {
  getGetRouteQueryKey,
  getGetRouteQueryOptions,
  getListRoutesQueryKey,
  updateRoute,
} from "../api/gen/endpoints/routes/routes";
import type { Route, RouteInput } from "../api/gen/model";
import { fieldErrorText, isApiError, isStale, problemText } from "../lib/api";
import {
  ALERTS_LISTED_MAX,
  ALERTS_LISTED_MIN,
  type LayoutDraft,
  addField,
  alertsListedOf,
  alertsListedProblem,
  draftOf,
  layoutOf,
  layoutPointerOf,
  removeField,
  sameLayout,
} from "../lib/message-layout";
import { useCan } from "./app-shell";
import { MessageLabelsEditor, type MessageLabelsValue, sameLabels } from "./message-labels-editor";
import { MessageLayoutBlocks, blockName } from "./message-layout-blocks";
import { MessageLayoutFields } from "./message-layout-fields";
import { MessageLayoutPreviewPane } from "./message-layout-preview-pane";
import { RouteProfileLink } from "./route-policy-message";
import { PREVIEW_QUERY_KEY } from "./template-preview";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "./ui/dialog";
import { Input } from "./ui/input";

const ID = "message-layout";

/** The id of the page's heading, "Message layout · Route {name}", which describes the layout's actions. */
export const PAGE_TITLE_ID = "message-layout-title";

/** The blocks whose content a save may refuse. */
const HIDABLE = ["fields", "labels", "alerts"] as const;

/** The id of the heading of the Root message template in the Route's editor, which "Open the template" scrolls to. */
const TEMPLATE_ANCHOR = "route-message-root_message-title";

/** The labels of a Route as "Labels in the message" holds them. */
function labelsOf(route: Route): MessageLabelsValue {
  return { own: route.own_message_labels, names: [...route.message_labels] };
}

/** The refusals of a save at the parts of the editor their pointers name. */
interface Issues {
  fields?: string;
  alertsListed?: string;
  labels?: string;
}

/**
 * The input of "Apply to the Route": the fields updateRoute requires as they were read, the layout when it changed, the
 * labels when they changed, and the policy without the Root message template when it goes. Removing the template is
 * not choosing a layout: a Route that follows Muster's default keeps following it unless its layout changed too.
 */
export function applyInput(
  base: Route,
  draft: LayoutDraft,
  labels: MessageLabelsValue,
  removeTemplate: boolean,
): RouteInput {
  const input: RouteInput = {
    name: base.name,
    matchers: base.matchers,
    group_key: base.group_key,
    policy: removeTemplate
      ? { ...base.policy, templates: { ...base.policy.templates, root_message: null } }
      : base.policy,
  };
  const layout = layoutOf(draft);
  if (!sameLayout(layout, base.message_layout)) {
    input.own_message_layout = true;
    input.message_layout = layout;
  }
  if (!sameLabels(labels, labelsOf(base))) {
    input.own_message_labels = labels.own;
    if (labels.own) {
      input.message_labels = [...labels.names];
    }
  }
  return input;
}

/** "Up to {N} values" of the Alert list, the number checked before a save. */
function AlertsListed({
  value,
  onChange,
  readOnly,
  serverError,
}: {
  value: string;
  onChange: (value: string) => void;
  readOnly: boolean;
  /** The code of a refusal of the number by the server. */
  serverError?: string;
}) {
  const { t } = useTranslation();
  const typed = alertsListedOf(value);
  // The plural form follows the number typed; a number not typed in full reads as several.
  const count = Number.isNaN(typed) ? ALERTS_LISTED_MAX : typed;
  if (readOnly) {
    return (
      <p className="text-sm" data-testid="layout-alerts-listed">
        {t("routes.messageLayout.alertsListedName", { count })}
      </p>
    );
  }
  const problem = alertsListedProblem(value);
  const message =
    problem !== null
      ? t("routes.messageLayout.alertsListedRange", {
          min: ALERTS_LISTED_MIN,
          max: ALERTS_LISTED_MAX,
        })
      : serverError === undefined
        ? null
        : fieldErrorText(t, serverError);
  const errorId = `${ID}-alerts-listed-error`;
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label
        className="flex flex-wrap items-center gap-2 text-sm"
        data-testid="layout-alerts-listed"
      >
        <Trans
          i18nKey="routes.messageLayout.alertsListed"
          count={count}
          components={{
            number: (
              <Input
                type="number"
                inputMode="numeric"
                min={ALERTS_LISTED_MIN}
                max={ALERTS_LISTED_MAX}
                step={1}
                className="w-20"
                value={value}
                aria-label={t("routes.messageLayout.alertsListedName", { count })}
                aria-invalid={message !== null}
                aria-describedby={message === null ? undefined : errorId}
                data-testid="layout-alerts-listed-input"
                onChange={(e) => onChange(e.target.value)}
              />
            ),
          }}
        />
      </label>
      {message !== null && (
        <p
          id={errorId}
          className="text-sm text-destructive"
          role="alert"
          data-testid="layout-alerts-listed-error"
        >
          {message}
        </p>
      )}
    </div>
  );
}

/** What the blocks of the Route's template show: the hint, the link to its editor and "Remove the template". */
function TemplateNote({
  routeId,
  onRemove,
}: {
  routeId: string;
  /** Absent when the layout is read-only. */
  onRemove?: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5 rounded-md border border-dashed px-2.5 py-2 text-sm"
      data-testid="layout-templated"
    >
      <span className="min-w-0">{t("routes.messageLayout.templated")}</span>
      <Link
        to="/routes/$routeId"
        params={{ routeId }}
        hash={TEMPLATE_ANCHOR}
        className="font-medium text-primary underline-offset-4 hover:underline focus-visible:underline"
        data-testid="layout-template-link"
      >
        {t("routes.messageLayout.openTemplate")}
      </Link>
      {onRemove !== undefined && (
        <Button type="button" variant="outline" size="sm" onClick={onRemove}>
          {t("routes.messageLayout.removeTemplate")}
        </Button>
      )}
    </div>
  );
}

function LayoutForm({
  base,
  initialLabels,
  changedElsewhere,
  notice,
  onDirtyChange,
  onSaved,
  onReload,
}: {
  base: Route;
  /** Unsaved labels kept through a reset, else the labels as read. */
  initialLabels?: MessageLabelsValue;
  /** A newer version of the Route was read while the draft has changes. */
  changedElsewhere: boolean;
  /** What the last save did, said once under the actions. */
  notice: string | null;
  onDirtyChange: (dirty: boolean) => void;
  /** A save or a reset succeeded; the labels to keep unsaved through a reset come with it. */
  onSaved: (route: Route, how: "applied" | "reset", keepLabels?: MessageLabelsValue) => void;
  onReload: () => void;
}) {
  const { t } = useTranslation();
  const readOnly = !useCan("routes:write");
  const [draft, setDraft] = useState(() => draftOf(base.message_layout));
  const [labels, setLabels] = useState(() => initialLabels ?? labelsOf(base));
  // The computed default list as it was read; unknown once the Route has a list of its own.
  const [defaultLabels] = useState<string[] | null>(() =>
    base.own_message_labels ? null : [...base.message_labels],
  );
  const [removeTemplate, setRemoveTemplate] = useState(false);
  const [issues, setIssues] = useState<Issues>({});
  const [failure, setFailure] = useState<unknown>(null);
  // The last number of "Up to {N} values" that can be saved, which hiding the Alert list goes back to.
  const lastValidAlerts = useRef(draft.alertsListed);

  const layoutChanged = !sameLayout(layoutOf(draft), base.message_layout);
  const labelsChanged = !sameLabels(labels, labelsOf(base));
  const dirty = layoutChanged || labelsChanged || removeTemplate;
  const problem = alertsListedProblem(draft.alertsListed);
  const blocked = problem !== null;
  const templated = (base.policy.templates.root_message ?? null) !== null;

  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange]);

  const refused = (err: unknown) => {
    if (isApiError(err) && err.status === 422 && (err.errors?.length ?? 0) > 0) {
      const found: Issues = {};
      let rest = false;
      for (const item of err.errors ?? []) {
        if (item.code === "ambiguous_message_profile_field") {
          rest = true;
          continue;
        }
        switch (layoutPointerOf(item.pointer)) {
          case "fields":
            found.fields ??= item.code;
            break;
          case "alerts_listed":
            found.alertsListed ??= item.code;
            break;
          case "labels":
            found.labels ??= item.code;
            break;
          default:
            rest = true;
        }
      }
      setIssues(found);
      setFailure(rest ? err : null);
      return;
    }
    setFailure(err);
  };

  const save = useMutation({
    mutationFn: (input: RouteInput) =>
      updateRoute(base.id, input, { headers: { "If-Match": base.etag } }),
    onSuccess: (route) => onSaved(route, "applied"),
    onError: refused,
  });
  const reset = useMutation({
    mutationFn: () =>
      updateRoute(
        base.id,
        {
          name: base.name,
          matchers: base.matchers,
          group_key: base.group_key,
          policy: base.policy,
          own_message_layout: false,
        },
        { headers: { "If-Match": base.etag } },
      ),
    onSuccess: (route) => onSaved(route, "reset", labelsChanged ? labels : undefined),
    onError: refused,
  });
  const pending = save.isPending || reset.isPending;
  const stale = isStale(save.error) || isStale(reset.error);

  const blocker = useBlocker({
    shouldBlockFn: () => dirty && !pending,
    enableBeforeUnload: false,
    withResolver: true,
  });
  useEffect(() => {
    if (!dirty) {
      return undefined;
    }
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      // Older browsers ask only when a value is set.
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  const edit = (proposed: LayoutDraft) => {
    let next = proposed;
    if (alertsListedProblem(next.alertsListed) === null) {
      lastValidAlerts.current = next.alertsListed;
    } else if (!next.shown.alerts && draft.shown.alerts) {
      // A hidden Alert list cannot be corrected, so it keeps the last number that can be saved.
      next = { ...next, alertsListed: lastValidAlerts.current };
    }
    // A refusal stays until its value changes; while its block is hidden it shows above the blocks.
    setIssues((prev) => ({
      ...prev,
      fields: next.fields === draft.fields ? prev.fields : undefined,
      alertsListed: next.alertsListed === draft.alertsListed ? prev.alertsListed : undefined,
    }));
    setFailure(null);
    setDraft(next);
  };
  const apply = () => {
    if (!dirty || blocked || pending) {
      return;
    }
    setIssues({});
    setFailure(null);
    save.mutate(applyInput(base, draft, labels, removeTemplate));
  };
  const resetToDefault = () => {
    setIssues({});
    setFailure(null);
    if (base.own_message_layout) {
      reset.mutate();
    } else {
      // The Route follows Muster's default already: dropping the draft of the layout is all a reset does.
      setDraft(draftOf(base.message_layout));
    }
  };

  const templateNote =
    templated && !removeTemplate ? (
      <TemplateNote
        routeId={base.id}
        onRemove={readOnly ? undefined : () => setRemoveTemplate(true)}
      />
    ) : undefined;
  const ambiguous =
    isApiError(failure) &&
    failure.errors?.some((item) => item.code === "ambiguous_message_profile_field");
  const alertsError = issues.alertsListed;
  // The refusals of blocks that are hidden, which therefore cannot show them in place.
  const hiddenIssues = HIDABLE.flatMap((block) => {
    const code = block === "alerts" ? issues.alertsListed : issues[block];
    return code !== undefined && !draft.shown[block] ? [{ block, code }] : [];
  });

  return (
    <div className="flex min-w-0 flex-col gap-4" data-testid="message-layout-editor">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2 text-sm">
          <span
            className="rounded-md border px-2 py-0.5 font-medium"
            data-testid="layout-source"
            data-own={base.own_message_layout ? "true" : "false"}
          >
            {base.own_message_layout
              ? t("routes.messageLayout.own")
              : t("routes.messageLayout.default")}
          </span>
          {dirty && (
            <span className="text-muted-foreground" data-testid="layout-unsaved">
              {t("routes.messageLayout.unsaved")}
            </span>
          )}
        </div>
        {!readOnly && (
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              variant="outline"
              disabled={pending || (!base.own_message_layout && !layoutChanged)}
              // The layout's reset, beside the one of "Labels in the message" under Key labels.
              aria-describedby={PAGE_TITLE_ID}
              data-testid="layout-reset"
              onClick={resetToDefault}
            >
              {t("routes.messageLayout.reset")}
            </Button>
            <Button
              type="button"
              disabled={!dirty || blocked || pending}
              aria-describedby={blocked ? `${ID}-blocked` : undefined}
              data-testid="layout-apply"
              onClick={apply}
            >
              {t("routes.messageLayout.apply")}
            </Button>
          </div>
        )}
      </div>
      {blocked && !readOnly && (
        <p
          id={`${ID}-blocked`}
          className="text-sm text-muted-foreground"
          data-testid="layout-blocked"
        >
          {t("routes.messageLayout.blocked")}
        </p>
      )}
      <p className="sr-only" role="status" aria-live="polite" data-testid="layout-notice">
        {notice ?? ""}
      </p>
      {(stale || changedElsewhere) && (
        <Alert variant="destructive" data-testid="layout-stale">
          <AlertDescription className="flex flex-wrap items-center gap-3 text-current">
            <span>{stale ? t("routes.errors.stale") : t("routes.errors.changedElsewhere")}</span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                save.reset();
                reset.reset();
                onReload();
              }}
            >
              {t("routes.messageLayout.reload")}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      {failure !== null && !stale && (
        <Alert variant="destructive" data-testid="layout-failure">
          <AlertDescription className="text-current">
            {ambiguous ? (
              <>
                <span>{t("fieldErrors.ambiguousMessageProfile")}</span>
                <RouteProfileLink routeId={base.id} />
              </>
            ) : (
              problemText(t, failure)
            )}
          </AlertDescription>
        </Alert>
      )}
      {hiddenIssues.length > 0 && (
        <Alert variant="destructive" data-testid="layout-hidden-problem">
          <AlertDescription className="flex flex-col gap-1 text-current">
            {hiddenIssues.map(({ block, code }) => (
              <span key={block} data-block={block}>
                {t("routes.messageLayout.hiddenProblem", {
                  block: blockName(t, block),
                  problem: fieldErrorText(t, code),
                })}
              </span>
            ))}
          </AlertDescription>
        </Alert>
      )}
      {removeTemplate && (
        <Alert data-testid="layout-template-removed">
          <AlertDescription className="flex flex-wrap items-center gap-3 text-current">
            <span>{t("routes.messageLayout.templateRemoved")}</span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setRemoveTemplate(false)}
            >
              {t("routes.messageLayout.keepTemplate")}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      <div className="grid min-w-0 gap-6 lg:grid-cols-2">
        <MessageLayoutBlocks
          id={`${ID}-blocks`}
          draft={draft}
          readOnly={readOnly}
          onChange={readOnly ? undefined : edit}
          notes={
            templateNote === undefined
              ? {}
              : { text: templateNote, labels: templateNote, alerts: templateNote }
          }
          slots={{
            fields: (
              <MessageLayoutFields
                id={`${ID}-fields`}
                fields={draft.fields}
                routeId={base.id}
                readOnly={readOnly}
                error={issues.fields}
                onAdd={(f) => edit(addField(draft, f))}
                onRemove={(key) => edit(removeField(draft, key))}
              />
            ),
            labels: (
              <MessageLabelsEditor
                id={`${ID}-labels`}
                value={labels}
                defaultNames={defaultLabels}
                routeId={base.id}
                readOnly={readOnly}
                error={issues.labels}
                onChange={(next) => {
                  setIssues((prev) => ({ ...prev, labels: undefined }));
                  setFailure(null);
                  setLabels(next);
                }}
              />
            ),
            alerts: (
              <AlertsListed
                value={draft.alertsListed}
                readOnly={readOnly}
                serverError={alertsError}
                onChange={(alertsListed) => edit({ ...draft, alertsListed })}
              />
            ),
          }}
        />
        {/* The preview of the unsaved layout on the Route's Alert Groups, below the blocks at phone width. */}
        <div className="min-w-0" data-testid="message-layout-preview-slot">
          <MessageLayoutPreviewPane
            route={base}
            layout={layoutOf(draft)}
            template={
              templated && !removeTemplate ? (base.policy.templates.root_message ?? "") : ""
            }
            labelsUnsaved={labelsChanged}
          />
        </div>
      </div>
      <Dialog
        open={blocker.status === "blocked"}
        onOpenChange={(open) => {
          if (!open) {
            blocker.reset?.();
          }
        }}
      >
        <DialogContent closeLabel={t("common.close")}>
          <DialogHeader>
            <DialogTitle>{t("routes.messageLayout.leave.title")}</DialogTitle>
            <DialogDescription>{t("routes.messageLayout.leave.text")}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => blocker.reset?.()}>
              {t("routes.messageLayout.leave.stay")}
            </Button>
            <Button type="button" variant="destructive" onClick={() => blocker.proceed?.()}>
              {t("routes.messageLayout.leave.leave")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

/**
 * The editor of a Route's message layout. It keeps the version it was read at; a newer one replaces a draft without
 * changes, and while the draft has changes the editor says that the Route changed elsewhere.
 */
export function MessageLayoutEditor({ current }: { current: Route }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [base, setBase] = useState(current);
  const [dirty, setDirty] = useState(false);
  const [carried, setCarried] = useState<MessageLabelsValue | undefined>(undefined);
  const [notice, setNotice] = useState<string | null>(null);
  const [reloadError, setReloadError] = useState<unknown>(null);
  if (current.etag !== base.etag && !dirty) {
    setBase(current);
    setCarried(undefined);
  }
  const onDirtyChange = useCallback((next: boolean) => setDirty(next), []);

  const settle = (route: Route) => {
    queryClient.setQueryData(getGetRouteQueryKey(route.id), route);
    void queryClient.invalidateQueries({ queryKey: getListRoutesQueryKey() });
    // The previews render the Route as saved, so those kept for the old version are out of date.
    void queryClient.invalidateQueries({ queryKey: PREVIEW_QUERY_KEY });
  };

  return (
    <>
      {reloadError !== null && (
        <Alert variant="destructive">
          <AlertDescription className="text-current">
            {problemText(t, reloadError)}
          </AlertDescription>
        </Alert>
      )}
      <LayoutForm
        key={base.etag}
        base={base}
        initialLabels={carried}
        changedElsewhere={current.etag !== base.etag}
        notice={notice}
        onDirtyChange={onDirtyChange}
        onSaved={(route, how, keepLabels) => {
          setDirty(keepLabels !== undefined);
          setCarried(keepLabels);
          setNotice(how === "reset" ? t("routes.messageLayout.wasReset") : t("common.saved"));
          setBase(route);
          settle(route);
        }}
        onReload={() => {
          setReloadError(null);
          queryClient
            .fetchQuery({ ...getGetRouteQueryOptions(base.id), staleTime: 0 })
            .then((fresh) => {
              setDirty(false);
              setCarried(undefined);
              setNotice(null);
              setBase(fresh);
            })
            .catch((err: unknown) => setReloadError(err));
        }}
      />
    </>
  );
}
