// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useTranslation } from "react-i18next";

import type { BlockSource, MessageProfilePreview } from "../api/gen/model";
import type { LayerEditor } from "../lib/message-profile-layers";
import type { EditorDraft, Settings } from "../lib/message-profile-state";
import type { BlockIssue } from "../lib/message-profile-validation";
import { MessageAlertOptions } from "./message-alert-options";
import { ConditionalOptions, Controls, Flag } from "./message-block-controls";
import { ThreadLinkOptions } from "./message-link-options";
import { Button } from "./ui/button";
import { Label } from "./ui/label";

export function MessageThreadStyle({
  editor,
  disabled,
  editable,
  preview,
  issue,
  notice,
  setNotice,
  onChange,
}: {
  editor: LayerEditor;
  onChange: (draft: EditorDraft) => void;
  disabled: boolean;
  editable: boolean;
  preview?: MessageProfilePreview;
  issue?: BlockIssue;
  notice?: string;
  setNotice?: (notice?: string) => void;
}) {
  const { t } = useTranslation();
  const { thread, alerts, links, current, layer } = editor;
  const change = (patch?: Settings) => onChange(editor.changeThread(patch));
  const inherited = !Object.keys(current?.thread ?? {}).some(
    (key) => !current?.reset_thread?.includes(key),
  );
  // thread_sources includes the inherited Alerts settings. Pin ownership is
  // determined by the explicit Thread settings, even on the same layer.
  const id = alerts?.id ?? "thread";
  const block = { id, kind: "alerts", settings: thread.settings };
  const alertSources = editor.sources.find((item) => item.id === alerts?.id)?.settings;
  const linkSources = editor.sources.find((item) => item.id === links?.id)?.settings;
  const inheritedSources = { ...alertSources };
  delete inheritedSources.enabled;
  if (linkSources?.placement) inheritedSources.placement = linkSources.placement;
  if (linkSources?.enabled) inheritedSources.links_enabled = linkSources.enabled;
  const source: BlockSource = { id, presence: layer, position: layer, settings: thread.sources };
  return (
    <fieldset
      className="grid min-w-0 gap-4 text-sm wrap-anywhere"
      disabled={disabled}
      data-testid="thread-settings"
    >
      <div className="grid gap-1">
        <h3 className="font-semibold text-primary">{t("blockOptions.thread")}</h3>
        <p className="text-xs text-muted-foreground">
          {inherited ? t("profileLayers.inherit") : t("profileLayers.separate")}
        </p>
      </div>
      {editable && !inherited && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-auto max-w-full whitespace-normal"
          onClick={() => change()}
        >
          {t("profileLayers.resetThread")}
        </Button>
      )}
      {(setNotice || notice !== undefined) && (
        <div className="grid min-w-0 gap-1">
          <Label htmlFor="thread-notice">{t("routes.message.ackTimeoutNotice")}</Label>
          <textarea
            id="thread-notice"
            rows={3}
            className="min-w-0 rounded-md border border-input px-2 py-1"
            value={notice ?? ""}
            readOnly={!setNotice}
            onChange={(event) => setNotice?.(event.target.value || undefined)}
          />
          <p className="text-xs text-muted-foreground">{t("profileLayers.noticeHint")}</p>
        </div>
      )}
      <Controls.Provider
        value={{
          block,
          source,
          inherited: inheritedSources,
          layer,
          preview: preview && { ...block, settings: preview.thread },
          previewSource: preview && { ...source, settings: preview.thread_sources },
          issue: issue?.thread ? issue : undefined,
          change: editable ? change : undefined,
        }}
      >
        {alerts ? (
          <Flag name="enabled" fallback={true} label={t("profileLayers.showRows")} />
        ) : (
          <p className="text-xs text-muted-foreground">{t("profileLayers.missingAlerts")}</p>
        )}
        {links ? (
          <ThreadLinkOptions links={links} />
        ) : (
          <p className="text-xs text-muted-foreground">{t("profileLayers.missingLinks")}</p>
        )}
        <ConditionalOptions
          show={!!alerts && thread.settings.enabled !== false}
          invalid={!!issue?.thread}
        >
          <MessageAlertOptions />
        </ConditionalOptions>
      </Controls.Provider>
    </fieldset>
  );
}
