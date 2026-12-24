// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { TFunction } from "i18next";
import { PinIcon, Undo2Icon } from "lucide-react";
import { createContext, type ReactNode, useContext, useId } from "react";
import { useTranslation } from "react-i18next";

import type { BlockSource, MessageBlock, ProfileLayer } from "../api/gen/model";
import type { Settings } from "../lib/message-profile-state";
import {
  type BlockIssue,
  issueText,
  stringItems,
  stringMap,
} from "../lib/message-profile-validation";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

export function sourceName(t: TFunction, layer?: ProfileLayer) {
  switch (layer) {
    case "profile":
      return t("profileEditor.profile");
    case "route":
      return t("profileEditor.route");
    case "route_channel":
      return t("profileEditor.routeChannel");
    case "profile_channel":
      return t("profileEditor.profileChannel");
    default:
      return t("blockOptions.default");
  }
}

export interface BlockControls {
  block: MessageBlock;
  source: BlockSource;
  layer: ProfileLayer;
  preview?: MessageBlock;
  previewSource?: BlockSource;
  issue?: BlockIssue;
  change?: (patch: Settings) => void;
  canReadRules?: boolean;
}

export const Controls = createContext<BlockControls | null>(null);
export function useControls() {
  const context = useContext(Controls);
  if (!context) throw new Error("Missing Message block controls");
  return context;
}

interface InputProps {
  id: string;
  "aria-invalid": boolean;
  "aria-describedby"?: string;
}

interface FieldProps {
  name: string;
  label: string;
  help?: string;
  fallback?: unknown;
  inheritedFrom?: string;
}

export type Choices = Record<string, string>;

function display(t: TFunction, value: unknown, options?: Choices) {
  const name = (key: string) => (options && Object.hasOwn(options, key) ? options[key] : key);
  if (value === true) return t("profileEditor.yes");
  if (value === false) return t("profileEditor.no");
  if (Array.isArray(value))
    return stringItems(value).map(name).join(", ") || t("blockOptions.none");
  if (typeof value === "object" && value) {
    return (
      Object.entries(stringMap(value))
        .map(([key, text]) => name(key) + " → " + text)
        .join("\n") || t("blockOptions.none")
    );
  }
  if (typeof value === "string") return value ? name(value) : t("blockOptions.none");
  return typeof value === "number" ? String(value) : t("blockOptions.default");
}

export function Setting({
  name,
  label,
  help,
  fallback,
  inheritedFrom,
  options,
  children,
}: FieldProps & {
  options?: Choices;
  children: (props: InputProps, value: unknown, set: (next: unknown) => void) => ReactNode;
}) {
  const { t } = useTranslation();
  const id = useId();
  const { block, source, layer, change, issue, preview, previewSource } = useControls();
  const value = block.settings[name] ?? fallback;
  const origin = source.settings[name];
  const owned = origin === layer;
  const finalOrigin = previewSource?.settings[name];
  const error = issue?.field === name ? issueText(t, issue.code) : undefined;
  const set = (next: unknown) => change?.({ [name]: next });
  const action = owned ? t("blockOptions.reset", { label }) : t("blockOptions.pin", { label });
  const input = {
    id,
    "aria-invalid": !!error,
    "aria-describedby": id + "-info",
  };
  return (
    <div className="grid min-w-0 gap-1" data-setting={name}>
      <div className="flex min-w-0 items-center gap-2">
        <Label
          className="min-w-0 flex-1 leading-snug wrap-anywhere"
          htmlFor={change ? id : undefined}
        >
          {label}
        </Label>
        {change && (owned || value !== undefined) && (
          <Button
            variant="ghost"
            type="button"
            size="icon-xs"
            title={action}
            aria-label={action}
            onClick={() => set(owned ? undefined : value)}
          >
            {owned ? <Undo2Icon aria-hidden /> : <PinIcon aria-hidden />}
          </Button>
        )}
      </div>
      {change ? (
        children(input, value, set)
      ) : (
        <p className="min-w-0 whitespace-pre-wrap">{display(t, value, options)}</p>
      )}
      <div className="grid min-w-0 gap-1 text-xs text-muted-foreground" id={id + "-info"}>
        {error && (
          <p className="text-destructive" role="alert">
            {error}
          </p>
        )}
        <span>{!origin && inheritedFrom ? inheritedFrom : sourceName(t, origin)}</span>
        {preview && finalOrigin && finalOrigin !== origin && (
          <span className="text-foreground">
            {t("blockOptions.inPreview", {
              source: sourceName(t, finalOrigin),
              value: display(t, preview.settings[name], options),
            })}
          </span>
        )}
        {help && <span>{help}</span>}
      </div>
    </div>
  );
}

export function Choice(props: FieldProps & { options: Choices }) {
  return (
    <Setting {...props}>
      {(input, value, set) => (
        <NativeSelect
          {...input}
          className="w-full min-w-0"
          value={typeof value === "string" ? value : ""}
          onChange={(event) => set(event.target.value)}
        >
          {typeof value === "string" && !Object.hasOwn(props.options, value) && (
            <NativeSelectOption value={value}>{value}</NativeSelectOption>
          )}
          {Object.entries(props.options).map(([key, label]) => (
            <NativeSelectOption key={key} value={key}>
              {label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      )}
    </Setting>
  );
}

export function Flag(props: FieldProps) {
  const { t } = useTranslation();
  return (
    <Setting {...props}>
      {(input, value, set) => (
        <NativeSelect
          {...input}
          className="w-full min-w-0"
          value={value === true ? "yes" : "no"}
          onChange={(event) => set(event.target.value === "yes")}
        >
          <NativeSelectOption value="yes">{t("profileEditor.yes")}</NativeSelectOption>
          <NativeSelectOption value="no">{t("profileEditor.no")}</NativeSelectOption>
        </NativeSelect>
      )}
    </Setting>
  );
}

const textStyle =
  "w-full min-w-0 resize-y rounded-lg border border-input bg-transparent px-2.5 py-2 text-sm focus-visible:ring-2 focus-visible:ring-ring aria-invalid:border-destructive";

export function TextSetting(props: FieldProps & { multiline?: boolean }) {
  return (
    <Setting {...props}>
      {(input, value, set) =>
        props.multiline ? (
          <textarea
            {...input}
            className={textStyle}
            rows={4}
            value={typeof value === "string" ? value : ""}
            onChange={(event) => set(event.target.value)}
          />
        ) : (
          <Input
            {...input}
            value={typeof value === "string" ? value : ""}
            onChange={(event) => set(event.target.value)}
          />
        )
      }
    </Setting>
  );
}

export function NumberSetting(props: FieldProps & { max?: number }) {
  return (
    <Setting {...props}>
      {(input, value, set) => (
        <Input
          {...input}
          type="number"
          min={1}
          max={props.max}
          step={1}
          value={typeof value === "number" ? value : ""}
          onChange={(event) => set(event.target.value === "" ? "" : event.target.valueAsNumber)}
        />
      )}
    </Setting>
  );
}

export function Names(props: FieldProps) {
  const { t } = useTranslation();
  const { block } = useControls();
  const help = [
    props.help,
    t("blockOptions.linesHelp"),
    block.settings[props.name] === undefined ? t("blockOptions.automatic") : undefined,
  ]
    .filter(Boolean)
    .join(" ");
  return (
    <Setting {...props} fallback={[]} help={help}>
      {(input, value, set) => (
        <textarea
          {...input}
          className={textStyle}
          rows={2}
          value={stringItems(value).join("\n")}
          onChange={(event) => set(event.target.value ? event.target.value.split("\n") : [])}
        />
      )}
    </Setting>
  );
}
