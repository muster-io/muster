// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { Trash2Icon } from "lucide-react";
import { useTranslation } from "react-i18next";

import { movable } from "../lib/message-profile-state";
import { blockName } from "../lib/message-profiles";
import { MessageAlertOptions } from "./message-alert-options";
import {
  type BlockControls,
  Choice,
  ConditionalOptions,
  Controls,
  Flag,
  useControls,
} from "./message-block-controls";
import { sourceName } from "../lib/message-profile-validation";
import { MessageBlockFields } from "./message-block-fields";
import { MessageHeadingOptions } from "./message-heading-options";
import { MessageLabelOptions } from "./message-label-options";
import { MessageLinkOptions } from "./message-link-options";
import { Button } from "./ui/button";

function BlockOptions() {
  const { block } = useControls();
  switch (block.kind) {
    case "heading":
    case "summary":
    case "description":
    case "custom_text":
      return <MessageHeadingOptions />;
    case "labels":
    case "annotations":
      return <MessageLabelOptions />;
    case "information":
    case "service":
      return <MessageBlockFields service={block.kind === "service"} />;
    case "alerts":
      return <MessageAlertOptions />;
    case "links":
      return <MessageLinkOptions />;
    default:
      return null;
  }
}

function Priority() {
  const { t } = useTranslation();
  const { block } = useControls();
  if (!movable(block) || block.kind === "links") return null;
  return (
    <Choice
      name="priority"
      label={t("blockOptions.priority")}
      fallback="normal"
      options={{
        low: t("blockOptions.low"),
        normal: t("blockOptions.normal"),
        high: t("blockOptions.high"),
      }}
      help={t("blockOptions.priorityHelp")}
    />
  );
}

export function MessageBlockProperties({
  disabled,
  onRemove,
  referenced,
  saveFirst,
  ...controls
}: BlockControls & {
  disabled?: boolean;
  referenced?: boolean;
  saveFirst?: boolean;
  onRemove?: () => void;
}) {
  const { t } = useTranslation();
  const { block, source, change, issue, preview, previewSource } = controls;
  const { kind } = block;
  const visible = block.settings.enabled !== false;
  const origin = controls.previewSource ?? source;
  return (
    <div
      className="flex min-w-0 flex-col gap-3 text-sm wrap-anywhere"
      data-testid="block-properties"
    >
      <div>
        <h3 className="font-semibold text-primary">{blockName(t, block)}</h3>
        <code className="text-xs text-muted-foreground">{block.id}</code>
      </div>
      <dl className="grid min-w-0 gap-1 rounded-lg bg-muted/60 p-3 text-xs">
        <div className="flex flex-wrap justify-between gap-x-2">
          <dt className="text-muted-foreground">{t("profileEditor.addedIn")}</dt>
          <dd>{sourceName(t, origin.presence)}</dd>
        </div>
        <div className="flex flex-wrap justify-between gap-x-2">
          <dt className="text-muted-foreground">{t("profileEditor.orderedIn")}</dt>
          <dd>{sourceName(t, origin.position)}</dd>
        </div>
      </dl>
      <Controls.Provider value={controls}>
        <fieldset disabled={disabled} className="grid min-w-0 gap-4">
          {change && <p className="text-xs text-muted-foreground">{t("blockOptions.pinHelp")}</p>}
          {kind !== "heading" && (
            <Flag
              name="enabled"
              fallback={true}
              label={t("blockOptions.visible")}
              help={kind === "buttons" ? t("blockOptions.buttonsHelp") : undefined}
            />
          )}
          <ConditionalOptions show={visible} invalid={!!issue}>
            <BlockOptions />
          </ConditionalOptions>
          {visible && <Priority />}
          {!visible &&
            preview &&
            previewSource &&
            preview.settings.enabled !== false &&
            kind !== "buttons" && (
              <Controls.Provider
                value={{
                  block: preview,
                  source: previewSource,
                  layer: controls.layer,
                  canReadRules: controls.canReadRules,
                }}
              >
                <section
                  className="grid min-w-0 gap-3 border-t pt-3"
                  data-testid="effective-settings"
                >
                  <h4 className="font-semibold">{t("blockOptions.effective")}</h4>
                  <BlockOptions />
                  <Priority />
                </section>
              </Controls.Provider>
            )}
          {change && onRemove && kind !== "heading" && (
            <div className="grid min-w-0 gap-1 border-t pt-3">
              <Button
                type="button"
                variant="outline"
                disabled={referenced || saveFirst}
                onClick={onRemove}
              >
                <Trash2Icon aria-hidden />
                {t("blockOptions.removeBlock")}
              </Button>
              {referenced && (
                <p className="text-xs text-muted-foreground">{t("blockOptions.inUse")}</p>
              )}
              {saveFirst && (
                <p className="text-xs text-muted-foreground">{t("profileImpact.saveFirst")}</p>
              )}
            </div>
          )}
        </fieldset>
      </Controls.Provider>
    </div>
  );
}
