// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { onlineManager, useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";

import {
  cleanupMessageTests,
  createMessageTestOperation,
  getMessageTestOperation,
  getMessageTestSession,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import type {
  MessageProfileDraft,
  MessageTestCleanup,
  MessageTestCleanupInput,
  MessageTestOperationInput,
  MessageTestSession,
  MessageTestSlot,
} from "../api/gen/model";
import { isApiError } from "./api";
import {
  checkDestination,
  checkParents,
  DestinationChanged,
  type Parents,
  ProfileOffline,
  useProfileCheck,
} from "./message-profile-requests";
import { profileUnsupported } from "./message-profiles";
import { type EditorTab, type TestRecovery, testKey } from "./message-test-session";

type Slot = MessageTestSlot;
type Session = MessageTestSession;
export type TestRequest = MessageTestOperationInput | MessageTestCleanupInput;
interface Submission {
  input: MessageTestOperationInput;
  id: string;
}
export type Submissions = Partial<Record<Slot, Submission>>;

export function latestOperation(session: Session, slot: Slot) {
  return slot === "root"
    ? session.last_operation
    : session.reply_operations?.find(
        (op) => op.slot === slot && op.root_generation === session.root_generation,
      );
}

function revision(session: Session, slot: Slot) {
  return slot === "root"
    ? session.root_revision
    : (latestOperation(session, slot)?.slot_revision ?? 0);
}

// The send history is immutable across cleanup. Only an untouched, current
// address can still be used. Telegram's automatic copy has its own revision.
function usable(session: Session, slot: Slot, copy = false) {
  if (revision(session, slot) === 0) return false;
  if (!session.cleanup) return true;
  return session.cleanup.items.some(
    (item) =>
      item.current &&
      item.root_generation === session.root_generation &&
      item.slot === slot &&
      item.slot_revision === (copy ? 1 : revision(session, slot)) &&
      item.discussion_copy === copy &&
      item.state === "pending",
  );
}

export function threadAvailable(session: Session) {
  return (
    session.root_generation > 0 &&
    usable(session, "root") &&
    (session.target.channel !== "telegram" || usable(session, "root", true))
  );
}

export function sameDraft(input: MessageTestOperationInput, draft: MessageProfileDraft) {
  return JSON.stringify(input.draft) === JSON.stringify(draft);
}

export function nextIntent(
  session: Session,
  draft: MessageProfileDraft,
  slot: Slot,
  previous?: Submission,
) {
  const { target } = session;
  if (
    draft.destination_id !== target.destination_id ||
    !draft.destination_etag ||
    draft.destination_etag !== target.destination_etag ||
    draft.channel !== target.channel
  )
    return undefined;
  if (
    slot !== "root" &&
    (!draft.source ||
      draft.simulation?.event !== slot ||
      !target.capabilities.reply ||
      !threadAvailable(session))
  )
    return undefined;
  const operation = latestOperation(session, slot);
  const version = revision(session, slot);
  if (version > 0 && !usable(session, slot)) return undefined;
  if (operation) {
    if (
      operation.session_id !== session.id ||
      operation.slot !== slot ||
      operation.root_generation !== session.root_generation ||
      operation.slot_revision !== version ||
      operation.state === "accepted" ||
      operation.state === "started"
    )
      return undefined;
    if (operation.replacement_available) {
      if (
        (operation.state === "failed" || operation.state === "unknown") &&
        previous?.id === operation.id &&
        previous.input.slot === slot &&
        previous.input.root_generation === session.root_generation &&
        previous.input.slot_revision === version &&
        sameDraft(previous.input, draft)
      )
        return "replace";
      return undefined;
    }
    if (
      operation.state === "unknown" ||
      operation.duplicate_risk ||
      (operation.state === "failed" && operation.intent === "replace")
    )
      return undefined;
  }
  // Request an update even if the capability probe predicted a refusal.
  // Only a recorded operation can authorize a replacement.
  if (version > 0) return "update";
  if (slot === "root" && (session.root_generation !== 0 || !target.capabilities.publish))
    return undefined;
  return "create";
}

export function operationInput(
  session: Session,
  editor: string,
  draft: MessageProfileDraft,
  slot: Slot,
  intent: MessageTestOperationInput["intent"],
  previous?: Submission,
): MessageTestOperationInput | undefined {
  if (nextIntent(session, draft, slot, previous) !== intent) return undefined;
  return {
    editor_id: editor,
    operation_key: testKey(),
    root_generation: session.root_generation,
    slot,
    slot_revision: revision(session, slot),
    intent,
    draft,
    ...(intent === "replace" && {
      replaces_operation_id: previous?.id,
      acknowledge_duplicate: true,
    }),
  };
}

// A lost browser response does not tell us whether the server even accepted
// this key. Read the slot, then its MT if known. A changed slot alone never
// proves that the other request was ours. Only the original POST can do that.
async function readSession(id: string, editor_id: string, signal: AbortSignal, lostSlot?: Slot) {
  const options = { signal, cache: "no-store" } as const;
  const load = async () => {
    const session = await getMessageTestSession(id, { editor_id }, options);
    signal.throwIfAborted();
    if (session.id !== id) throw new DestinationChanged();
    return session;
  };
  const session = await load();
  const operations = [session.last_operation, ...(session.reply_operations ?? [])];
  for (const operation of operations) {
    if (
      !operation ||
      !(
        operation.state === "started" ||
        operation.state === "accepted" ||
        lostSlot === operation.slot
      )
    )
      continue;
    const result = await getMessageTestOperation(id, operation.id, { editor_id }, options);
    signal.throwIfAborted();
    if (result.id !== operation.id || result.session_id !== id) throw new DestinationChanged();
    if (result.state !== operation.state) return load();
  }
  return session;
}

interface Write {
  signal: AbortSignal;
  input: TestRequest;
}

// A request can be interrupted after acceptance and before the messenger
// call. The slot GET tells us when the original key can still make progress.
// Keep raw input only in memory if this browser cannot fingerprint it.
type MessageRecord = TestRecovery["messages"][number] & { memory?: MessageProfileDraft };
interface History extends TestRecovery {
  messages: MessageRecord[];
}

async function fingerprint(value: string) {
  if (!crypto.subtle) return "";
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, "0")).join("");
}

