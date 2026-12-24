// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useId } from "react";
import { useTranslation } from "react-i18next";

import type { MessageBlock, MessageProfileDocument } from "../api/gen/model";
import { availableKinds } from "../lib/message-profile-state";
import { blockName, newMessageBlock } from "../lib/message-profiles";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

export function MessageBlockActions({
  document,
  onAdd,
}: {
  document: MessageProfileDocument;
  onAdd: (block: MessageBlock) => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  return (
    <NativeSelect
      className="mb-3 w-full min-w-0"
      id={id}
      aria-label={t("blockOptions.add")}
      value=""
      onChange={(event) => onAdd(newMessageBlock(event.target.value))}
    >
      <NativeSelectOption value="" disabled>
        {t("blockOptions.add")}
      </NativeSelectOption>
      {availableKinds(document).map((kind) => (
        <NativeSelectOption key={kind} value={kind}>
          {blockName(t, { kind, id: "", settings: {} })}
        </NativeSelectOption>
      ))}
    </NativeSelect>
  );
}
