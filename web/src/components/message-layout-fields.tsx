// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Fields block of the message layout editor (C-38.FR-2, C-38 UI): the chosen fields as removable chips in their
// order, and "+ field", a disclosure panel offering the catalogue — Severity, Route, Teams, Started and "Firing / total"
// — and the labels of the Route's recent Alert Groups, each with an example value. Each field appears once; at
// `message.layout_fields` fields "+ field" is unavailable and the limit is named. Mattermost draws the fields under the
// text wherever the block stands, which the hint says.

import { XIcon } from "lucide-react";
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { useListRouteLabelSuggestions } from "../api/gen/endpoints/routes/routes";
import { fieldErrorText, problemText } from "../lib/api";
import {
  CATALOGUE_FIELDS,
  type CatalogueField,
  LAYOUT_FIELDS_MAX,
  type LayoutField,
  fieldKey,
} from "../lib/message-layout";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";

/** The name of a field of the catalogue, as the editor shows it. */
export function catalogueName(t: TFunction, field: CatalogueField): string {
  switch (field) {
    case "severity":
      return t("routes.messageLayout.field.severity");
    case "route":
      return t("routes.messageLayout.field.route");
    case "teams":
      return t("routes.messageLayout.field.teams");
    case "started":
      return t("routes.messageLayout.field.started");
    default:
      return t("routes.messageLayout.field.firingTotal");
  }
}

/** The name of a field: a field of the catalogue by its name, a label by the label's name. */
export function fieldName(t: TFunction, f: LayoutField): string {
  return f.field === "label" ? f.label : catalogueName(t, f.field);
}

function LabelSuggestions({
  routeId,
  chosen,
  onPick,
}: {
  routeId: string;
  chosen: readonly string[];
  onPick: (label: string) => void;
}) {
  const { t } = useTranslation();
  const query = useListRouteLabelSuggestions(routeId, { query: { staleTime: 0 } });
  const offered = (query.data?.items ?? []).filter((s) => !chosen.includes(s.label));
  let body: ReactNode;
  if (query.data === undefined) {
    body = query.isError ? (
      <p className="text-sm text-destructive" role="alert">
        {problemText(t, query.error)}
      </p>
    ) : (
      <p className="text-sm text-muted-foreground" role="status">
        {t("common.loading")}
      </p>
    );
  } else if (offered.length === 0) {
    body = (
      <p className="text-sm text-muted-foreground" data-testid="layout-fields-suggest-empty">
        {query.data.items.length === 0
          ? t("routes.messageLayout.noSuggestions")
          : t("routes.messageLayout.allLabelsAdded")}
      </p>
    );
  } else {
    body = (
      <ul className="flex flex-wrap gap-1.5">
        {offered.map((s) => (
          <li key={s.label} className="max-w-full">
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-auto max-w-full min-w-0 py-1 whitespace-normal"
              data-testid="layout-field-suggestion"
              onClick={() => onPick(s.label)}
            >
              <span className="font-mono wrap-anywhere">
                {t("routes.messageLabels.suggestion", { label: s.label, value: s.example_value })}
              </span>
            </Button>
          </li>
        ))}
      </ul>
    );
  }
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <p className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
        {t("routes.messageLabels.suggestions")}
      </p>
      {body}
    </div>
  );
}

