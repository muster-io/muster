// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { TFunction } from "i18next";
import { ChevronDownIcon, ChevronUpIcon, XIcon } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { stringItems, stringMap } from "../lib/message-profile-validation";
import { useRowKeys } from "./header-editor";
import { type Choices, Flag, Setting, TextSetting, useControls } from "./message-block-controls";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

function fieldChoices(t: TFunction, service: boolean): Choices {
  return service
    ? {
        owner: t("blockOptions.owner"),
        acknowledgement: t("blockOptions.acknowledgement"),
        snooze: t("blockOptions.snooze"),
        resolution: t("blockOptions.resolution"),
        reopen: t("blockOptions.reopen"),
        escalation: t("blockOptions.escalation"),
        maintenance: t("blockOptions.maintenance"),
      }
    : {
        started_at: t("routes.messageLayout.field.started"),
        resolved_at: t("blockOptions.end"),
        duration: t("blockOptions.duration"),
        severity: t("routes.messageLayout.field.severity"),
        route: t("routes.messageLayout.field.route"),
        teams: t("routes.messageLayout.field.teams"),
        firing_total: t("routes.messageLayout.field.firingTotal"),
      };
}

export function MessageBlockFields({ service }: { service: boolean }) {
  const { t } = useTranslation();
  const { block } = useControls();
  const options = fieldChoices(t, service);
  const fallback = service ? Object.keys(options) : ["started_at"];
  const fields = stringItems(block.settings.fields ?? fallback);
  const rows = useRowKeys(fields.length);
  const selected = Object.fromEntries(
    fields.map((key) => [key, options[key] ?? t("blockOptions.labelValue", { key: key.slice(6) })]),
  );
  return (
    <>
      {!service && <TextSetting name="caption" label={t("blockOptions.caption")} />}
      <Setting
        name="fields"
        label={t("blockOptions.fields")}
        options={selected}
        fallback={fallback}
        help={service ? t("blockOptions.serviceHelp") : t("blockOptions.timeHelp")}
      >
        {(input, _value, set) => (
          <>
            {fields.map((field, index) => {
              const move = (offset: number) => {
                const next = fields.filter((_, i) => i !== index);
                next.splice(index + offset, 0, field);
                set(next);
              };
              const label = selected[field] ?? field;
              return (
                <div className="flex min-w-0 items-center gap-1" key={rows.keys[index]}>
                  {field.startsWith("label:") ? (
                    <Input
                      aria-label={t("blockOptions.labelName")}
                      aria-invalid={input["aria-invalid"]}
                      aria-describedby={input["aria-describedby"]}
                      value={field.slice(6)}
                      onChange={(event) =>
                        set(
                          fields.map((key, i) =>
                            i === index ? "label:" + event.target.value : key,
                          ),
                        )
                      }
                    />
                  ) : (
                    <span className="min-w-0 flex-1">{label}</span>
                  )}
                  {!service && (
                    <>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        disabled={index === 0}
                        aria-label={t("blockOptions.up", { label })}
                        onClick={() => move(-1)}
                      >
                        <ChevronUpIcon aria-hidden />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        disabled={index === fields.length - 1}
                        aria-label={t("blockOptions.down", { label })}
                        onClick={() => move(1)}
                      >
                        <ChevronDownIcon aria-hidden />
                      </Button>
                    </>
                  )}
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={t("blockOptions.remove", { label })}
                    onClick={() => {
                      rows.remove(index);
                      set(fields.filter((_, i) => i !== index));
                    }}
                  >
                    <XIcon aria-hidden />
                  </Button>
                </div>
              );
            })}
            <NativeSelect
              {...input}
              className="w-full min-w-0"
              value=""
              onChange={(event) => set([...fields, event.target.value])}
            >
              <NativeSelectOption disabled value="">
                {t("blockOptions.addField")}
              </NativeSelectOption>
              {Object.entries(options).map(([key, label]) => (
                <NativeSelectOption key={key} value={key} disabled={fields.includes(key)}>
                  {label}
                </NativeSelectOption>
              ))}
              {!service && (
                <NativeSelectOption value="label:">
                  {t("blockOptions.labelName")}
                </NativeSelectOption>
              )}
            </NativeSelect>
          </>
        )}
      </Setting>
      {!service && (
        <FieldMap name="captions" label={t("blockOptions.captions")} fields={selected} />
      )}
      <FieldMap name="icons" label={t("blockOptions.icons")} fields={selected} />
      {service && <Flag name="show_time" fallback={true} label={t("blockOptions.showTime")} />}
    </>
  );
}

