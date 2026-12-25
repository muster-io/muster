// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useTranslation } from "react-i18next";

import { stringItems } from "../lib/message-profile-validation";
import {
  Choice,
  ConditionalOptions,
  Flag,
  Names,
  NumberSetting,
  Setting,
  TextSetting,
  useControls,
} from "./message-block-controls";
import { TemplateOption } from "./message-heading-options";
import { Exclusions } from "./message-label-options";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

function AlertLabels() {
  const { t } = useTranslation();
  const { block, issue } = useControls();
  const selection = block.settings.labels;
  const kinds = {
    distinguishing: t("blockOptions.distinguishing"),
    all_differences: t("blockOptions.allDifferences"),
    selected: t("blockOptions.selected"),
    all: t("blockOptions.selectedFirst"),
    names: t("blockOptions.explicit"),
  };
  return (
    <>
      <Setting
        name="labels"
        label={t("blockOptions.alertLabels")}
        options={kinds}
        fallback="distinguishing"
      >
        {(input, value, set) => (
          <>
            <NativeSelect
              {...input}
              className="w-full min-w-0"
              value={typeof value === "string" ? value : "names"}
              onChange={(event) => {
                const next = event.target.value;
                set(next === "names" ? stringItems(block.settings.label_priority) : next);
              }}
            >
              {Object.entries(kinds).map(([key, label]) => (
                <NativeSelectOption key={key} value={key}>
                  {label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            {Array.isArray(value) && (
              <textarea
                className="w-full min-w-0 rounded-lg border border-input bg-transparent px-2.5 py-2 text-sm"
                rows={3}
                aria-label={t("blockOptions.labelKeys")}
                aria-describedby={input["aria-describedby"]}
                aria-invalid={input["aria-invalid"]}
                value={stringItems(value).join("\n")}
                onChange={(event) => set(event.target.value ? event.target.value.split("\n") : [])}
              />
            )}
          </>
        )}
      </Setting>
      {Array.isArray(selection) && (
        <p className="text-xs text-muted-foreground">{t("blockOptions.linesHelp")}</p>
      )}
      {((!Array.isArray(selection) &&
        (selection === "selected" ||
          selection === "all" ||
          (block.settings.single ?? "instance") === "instance")) ||
        issue?.field === "label_priority") && (
        <Names
          name="label_priority"
          label={t("blockOptions.labelPriority")}
          help={t("blockOptions.labelPriorityHelp")}
        />
      )}
    </>
  );
}

export function MessageAlertOptions() {
  const { t } = useTranslation();
  const { block, issue } = useControls();
  const s = block.settings;
  return (
    <>
      <Choice
        name="format"
        label={t("blockOptions.alertFormat")}
        fallback="b"
        options={{
          a: t("blockOptions.formatA"),
          b: t("blockOptions.formatB"),
          c: t("blockOptions.formatC"),
          d: t("blockOptions.formatD"),
        }}
        help={t("blockOptions.formatAHelp")}
      />
      <AlertLabels />
      <Names name="annotations" label={t("blockOptions.annotationKeys")} />
      <NumberSetting
        name="limit"
        label={t("blockOptions.limit")}
        fallback={5}
        max={20}
        help={t("blockOptions.limitHelp")}
      />
      <Choice
        name="single"
        label={t("blockOptions.single")}
        fallback="instance"
        options={{
          instance: t("blockOptions.instance"),
          hidden: t("blockOptions.hideSingle"),
          all: t("blockOptions.allLabels"),
        }}
      />
      <Choice
        name="order"
        label={t("blockOptions.order")}
        fallback="identifier"
        options={{
          identifier: t("blockOptions.identifier"),
          label: t("blockOptions.byLabel"),
          newest: t("blockOptions.newest"),
          oldest: t("blockOptions.oldest"),
        }}
      />
      <ConditionalOptions show={s.order === "label"} invalid={issue?.field === "order_label"}>
        <TextSetting name="order_label" label={t("blockOptions.orderLabel")} />
      </ConditionalOptions>
      <Flag name="show_resolved" label={t("blockOptions.showResolved")} fallback={true} />
      <ConditionalOptions
        show={s.show_resolved !== false}
        invalid={issue?.field === "resolved_order_label"}
      >
        <Choice
          name="resolved_order"
          label={t("blockOptions.resolvedOrder")}
          fallback="latest"
          options={{
            latest: t("blockOptions.latest"),
            identifier: t("blockOptions.identifier"),
            label: t("blockOptions.byLabel"),
          }}
        />
        <ConditionalOptions
          show={s.resolved_order === "label"}
          invalid={issue?.field === "resolved_order_label"}
        >
          <TextSetting name="resolved_order_label" label={t("blockOptions.resolvedLabel")} />
        </ConditionalOptions>
        <Choice
          name="resolved_style"
          label={t("blockOptions.resolvedStyle")}
          fallback="strike"
          options={{
            strike: t("blockOptions.strike"),
            emoji: t("blockOptions.emoji"),
          }}
        />
      </ConditionalOptions>
      <TemplateOption line />
      <Exclusions />
    </>
  );
}