function useFingerprint(value: string | undefined) {
  const [computed, setComputed] = useState<{ value: string; digest: string }>();
  useEffect(() => {
    if (!value) return undefined;
    let active = true;
    void fingerprint(value).then((digest) => {
      if (active) setComputed({ value, digest });
    });
    return () => {
      active = false;
    };
  }, [value]);
  return computed && computed.value === value ? computed.digest : undefined;
}

function recover(
  history: History,
  session: Session | undefined,
  editor_id: string,
  draft: MessageProfileDraft,
  digest: string | undefined,
) {
  const submissions: Submissions = {};
  let lost: TestRequest | undefined;
  let needsDraft = false;
  const removal = history.cleanup;
  const cleanup = removal && {
    editor_id,
    operation_key: removal.operation_key,
    cleanup_revision: removal.cleanup_revision,
  };
  if (removal?.phase === "sent") lost = cleanup;
  if (session) {
    for (const saved of history.messages) {
      const {
        id,
        operation_key,
        slot,
        intent,
        root_generation,
        slot_revision,
        replaces_operation_id,
      } = saved;
      const latest = latestOperation(session, slot);
      const accepted =
        latest?.state === "accepted" &&
        latest.intent === intent &&
        latest.root_generation === root_generation &&
        latest.slot_revision === slot_revision &&
        (!id || latest.id === id);
      const matches = saved.memory
        ? JSON.stringify(saved.memory) === JSON.stringify(draft)
        : !!digest && saved.fingerprint === digest;
      if (!matches) {
        if (saved.phase === "sent" || accepted) needsDraft = true;
        continue;
      }
      const input: MessageTestOperationInput = {
        editor_id,
        operation_key,
        root_generation,
        slot,
        slot_revision,
        intent,
        draft,
        ...(intent === "replace" && { replaces_operation_id, acknowledge_duplicate: true }),
      };
      if (saved.phase === "sent") lost = input;
      if (
        latest &&
        (accepted ||
          latest.id === id ||
          (saved.phase === "check" && latest.id === replaces_operation_id))
      )
        submissions[slot] = { id: latest.id, input };
    }
  }
  return { submissions, lost, needsDraft, cleanup };
}

async function send(id: string, input: TestRequest, signal: AbortSignal) {
  signal.throwIfAborted();
  try {
    const result =
      "slot" in input
        ? await createMessageTestOperation(id, input, { signal })
        : await cleanupMessageTests(id, input, { signal });
    if (
      result.session_id !== id ||
      ("slot" in input && (!("id" in result) || !result.id || result.slot !== input.slot))
    )
      return { lost: true };
    return "id" in result ? { operation: result } : { cleanup: result };
  } catch (error) {
    if (signal.aborted || (isApiError(error) && (error.status < 500 || profileUnsupported(error))))
      throw error;
    return { lost: true };
  }
}

interface Options {
  tab: EditorTab;
  id: string;
  draft: MessageProfileDraft;
  current: boolean;
  parents: Parents;
  onDestinationChanged: () => void;
  onUnsupported: () => void;
}