export function FieldMap({
  name,
  label,
  fields,
}: {
  name: "aliases" | "icons" | "captions";
  label: string;
  fields?: Choices;
}) {
  const { t } = useTranslation();
  const { block } = useControls();
  const values = stringMap(block.settings[name]);
  const entries = Object.entries(values);
  const rows = useRowKeys(entries.length);
  const [duplicate, setDuplicate] = useState(false);
  return (
    <Setting
      name={name}
      label={label}
      fallback={{}}
      options={fields}
      help={fields ? undefined : t("blockOptions.aliasHelp")}
    >
      {(input, _value, set) => (
        <>
          {fields ? (
            <NativeSelect
              {...input}
              className="w-full min-w-0"
              value=""
              onChange={(event) => set({ ...values, [event.target.value]: "" })}
            >
              <NativeSelectOption value="" disabled>
                {t("blockOptions.chooseField")}
              </NativeSelectOption>
              {Object.entries(fields).map(([key, text]) => (
                <NativeSelectOption disabled={Object.hasOwn(values, key)} key={key} value={key}>
                  {text}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          ) : (
            <Button
              {...input}
              type="button"
              aria-label={t("blockOptions.addAlias")}
              variant="outline"
              size="sm"
              disabled={Object.hasOwn(values, "")}
              onClick={() => set({ ...values, "": "" })}
            >
              {t("blockOptions.addAlias")}
            </Button>
          )}
          {duplicate && (
            <p role="alert" className="text-xs text-destructive">
              {t("blockOptions.duplicate")}
            </p>
          )}
          {entries.map(([key, text], index) => {
            const title = fields?.[key] ?? key;
            const link = {
              "aria-invalid": input["aria-invalid"],
              "aria-describedby": input["aria-describedby"],
            };
            return (
              <div key={rows.keys[index]} className="grid min-w-0 gap-1 rounded-md bg-muted/50 p-2">
                <div className="flex min-w-0 items-center gap-2">
                  {fields ? (
                    <span className="min-w-0 flex-1">{title}</span>
                  ) : (
                    <Input
                      {...link}
                      aria-label={t("blockOptions.originalName")}
                      value={key}
                      placeholder={t("blockOptions.originalName")}
                      onChange={(event) => {
                        const next = event.target.value;
                        const clash = key !== next && Object.hasOwn(values, next);
                        setDuplicate(clash);
                        if (!clash)
                          set(
                            Object.fromEntries(entries.map(([k, v]) => [k === key ? next : k, v])),
                          );
                      }}
                    />
                  )}
                  <Button
                    type="button"
                    size="icon-xs"
                    variant="ghost"
                    aria-label={t("blockOptions.remove", { label: title || label })}
                    onClick={() => {
                      rows.remove(index);
                      setDuplicate(false);
                      set(Object.fromEntries(entries.filter(([entry]) => entry !== key)));
                    }}
                  >
                    <XIcon aria-hidden />
                  </Button>
                </div>
                <Input
                  {...link}
                  aria-label={t("blockOptions.fieldValue", { label, key: title })}
                  value={text}
                  placeholder={label}
                  onChange={(event) => set({ ...values, [key]: event.target.value })}
                />
              </div>
            );
          })}
        </>
      )}
    </Setting>
  );
}
