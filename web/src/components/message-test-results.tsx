// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { TFunction } from "i18next";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import type {
  MessageProfileDraft,
  MessageTestCleanup,
  MessageTestCleanupInput,
  MessageTestOperation,
  MessageTestSession,
  MessageTestSlot,
} from "../api/gen/model";
import {
  latestOperation,
  nextIntent,
  operationInput,
  sameDraft,
  type Submissions,
  type TestRequest,
  threadAvailable,
} from "../lib/message-test-operations";
import { testKey } from "../lib/message-test-session";
import { threadEventOptions } from "./message-thread-sample";
import { Button } from "./ui/button";

interface ResultsProps {
  session: MessageTestSession;
  editor: string;
  draft: MessageProfileDraft;
  current: boolean;
  reply?: string;
  submissions: Submissions;
  lost?: TestRequest;
  needsDraft?: boolean;
  cleanup?: MessageTestCleanupInput;
  emptyCleanup?: MessageTestCleanup;
  submit: (input: TestRequest) => void;
  review: () => Promise<void>;
  reviewed: boolean;
  cancel: () => void;
}

function slotName(t: TFunction, slot: MessageTestSlot) {
  return slot === "root"
    ? t("messageTests.root")
    : (threadEventOptions(t).find(([event]) => event === slot)?.[1] ?? slot);
}

function OperationResult({ operation }: { operation: MessageTestOperation }) {
  const { t } = useTranslation();
  const status = {
    accepted: t("messageTests.accepted"),
    started: t("messageTests.started"),
    succeeded: t("messageTests.succeeded"),
    failed: t("messageTests.failed"),
    unknown: t("messageTests.unknown"),
  };
  const reason = {
    unsupported: t("messageTests.unsupported"),
    edit_window_closed: t("messageTests.editWindow"),
    gone: t("messageTests.gone"),
    target_changed: t("messageTests.targetChanged"),
    access_denied: t("messageTests.accessDenied"),
    unavailable: t("messageTests.serviceUnavailable"),
    rate_limited: t("messageTests.rateLimited"),
    refused: t("messageTests.refused"),
    outcome_unknown: t("messageTests.unconfirmed"),
  };
  return (
    <div
      className="grid gap-1 rounded-md bg-muted/60 p-2 text-xs"
      data-testid="editor-test-operation"
    >
      <p className="font-medium">
        {slotName(t, operation.slot)} ·{" "}
        {t("messageTests.version", {
          generation: operation.root_generation,
          revision: operation.slot_revision,
        })}
      </p>
      <p>
        {status[operation.state]} {operation.reason && reason[operation.reason]}
      </p>
      {(operation.state === "unknown" || operation.duplicate_risk) && (
        <p className="font-medium">{t("messageTests.duplicate")}</p>
      )}
    </div>
  );
}

function CleanupResults({
  cleanup,
  channel,
}: {
  cleanup: MessageTestCleanup;
  channel: MessageTestSession["target"]["channel"];
}) {
  const { t } = useTranslation();
  const states = {
    pending: t("messageTests.pending"),
    accepted: t("messageTests.accepted"),
    started: t("messageTests.started"),
    removed: t("messageTests.removed"),
    absent: t("messageTests.absent"),
    removed_or_absent: t("messageTests.removedOrAbsent"),
    unsupported: t("messageTests.cannotRemove"),
    inaccessible: t("messageTests.accessDenied"),
    retryable: t("messageTests.retryable"),
    unknown: t("messageTests.removalUnknown"),
  };
  return (
    <div className="grid gap-2 text-xs" data-testid="editor-test-cleanup">
      <h4 className="font-semibold">{t("messageTests.cleanupStatus")}</h4>
      <ol className="grid gap-1">
        {cleanup.items.map((item) => (
          <li
            key={[item.root_generation, item.slot, item.slot_revision, item.discussion_copy].join(
              "/",
            )}
            className="grid gap-1 rounded-md bg-muted/60 p-2"
          >
            <span className="font-medium">
              {item.discussion_copy ? t("messageTests.copy") : slotName(t, item.slot)} ·{" "}
              {t("messageTests.version", {
                generation: item.root_generation,
                revision: item.slot_revision,
              })}
              {!item.current && <> · {t("messageTests.earlier")}</>}
            </span>
            {item.state === "unsupported" && item.slot === "root" && channel === "mattermost"
              ? t("messageTests.mattermostKept")
              : states[item.state]}
          </li>
        ))}
      </ol>
      <p>
        {cleanup.remaining_count === 0
          ? t("messageTests.allProcessed")
          : t("messageTests.left", { count: cleanup.remaining_count })}
      </p>
      <p>
        {cleanup.unlocated_count === 0
          ? t("messageTests.allLocated")
          : t("messageTests.unlocated", { count: cleanup.unlocated_count })}
      </p>
    </div>
  );
}

