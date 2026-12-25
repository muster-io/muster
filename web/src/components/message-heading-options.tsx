// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useTranslation } from "react-i18next";

import { Choice, Flag, NumberSetting, TextSetting, useControls } from "./message-block-controls";

export function TemplateOption({ line = false }: { line?: boolean }) {
  const { t } = useTranslation();
  return (
    <TextSetting
      name="template"
      label={line ? t("blockOptions.alertTemplate") : t("blockOptions.template")}
      multiline
      help={line ? t("blockOptions.lineHelp") : t("blockOptions.templateHelp")}
    />
  );
}

export function Differences({ annotations = false }: { annotations?: boolean }) {
  const { t } = useTranslation();
  return (
    <Choice
      name="differences"
      label={t("blockOptions.differences")}
      fallback={annotations ? "per_alert" : "first"}
      options={{
        first: t("blockOptions.first"),
        per_alert: t("blockOptions.perAlert"),
        unique: t("blockOptions.unique"),
        hide: t("blockOptions.hide"),
      }}
    />
  );
}

export function MessageHeadingOptions() {
  const { t } = useTranslation();
  const { block } = useControls();
  const custom = block.settings.template !== undefined;
  if (block.kind === "heading")
    return (
      <>
        <p className="text-xs text-muted-foreground">{t("blockOptions.headingHelp")}</p>
        <Flag name="show_number" label={t("blockOptions.number")} fallback={true} />
        {!custom && <Flag name="show_title" label={t("blockOptions.title")} fallback={true} />}
        <TemplateOption />
      </>
    );
  if (block.kind === "custom_text")
    return (
      <>
        <Choice
          name="format"
          label={t("blockOptions.textFormat")}
          fallback="plain"
          options={{
            plain: t("blockOptions.plain"),
            markdown: t("blockOptions.markdown"),
            html: t("blockOptions.html"),
            mrkdwn: t("blockOptions.mrkdwn"),
            commonmark: t("blockOptions.commonmark"),
          }}
          help={t("blockOptions.formatHelp")}
        />
        {!custom && (block.settings.format ?? "plain") === "plain" && (
          <TextSetting name="text" label={t("blockOptions.text")} multiline />
        )}
        <TemplateOption />
      </>
    );
  return (
    <>
      {!custom && (
        <TextSetting name="source" label={t("blockOptions.annotation")} fallback={block.kind} />
      )}
      {/* Format A checks per-Alert Description even when a template supplies the text. */}
      {(!custom || block.kind === "description") && <Differences />}
      <Flag name="bold" label={t("blockOptions.bold")} fallback={false} />
      <NumberSetting
        name="limit"
        label={t("blockOptions.characters")}
        help={t("blockOptions.characterHelp")}
      />
      <TemplateOption />
    </>
  );
}
