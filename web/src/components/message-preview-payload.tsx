// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import type { MessagePreviewTechnical, MessageProfilePreviewFormat } from "../api/gen/model";
import { bridgeView, downloadPayload } from "../lib/message-payload";
import { MessageBridgePreview, MissingLayout } from "./message-bridge-preview";
import { Button } from "./ui/button";

interface Props {
  technical: MessagePreviewTechnical;
  format: MessageProfilePreviewFormat;
  reply: boolean;
}

function Source({ label, text }: { label: string; text: string }) {
  return (
    <pre
      tabIndex={0}
      aria-label={label}
      className="min-w-0 max-h-72 overflow-auto rounded-md bg-muted p-2 text-xs wrap-anywhere whitespace-pre-wrap focus-visible:outline-2"
      data-testid="technical-text"
    >
      {text}
    </pre>
  );
}

function Payload({ technical, format, reply }: Props) {
  const { t } = useTranslation();
  const [copy, setCopy] = useState<{
    input: MessagePreviewTechnical;
    status: "pending" | "copied" | "failed";
  }>();
  const status = copy?.input === technical ? copy.status : undefined;
  const json = useMemo(() => JSON.stringify(technical.payload, null, 2), [technical.payload]);
  const write = async () => {
    setCopy({ input: technical, status: "pending" });
    try {
      await navigator.clipboard.writeText(json);
      setCopy({ input: technical, status: "copied" });
    } catch {
      setCopy({ input: technical, status: "failed" });
    }
  };
  return (
    <>
      <p className="text-xs text-muted-foreground">{t("messagePayload.hint")}</p>
      <div className="flex min-w-0 flex-wrap gap-2">
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={status === "pending"}
          onClick={write}
          data-testid="copy-payload"
        >
          {t("messagePayload.copy")}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => downloadPayload(json, format, reply)}
          data-testid="download-payload"
        >
          {t("messagePayload.download")}
        </Button>
      </div>
      <div aria-live="polite" className="text-xs empty:hidden">
        {status === "copied" && t("messagePayload.copied")}
        {status === "failed" && t("messagePayload.failed")}
      </div>
      <Source label={t("messagePayload.payload")} text={json} />
    </>
  );
}

type View = "visual" | "body" | "layout" | "payload";

export function MessagePreviewPayload(props: Props) {
  const { t } = useTranslation();
  const [open, setOpen] = useState<View>();
  const panelId = useId();
  const { technical, format, reply } = props;
  const bridge = format === "commonmark";
  const view = bridge && open && open !== "payload" ? bridgeView(technical, reply) : undefined;
  const labels = {
    visual: t("messagePayload.visual"),
    body: t("messagePayload.body"),
    layout: t("messagePayload.layout"),
    payload: t("messagePayload.payload"),
  };
  const choices: View[] = bridge ? ["visual", "body", "layout", "payload"] : ["payload"];
  return (
    <div className="grid min-w-0 gap-2 wrap-anywhere" data-testid="technical-views">
      <div
        role="group"
        aria-label={reply ? t("messagePayload.reply") : t("messagePayload.root")}
        className="flex min-w-0 flex-wrap gap-1"
      >
        {choices.map((name) => (
          <Button
            key={name}
            type="button"
            size="sm"
            variant={open === name ? "secondary" : "outline"}
            aria-expanded={open === name}
            aria-controls={panelId}
            data-testid={`show-${name}`}
            onClick={() => setOpen(open === name ? undefined : name)}
          >
            {labels[name]}
          </Button>
        ))}
      </div>
      <div id={panelId} hidden={!open} className="min-w-0">
        <div className="grid min-w-0 gap-2">
          {open === "payload" && <Payload {...props} />}
          {open === "visual" && view && <MessageBridgePreview view={view} />}
          {open === "body" &&
            view &&
            (view.body ? (
              <Source label={labels.body} text={view.body} />
            ) : (
              <p>{t("messagePayload.emptyBody")}</p>
            ))}
          {open === "layout" &&
            view &&
            (view.blocks ? (
              <Source
                label={labels.layout}
                text={JSON.stringify(technical.payload.layout, null, 2)}
              />
            ) : (
              <p data-testid="layout-reason">
                <MissingLayout reason={view.reason} />
              </p>
            ))}
        </div>
      </div>
    </div>
  );
}