function SlotAction({
  slot,
  session,
  editor,
  draft,
  submissions,
  submit,
  confirm,
  select,
}: ResultsProps & {
  slot: MessageTestSlot;
  confirm: boolean;
  select: (slot?: MessageTestSlot) => void;
}) {
  const { t } = useTranslation();
  const previous = submissions[slot];
  const last = latestOperation(session, slot);
  const name = slotName(t, slot);
  const intent = nextIntent(session, draft, slot, previous);
  if (!intent) return last?.replacement_available ? <p>{t("messageTests.draftRequired")}</p> : null;
  const request = () => {
    const input = operationInput(session, editor, draft, slot, intent, previous);
    if (input) submit(input);
  };
  if (intent === "replace" && confirm) {
    return (
      <div
        role="group"
        aria-label={t("messageTests.reviewReplacement", { name })}
        className="grid gap-2 rounded-md border border-amber-500/60 p-3"
      >
        <p>{t("messageTests.replaceRisk", { name })}</p>
        <Button type="button" onClick={request}>
          {t("messageTests.sendNew", { name })}
        </Button>
        <Button type="button" variant="outline" onClick={() => select()}>
          {t("common.cancel")}
        </Button>
      </div>
    );
  }
  return (
    <Button
      type="button"
      variant={intent === "replace" ? "outline" : "default"}
      onClick={intent === "replace" ? () => select(slot) : request}
    >
      {intent === "replace"
        ? t("messageTests.reviewReplacement", { name })
        : intent === "update"
          ? t("messageTests.update", { name })
          : t("messageTests.send", { name })}
    </Button>
  );
}

function CleanupControls({ session, editor, submit, reviewed, review, cancel }: ResultsProps) {
  const { t } = useTranslation();
  return reviewed ? (
    <div className="grid gap-2 rounded-md border p-3">
      <p>{t("messageTests.cleanupWarning")}</p>
      {session.target.channel === "mattermost" && <p>{t("messageTests.mattermost")}</p>}
      {session.target.channel === "telegram" && <p>{t("messageTests.telegram")}</p>}
      <Button
        type="button"
        variant="destructive"
        onClick={() =>
          submit({
            editor_id: editor,
            operation_key: testKey(),
            cleanup_revision: session.cleanup_revision,
          })
        }
      >
        {t("messageTests.remove")}
      </Button>
      <Button type="button" variant="outline" onClick={cancel}>
        {t("common.cancel")}
      </Button>
    </div>
  ) : (
    <Button type="button" variant="outline" onClick={() => void review()}>
      {t("messageTests.reviewCleanup")}
    </Button>
  );
}

function RepeatAction({ input, submit }: { input: TestRequest; submit: ResultsProps["submit"] }) {
  const { t } = useTranslation();
  const [confirm, setConfirm] = useState(false);
  if ("slot" in input && input.intent === "replace") {
    const name = slotName(t, input.slot);
    if (!confirm)
      return (
        <Button type="button" onClick={() => setConfirm(true)}>
          {t("messageTests.reviewReplacement", { name })}
        </Button>
      );
    return (
      <>
        <p>{t("messageTests.replaceRisk", { name })}</p>
        <Button type="button" onClick={() => submit(input)}>
          {t("messageTests.repeat")}
        </Button>
        <Button type="button" variant="outline" onClick={() => setConfirm(false)}>
          {t("common.cancel")}
        </Button>
      </>
    );
  }
  return (
    <Button type="button" onClick={() => submit(input)}>
      {"draft" in input ? t("messageTests.repeat") : t("messageTests.repeatCleanup")}
    </Button>
  );
}

