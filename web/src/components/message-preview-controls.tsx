// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useController, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";

import {
  getListAlertGroupsQueryKey,
  listAlertGroups,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import {
  AlertGroupStatus,
  MessagePreviewExample,
  type MessageProfileDraft,
  type Route,
} from "../api/gen/model";
import { isApiError, problemText, useSession } from "../lib/api";
import { initialFields, simulatedDraft, type PreviewFields } from "../lib/message-preview";
import { previewDraft, type Sample } from "../lib/message-profile-state";
import { statusLabel } from "./alert-group-header";
import { PREVIEW_GROUPS, keepsDetails, numberOf, offerText } from "./message-layout-group-picker";
import { useProfilePreview } from "./message-profile-preview";
import { threadEventOptions } from "./message-thread-sample";
import { PREVIEW_DELAY_MS, useDebounced } from "./template-preview";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

export function usePreviewFields(destination = false) {
  const { control } = useForm<{ preview: PreviewFields }>({
    defaultValues: {
      preview: destination ? { ...initialFields, source: "single_alert" } : initialFields,
    },
  });
  const { field } = useController({ name: "preview", control });
  return {
    input: field.value,
    change: (patch: Partial<PreviewFields>) => field.onChange({ ...field.value, ...patch }),
  };
}

export function useInteractivePreview(
  form: ReturnType<typeof usePreviewFields>,
  root: MessageProfileDraft,
  enabled: boolean,
  sample?: Sample,
) {
  const session = useSession();
  const [expanded, setExpanded] = useState(true);
  const { input } = form;
  const original = input.source === "original";
  const allowed =
    !!session?.permissions.includes("alert-groups:read") &&
    session.permissions.includes("alerts:read");
  const real = input.source === "alert_group";
  const lookup = input.number.trim();
  const stable = useDebounced(lookup, lookup, PREVIEW_DELAY_MS);
  const number = stable ? numberOf(stable) : undefined;
  const valid = number === undefined || Number.isFinite(number);
  // The source is independent of the Route whose settings are previewed.
  const list = useQuery({
    queryKey: [...getListAlertGroupsQueryKey(), "message-preview", session?.user.id, stable],
    queryFn: ({ signal }) =>
      listAlertGroups(
        {
          number,
          status: ["firing", "acknowledged", "snoozed", "resolved"],
          sort: "-started_at",
          limit: PREVIEW_GROUPS,
        },
        { signal },
      ),
    enabled: enabled && real && allowed && valid && stable === lookup,
    retry: false,
    gcTime: 0,
  });
  const waiting = real && allowed && valid && (lookup !== stable || list.isFetching);
  const groups =
    real && allowed && !waiting && !list.isError && valid
      ? (list.data?.items ?? []).filter((group) => keepsDetails(group, undefined))
      : [];
  const group = groups.find(({ id }) => id === input.group);
  const selection = useMemo(
    () =>
      original && sample
        ? { request: previewDraft(root, sample), issue: undefined }
        : simulatedDraft(root, input),
    [original, sample, root, input],
  );
  const request = selection.request ?? root;
  const available = !!selection.request && (!real || !!group);
  const preview = useProfilePreview(request, enabled && available, [
    session?.user.id,
    session?.permissions,
    input,
    group?.last_changed_at,
  ]);
  return {
    ...form,
    ...preview,
    expanded,
    setExpanded,
    request,
    original,
    available,
    group,
    groups,
    allowed,
    waiting,
    valid,
    listError: real && allowed ? list.error : null,
    issue: selection.issue,
  };
}

type Model = ReturnType<typeof useInteractivePreview>;

export function PreviewMode({
  route,
  effective,
  onChange,
}: {
  route: Route;
  effective: boolean;
  onChange: (value: boolean) => void;
}) {
  const { t } = useTranslation();
  return (
    <div className="grid min-w-0 gap-1">
      <Label htmlFor="preview-mode">{t("messagePreview.mode")}</Label>
      <NativeSelect
        id="preview-mode"
        className="w-full min-w-0"
        value={effective ? "route" : "profile"}
        onChange={(e) => onChange(e.target.value === "route")}
      >
        <NativeSelectOption value="profile">{t("profileEditor.noRoute")}</NativeSelectOption>
        <NativeSelectOption value="route">
          {t("messagePreview.effective", { name: route.name })}
        </NativeSelectOption>
      </NativeSelect>
    </div>
  );
}

export function MessagePreviewControls({
  model,
  allowOriginal = false,
}: {
  model: Model;
  allowOriginal?: boolean;
}) {
  const { t } = useTranslation();
  const { input, change, group, groups, allowed, issue, error } = model;
  const examples = {
    single_alert: t("messagePreview.single"),
    mixed_statuses: t("messagePreview.mixed"),
    long_content: t("messagePreview.long"),
    unavailable_link: t("messagePreview.link"),
  };
  const messages = {
    json: t("messagePreview.invalidJSON"),
    field: t("messagePreview.invalid"),
    size: t("messagePreview.size"),
    positions: t("messagePreview.badPositions"),
    time: t("messagePreview.badTime"),
    range: t("messagePreview.range"),
  };
  const api = isApiError(error) ? error : undefined;
  const pointer = issue?.pointer ?? api?.errors?.[0]?.pointer;
  const invalid = (path: string) => pointer === path || pointer?.startsWith(path + "/");
  const events = threadEventOptions(t);
  const sources: PreviewFields["source"][] = [
    ...Object.values(MessagePreviewExample),
    "alertmanager",
  ];
  if (allowOriginal) sources.push("original");
  if (allowed) sources.push("alert_group");
  return (
    <div className="grid min-w-0 gap-3 text-sm wrap-anywhere" data-testid="preview-controls">
      <div className="grid min-w-0 gap-1">
        <Label htmlFor="preview-source">{t("messagePreview.source")}</Label>
        <NativeSelect
          id="preview-source"
          className="w-full min-w-0"
          value={input.source}
          onChange={(e) => {
            const source = sources.find((item) => item === e.target.value);
            if (source) change({ source });
          }}
        >
          {allowOriginal && (
            <NativeSelectOption value="original">{t("messagePreview.original")}</NativeSelectOption>
          )}
          {Object.values(MessagePreviewExample).map((key) => (
            <NativeSelectOption key={key} value={key}>
              {examples[key]}
            </NativeSelectOption>
          ))}
          {(allowed || input.source === "alert_group") && (
            <NativeSelectOption disabled={!allowed} value="alert_group">
              {t("messagePreview.real")}
            </NativeSelectOption>
          )}
          <NativeSelectOption value="alertmanager">{t("messagePreview.json")}</NativeSelectOption>
        </NativeSelect>
      </div>
      {!model.original && (
        <>
          {input.source === "alert_group" &&
            (allowed ? (
              <>
                <div className="grid min-w-0 gap-1">
                  <Label htmlFor="preview-number">{t("messagePreview.number")}</Label>
                  <Input
                    id="preview-number"
                    inputMode="numeric"
                    value={input.number}
                    onChange={(e) => change({ number: e.target.value, group: "" })}
                  />
                </div>
                <div className="grid min-w-0 gap-1">
                  <Label htmlFor="preview-group">{t("profileEditor.sample")}</Label>
                  <NativeSelect
                    id="preview-group"
                    className="w-full min-w-0"
                    value={group?.id ?? ""}
                    aria-invalid={
                      (invalid("/source/alert_group_id") && !!input.group) ||
                      (!!input.group && !group && !model.waiting)
                    }
                    onChange={(e) => change({ group: e.target.value })}
                  >
                    <NativeSelectOption value="" disabled>
                      {model.waiting ? t("common.loading") : t("messagePreview.chooseGroup")}
                    </NativeSelectOption>
                    {groups.map((item) => (
                      <NativeSelectOption key={item.id} value={item.id}>
                        {offerText(t, item)} · {item.route.name}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                  {!model.waiting &&
                    (model.listError ||
                      !model.valid ||
                      (!group && (!!input.group || !groups.length))) && (
                      <p role="alert" className="text-destructive">
                        {model.listError
                          ? problemText(t, model.listError)
                          : t("messagePreview.gone")}
                      </p>
                    )}
                </div>
                {group && (
                  <p className="text-xs text-muted-foreground">
                    {t("messagePreview.from", { number: group.number, route: group.route.name })}
                  </p>
                )}
              </>
            ) : (
              <p role="alert">{t("profileEditor.denied")}</p>
            ))}
          {input.source === "alertmanager" && (
            <div className="grid min-w-0 gap-1">
              <Label htmlFor="preview-json">{t("messagePreview.json")}</Label>
              <textarea
                id="preview-json"
                value={input.json}
                rows={5}
                spellCheck={false}
                autoComplete="off"
                aria-invalid={invalid("/source") || api?.status === 413}
                aria-describedby={
                  issue ? "preview-json-hint preview-input-error" : "preview-json-hint"
                }
                className="w-full min-w-0 resize-y rounded-md border bg-background p-2 font-mono text-xs focus-visible:outline-2 aria-invalid:border-destructive"
                onChange={(e) => change({ json: e.target.value })}
              />
              <p className="text-xs text-muted-foreground" id="preview-json-hint">
                {t("messagePreview.jsonHint")}
              </p>
            </div>
          )}
          <div className="grid min-w-0 gap-1">
            <Label htmlFor="preview-status">{t("messagePreview.status")}</Label>
            <NativeSelect
              id="preview-status"
              className="w-full min-w-0"
              value={input.status}
              onChange={(e) =>
                change({
                  status: Object.values(AlertGroupStatus).find((s) => s === e.target.value) ?? "",
                })
              }
            >
              <NativeSelectOption value="">{t("messagePreview.unchanged")}</NativeSelectOption>
              {Object.values(AlertGroupStatus).map((status) => (
                <NativeSelectOption key={status} value={status}>
                  {statusLabel(t, status)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          <details className="min-w-0 rounded-md border px-2 py-1.5">
            <summary className="cursor-pointer font-medium">{t("messagePreview.adjust")}</summary>
            <div className="grid min-w-0 gap-2 pt-2">
              <Label htmlFor="preview-start">{t("messagePreview.start")}</Label>
              <Input
                type="datetime-local"
                step="1"
                id="preview-start"
                value={input.start}
                aria-invalid={invalid("/simulation/started_at")}
                onChange={(e) => change({ start: e.target.value })}
              />
              {input.status === "resolved" && (
                <>
                  <Label htmlFor="preview-end">{t("messagePreview.end")}</Label>
                  <Input
                    type="datetime-local"
                    step="1"
                    id="preview-end"
                    value={input.end}
                    aria-invalid={invalid("/simulation/resolved_at")}
                    onChange={(e) => change({ end: e.target.value })}
                  />
                </>
              )}
              <Label htmlFor="preview-total">{t("messagePreview.total")}</Label>
              <Input
                id="preview-total"
                inputMode="numeric"
                value={input.total}
                aria-invalid={invalid("/simulation/alert_count")}
                placeholder={t("messagePreview.unchanged")}
                onChange={(e) => change({ total: e.target.value })}
              />
              <Label htmlFor="preview-membership">{t("messagePreview.membership")}</Label>
              <NativeSelect
                id="preview-membership"
                className="w-full min-w-0"
                value={input.membership}
                onChange={(e) => {
                  const membership = e.target.value;
                  if (
                    membership === "original" ||
                    membership === "count" ||
                    membership === "positions"
                  )
                    change({ membership });
                }}
              >
                <NativeSelectOption value="original">
                  {t("messagePreview.unchanged")}
                </NativeSelectOption>
                <NativeSelectOption value="count">{t("messagePreview.byCount")}</NativeSelectOption>
                <NativeSelectOption value="positions">
                  {t("messagePreview.byPosition")}
                </NativeSelectOption>
              </NativeSelect>
              {input.membership === "count" && (
                <>
                  <Label htmlFor="preview-count">{t("messagePreview.count")}</Label>
                  <Input
                    id="preview-count"
                    inputMode="numeric"
                    value={input.count}
                    aria-invalid={invalid("/simulation/resolved_count")}
                    onChange={(e) => change({ count: e.target.value })}
                  />
                </>
              )}
              {input.membership === "positions" && (
                <>
                  <Label htmlFor="preview-positions">{t("messagePreview.positions")}</Label>
                  <Input
                    id="preview-positions"
                    value={input.positions}
                    aria-invalid={invalid("/simulation/resolved_indices")}
                    aria-describedby="preview-index-hint"
                    onChange={(e) => change({ positions: e.target.value })}
                  />
                  <p className="text-xs text-muted-foreground" id="preview-index-hint">
                    {t("messagePreview.positionHint")}
                  </p>
                </>
              )}
            </div>
          </details>
          <div className="grid min-w-0 gap-1">
            <Label htmlFor="preview-event">{t("messagePreview.event")}</Label>
            <NativeSelect
              id="preview-event"
              className="w-full min-w-0"
              value={input.event}
              onChange={(e) =>
                change({ event: events.find(([key]) => key === e.target.value)?.[0] ?? "" })
              }
            >
              <NativeSelectOption value="">{t("messagePreview.rootOnly")}</NativeSelectOption>
              {events.map(([key, label]) => (
                <NativeSelectOption key={key} value={key}>
                  {label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          {issue && issue.pointer !== "/source/alert_group_id" && (
            <p role="alert" id="preview-input-error" className="text-destructive">
              <code>{issue.pointer}</code> {messages[issue.reason]}
            </p>
          )}
          <p className="text-xs text-muted-foreground">{t("messagePreview.inert")}</p>
        </>
      )}
    </div>
  );
}
