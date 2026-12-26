// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useState } from "react";
import { useTranslation } from "react-i18next";

import type { MessageTestTarget } from "../api/gen/model";
import { Button } from "./ui/button";
import { Label } from "./ui/label";

export function TestAddress({ target }: { target: MessageTestTarget }) {
  const { t } = useTranslation();
  const fields = [
    [t("messageTests.connection"), target.connection_id],
    [t("messageTests.team"), target.team_id],
    [t("messageTests.address"), target.chat_id, target.chat_name],
    [t("messageTests.discussion"), target.discussion_chat_id, target.discussion_name],
  ];
  return (
    <div className="grid min-w-0 gap-1 wrap-anywhere" data-testid="editor-test-address">
      <p className="font-medium">
        {target.is_test
          ? t("messageTests.marked", { name: target.destination_name })
          : target.destination_name}
      </p>
      <dl className="grid grid-cols-[fit-content(42%)_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
        {fields.map(([label, id, name]) =>
          id ? (
            <div className="contents" key={label}>
              <dt className="text-muted-foreground">{label}</dt>
              <dd>
                {name && <bdi>{name} · </bdi>}
                <code>{id}</code>
              </dd>
            </div>
          ) : null,
        )}
      </dl>
    </div>
  );
}

interface Props {
  target: MessageTestTarget;
  busy: boolean;
  onOpen: (acknowledged: boolean) => void;
}

export function TestTarget({ target, busy, onOpen }: Props) {
  // The proof binds the actor, editor, both revisions, actual addresses and capabilities.
  return (
    <>
      <TestAddress target={target} />
      <Consent key={target.confirmation} target={target} busy={busy} onOpen={onOpen} />
    </>
  );
}

function Consent({ target, busy, onOpen }: Props) {
  const { t } = useTranslation();
  const [accepted, setAccepted] = useState(false);
  return (
    <>
      {target.confirmation_required && (
        <div className="grid gap-2 rounded-md border border-amber-500/60 p-3">
          <p className="font-medium">{t("messageTests.ordinary")}</p>
          <Label className="items-start leading-snug">
            <input
              type="checkbox"
              checked={accepted}
              disabled={busy}
              onChange={(e) => setAccepted(e.target.checked)}
              className="mt-0.5 size-4 shrink-0 accent-primary"
            />
            {t("messageTests.acknowledge")}
          </Label>
        </div>
      )}
      <Button
        type="button"
        variant="outline"
        disabled={busy || (target.confirmation_required && !accepted)}
        onClick={() => onOpen(target.confirmation_required && accepted)}
      >
        {t("messageTests.open")}
      </Button>
    </>
  );
}