function Actions(props: ResultsProps & { operations: MessageTestOperation[] }) {
  const { t } = useTranslation();
  const [confirm, select] = useState<MessageTestSlot>();
  const { session, current, draft, reply, lost, submit, operations, cleanup, submissions } = props;
  const interrupted = operations.find((operation) => operation.state === "accepted");
  const removals = session.cleanup?.items ?? [];
  const started =
    operations.some((operation) => operation.state === "started") ||
    removals.some((item) => item.state === "started");
  const pendingCleanup = removals.some((item) => item.state === "accepted");
  const previous = interrupted && submissions[interrupted.slot];
  const repeat = pendingCleanup
    ? cleanup
    : (lost ?? (previous?.id === interrupted?.id ? previous?.input : undefined));
  if (props.needsDraft || repeat || started || interrupted || pendingCleanup) {
    // A lost send needs its original preview for replay only. Cleanup uses
    // the session's confirmed addresses and a separately reviewed revision.
    const canClean =
      !started &&
      !interrupted &&
      !pendingCleanup &&
      session.known_message_count > 0 &&
      (props.needsDraft || (lost && "slot" in lost));
    if (canClean && props.reviewed) return <CleanupControls {...props} />;
    const canRepeat = repeat && (!("draft" in repeat) || (current && sameDraft(repeat, draft)));
    return (
      <>
        {lost && <p role="alert">{t("messageTests.lost")}</p>}
        {props.needsDraft ? (
          <p>{canClean ? t("messageTests.repeatDraft") : t("messageTests.draftRequired")}</p>
        ) : started || !repeat ? (
          <p>{t("messageTests.checkProgress")}</p>
        ) : canRepeat ? (
          <RepeatAction input={repeat} submit={submit} />
        ) : (
          <p>{t("messageTests.draftRequired")}</p>
        )}
        {canClean && <CleanupControls {...props} />}
      </>
    );
  }

  const event = draft.simulation?.event;
  const canSend = current && !props.reviewed;
  return (
    <>
      {canSend && (
        <>
          <SlotAction {...props} slot="root" select={select} confirm={confirm === "root"} />
          {draft.source &&
            event &&
            event === reply &&
            (session.root_revision === 0 ? (
              <p>{t("messageTests.rootRequired")}</p>
            ) : (
              threadAvailable(session) && (
                <SlotAction {...props} slot={event} select={select} confirm={confirm === event} />
              )
            ))}
        </>
      )}
      <CleanupControls {...props} />
    </>
  );
}

export function MessageTestResults(props: ResultsProps) {
  const { t } = useTranslation();
  const { session } = props;
  const cleanup = session.cleanup ?? props.emptyCleanup;
  const operations = [
    ...(session.last_operation ? [session.last_operation] : []),
    ...(session.reply_operations ?? []),
  ];
  return (
    <div className="grid min-w-0 gap-2 [&_button]:h-auto [&_button]:min-h-8 [&_button]:py-1.5 [&_button]:whitespace-normal">
      <div role="status" className="grid gap-3" data-testid="editor-test-results">
        {operations.length > 0 && (
          <div className="grid gap-1 text-xs">
            <h4 className="mb-1 font-semibold">{t("messageTests.history")}</h4>
            {operations.map((operation) => (
              <OperationResult key={operation.id} operation={operation} />
            ))}
          </div>
        )}
        {cleanup && <CleanupResults cleanup={cleanup} channel={session.target.channel} />}
      </div>
      <Actions
        {...props}
        operations={operations}
        key={JSON.stringify([
          props.current,
          props.draft,
          props.reply,
          operations,
          session.cleanup_revision,
        ])}
      />
    </div>
  );
}
