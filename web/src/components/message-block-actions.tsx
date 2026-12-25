// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useId } from "react";
import { useTranslation } from "react-i18next";

import type { MessageBlock } from "../api/gen/model";
import { blockName, newMessageBlock } from "../lib/message-profiles";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

export function MessageBlockActions({
  kinds,
  onAdd,
}: {
  kinds: string[];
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
      {kinds.map((kind) => (
        <NativeSelectOption key={kind} value={kind}>
          {blockName(t, { kind, id: "", settings: {} })}
        </NativeSelectOption>
      ))}
    </NativeSelect>
  );
}