export function MessageLayoutFields({
  id,
  fields,
  onAdd,
  onRemove,
  routeId,
  readOnly = false,
  error,
}: {
  id: string;
  fields: readonly LayoutField[];
  onAdd?: (field: LayoutField) => void;
  onRemove?: (key: string) => void;
  /** The Route whose recent Alert Groups suggest the labels. */
  routeId: string;
  readOnly?: boolean;
  /** The code of a refusal of the fields by the server. */
  error?: string;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [liveText, setLiveText] = useState("");
  const panelId = useId();
  const hintId = `${id}-hint`;
  const limitId = `${id}-limit`;
  const errorId = `${id}-error`;
  const full = fields.length >= LAYOUT_FIELDS_MAX;
  const keys = fields.map(fieldKey);
  const labels = fields.flatMap((f) => (f.field === "label" ? [f.label] : []));

  // After a removal the focus goes to the next chip, else the previous one, else "+ field".
  const focusAfter = useRef<string | null>(null);
  const list = useRef<HTMLUListElement>(null);
  useEffect(() => {
    const target = focusAfter.current;
    if (target === null) {
      return;
    }
    focusAfter.current = null;
    const chip = [...(list.current?.querySelectorAll<HTMLElement>("[data-remove]") ?? [])].find(
      (el) => el.dataset.remove === target,
    );
    (chip ?? document.getElementById(`${id}-add`))?.focus();
  });

  const remove = (f: LayoutField) => {
    const key = fieldKey(f);
    const index = keys.indexOf(key);
    focusAfter.current = keys[index + 1] ?? keys[index - 1] ?? "";
    setLiveText(t("routes.messageLayout.removedField", { name: fieldName(t, f) }));
    onRemove?.(key);
  };
  const add = (f: LayoutField) => {
    if (full || keys.includes(fieldKey(f))) {
      return;
    }
    setLiveText(t("routes.messageLayout.addedField", { name: fieldName(t, f) }));
    if (keys.length + 1 >= LAYOUT_FIELDS_MAX) {
      // The last field the block takes: the panel closes and the focus goes to "+ field", which names the limit.
      setOpen(false);
      focusAfter.current = "";
    }
    onAdd?.(f);
  };

  return (
    <div className="flex min-w-0 flex-col gap-2" data-testid="layout-fields">
      {fields.length === 0 ? (
        <p className="text-sm text-muted-foreground" data-testid="layout-fields-empty">
          {t("routes.messageLayout.noFields")}
        </p>
      ) : (
        <ul
          ref={list}
          className="flex flex-wrap gap-1.5"
          aria-label={t("routes.messageLayout.block.fields")}
          data-testid="layout-field-list"
        >
          {fields.map((f) => {
            const name = fieldName(t, f);
            const key = fieldKey(f);
            return (
              <li
                key={key}
                className="inline-flex max-w-full items-center gap-0.5 rounded-md border bg-muted py-0.5 pr-0.5 pl-2 text-xs"
                data-testid="layout-field"
                data-key={key}
              >
                <span
                  className={cn(
                    "min-w-0 wrap-anywhere",
                    f.field === "label" && "font-mono",
                    readOnly && "pr-1.5",
                  )}
                >
                  {name}
                </span>
                {!readOnly && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={t("routes.messageLayout.removeField", { name })}
                    data-remove={key}
                    onClick={() => remove(f)}
                  >
                    <XIcon aria-hidden="true" />
                  </Button>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {!readOnly && (
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            id={`${id}-add`}
            // Unavailable but still focusable at the limit, so that the keyboard reaches it and hears the limit.
            aria-disabled={full}
            className="aria-disabled:cursor-not-allowed aria-disabled:opacity-50 aria-disabled:hover:bg-background"
            aria-expanded={open && !full}
            aria-controls={panelId}
            aria-describedby={full ? limitId : undefined}
            onClick={() => {
              if (!full) {
                setOpen((o) => !o);
              }
            }}
          >
            {t("routes.messageLayout.addField")}
          </Button>
        </div>
      )}
      {!readOnly && full && (
        <p id={limitId} className="text-sm text-muted-foreground" data-testid="layout-fields-limit">
          {t("routes.messageLayout.fieldsLimit", { count: LAYOUT_FIELDS_MAX })}
        </p>
      )}
      {!readOnly && open && !full && (
        <div
          id={panelId}
          className="flex min-w-0 flex-col gap-3 rounded-lg border bg-muted/30 p-3"
          data-testid="layout-fields-panel"
        >
          <div className="flex min-w-0 flex-col gap-2">
            <p className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
              {t("routes.messageLayout.catalogue")}
            </p>
            <ul className="flex flex-wrap gap-1.5">
              {CATALOGUE_FIELDS.map((field) => (
                <li key={field}>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={keys.includes(field)}
                    data-testid="layout-field-catalogue"
                    onClick={() => add({ field })}
                  >
                    {catalogueName(t, field)}
                  </Button>
                </li>
              ))}
            </ul>
          </div>
          <LabelSuggestions
            routeId={routeId}
            chosen={labels}
            onPick={(label) => add({ field: "label", label })}
          />
        </div>
      )}
      <p id={hintId} className="text-sm text-muted-foreground" data-testid="layout-fields-hint">
        {t("routes.messageLayout.fieldsHint")}
      </p>
      <p className="sr-only" role="status" aria-live="polite">
        {liveText}
      </p>
      {error !== undefined && (
        <p
          id={errorId}
          className="text-sm break-words text-destructive"
          role="alert"
          data-testid="layout-fields-error"
        >
          {fieldErrorText(t, error)}
        </p>
      )}
    </div>
  );
}