export function useTestOperations({
  tab,
  id,
  draft,
  current,
  parents,
  onDestinationChanged,
  onUnsupported,
}: Options) {
  const [instance, refresh] = useState(testKey);
  const [reviewed, setReviewed] = useState<{ revision: string; updatedAt: number }>();
  const [history, setHistory] = useState<History>(tab.recovery ?? { messages: [] });
  const [emptyCleanup, setEmptyCleanup] = useState<MessageTestCleanup>();
  const source = JSON.stringify([tab.editor, id, draft]);
  const digest = useFingerprint(current && history.messages.length ? source : undefined);
  function save(value: History) {
    if (tab.signal.aborted) return;
    setHistory(value);
    tab.record(id, value);
  }
  const begin = useProfileCheck(current && JSON.stringify(draft));
  const read = useQuery({
    queryKey: ["editor-session", instance],
    queryFn: ({ signal }) =>
      readSession(
        id,
        tab.editor,
        AbortSignal.any([signal, tab.signal]),
        history.messages.find((entry) => entry.phase === "sent")?.slot,
      ),
    gcTime: 0,
    retry: false,
    enabled: (q) => !profileUnsupported(q.state.error),
  });
  const write = useMutation({
    networkMode: "always",
    retry: false,
    gcTime: 0,
    mutationFn: async ({ input, signal }: Write) => {
      if (!onlineManager.isOnline()) throw new ProfileOffline();
      if ("draft" in input) {
        await checkParents(parents, signal);
        await checkDestination(input.draft, signal);
      }
      const { operation_key } = input;
      const pending: History = { messages: history.messages };
      if ("slot" in input) {
        const { slot, intent, root_generation, slot_revision, replaces_operation_id } = input;
        const proof = digest ?? (await fingerprint(source));
        const entry: MessageRecord = {
          operation_key,
          slot,
          intent,
          root_generation,
          slot_revision,
          replaces_operation_id,
          phase: "sent",
          fingerprint: proof,
          ...(!proof && { memory: input.draft }),
        };
        pending.messages = [...history.messages.filter((item) => item.slot !== slot), entry];
      } else {
        // Confirming cleanup ends the offer to repeat a lost send. Keep its
        // key in case a concurrent acceptance appears on the next read.
        pending.messages = history.messages.map((entry) =>
          entry.phase === "sent" ? { ...entry, phase: "check" } : entry,
        );
        pending.cleanup = {
          operation_key,
          cleanup_revision: input.cleanup_revision,
          phase: "sent",
        };
      }
      signal.throwIfAborted();
      // Save before dispatch. Even an HTTP refusal can follow acceptance.
      // A fresh GET gates continuation, never an error code alone.
      save(pending);
      setEmptyCleanup(undefined);
      try {
        const answer = await send(id, input, tab.signal);
        if (!answer.lost) {
          const op = answer.operation;
          if (op) {
            const keep =
              op.replacement_available || op.state === "accepted" || op.state === "started";
            const reset = op.state === "succeeded" && op.slot === "root" && op.intent !== "update";
            save({
              messages: reset
                ? []
                : pending.messages.flatMap((entry): MessageRecord[] => {
                    if (entry.operation_key !== operation_key) return [entry];
                    return keep ? [{ ...entry, phase: "answered", id: op.id }] : [];
                  }),
            });
          } else if (pending.cleanup) {
            save({ ...pending, cleanup: { ...pending.cleanup, phase: "answered" } });
          }
        }
        return answer;
      } catch (error) {
        if (!tab.signal.aborted)
          save({
            messages: pending.messages.map((entry) =>
              entry.operation_key === operation_key ? { ...entry, phase: "check" } : entry,
            ),
            cleanup: pending.cleanup && { ...pending.cleanup, phase: "check" },
          });
        throw error;
      }
    },
    onSuccess: (answer) => {
      if (tab.signal.aborted) return;
      setEmptyCleanup(answer.cleanup);
      refresh(testKey());
    },
    onError: (error) => {
      if (tab.signal.aborted) return;
      if (profileUnsupported(error)) {
        onUnsupported();
        return;
      }
      if (error instanceof DestinationChanged) onDestinationChanged();
      refresh(testKey());
    },
  });
  function submit(input: TestRequest) {
    if (write.isPending || read.isFetching || tab.signal.aborted) return;
    if ("slot" in input && (!current || !sameDraft(input, draft))) return;
    setReviewed(undefined);
    write.mutate({ input, signal: "slot" in input ? begin() : tab.signal });
  }
  async function review() {
    write.reset();
    const fresh = await read.refetch();
    if (fresh.isSuccess && !tab.signal.aborted)
      setReviewed({ revision: fresh.data.cleanup_revision, updatedAt: fresh.dataUpdatedAt });
  }
  return {
    read,
    busy: write.isPending,
    error: write.error,
    submit,
    ...recover(
      history,
      read.isSuccess && !read.isFetching ? read.data : undefined,
      tab.editor,
      draft,
      digest,
    ),
    // A cleanup that found no work has no accepted key and no GET history.
    emptyCleanup:
      history.cleanup?.cleanup_revision === read.data?.cleanup_revision ? emptyCleanup : undefined,
    review,
    reviewed:
      reviewed?.updatedAt === read.dataUpdatedAt &&
      reviewed.revision === read.data?.cleanup_revision,
    cancel: () => setReviewed(undefined),
  };
}
