// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { useEffect, useState } from "react";
import { z } from "zod";

import { MessageTestIntent } from "../api/gen/model/messageTestIntent";
import { MessageTestSlot } from "../api/gen/model/messageTestSlot";

// Whitelist the recovery fields on both read and write. One record per slot
// and one removal attempt are enough. No address, sample or consent belongs
// to the tab reference. The server remains authoritative for every action.
const operationId = z.string().regex(/^MT[0-9A-HJKMNP-TV-Z]{12}$/);
const attempt = z.object({
  operation_key: z.string().regex(/^[a-f0-9]{32}$/),
  phase: z.enum(["sent", "check", "answered"]),
});
const recoverySchema = z.object({
  messages: z
    .array(
      attempt.extend({
        slot: z.enum(MessageTestSlot),
        intent: z.enum(MessageTestIntent),
        root_generation: z.int().nonnegative(),
        slot_revision: z.int().nonnegative(),
        replaces_operation_id: operationId.optional(),
        id: operationId.optional(),
        fingerprint: z.string().regex(/^[a-f0-9]{64}$/),
      }),
    )
    .max(Object.keys(MessageTestSlot).length),
  cleanup: attempt
    .extend({ cleanup_revision: z.string().regex(/^[a-zA-Z0-9_-]{1,128}$/) })
    .optional(),
});
export type TestRecovery = z.infer<typeof recoverySchema>;

export function testKey() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}

interface Reference {
  actor: string;
  editor: string;
  session: string;
  reload?: boolean;
  recovery?: TestRecovery;
}

function read(key: string, actor: string): Reference | undefined {
  try {
    const raw = sessionStorage.getItem(key);
    if (!raw) return undefined;
    const value: unknown = JSON.parse(raw);
    if (
      value &&
      typeof value === "object" &&
      "actor" in value &&
      value.actor === actor &&
      "editor" in value &&
      typeof value.editor === "string" &&
      /^[a-f0-9]{32}$/.test(value.editor) &&
      "session" in value &&
      typeof value.session === "string" &&
      /^MS[0-9A-HJKMNP-TV-Z]{12}$/.test(value.session)
    )
      return {
        actor,
        editor: value.editor,
        session: value.session,
        reload: "reload" in value && value.reload === true,
        recovery: "recovery" in value ? recoverySchema.safeParse(value.recovery).data : undefined,
      };
  } catch {
    // A blocked or damaged store starts a separate editor.
  }
  return undefined;
}

function persist(key: string, reference?: Reference) {
  try {
    if (reference) sessionStorage.setItem(key, JSON.stringify(reference));
    else sessionStorage.removeItem(key);
  } catch {
    // The active editor can still use its in-memory reference.
  }
}

// A newly opened tab can inherit a complete copy of sessionStorage. Take the
// origin-wide lock before reading the session from the server. Never queue for
// another editor's lock: closing the first tab must not activate a duplicate.
function claim(editor: string, signal: AbortSignal) {
  return new Promise<boolean>((resolve) => {
    if (!navigator.locks || signal.aborted) {
      resolve(false);
      return;
    }
    void navigator.locks
      .request("muster-editor-" + editor, { ifAvailable: true }, async (lock) => {
        if (!lock || signal.aborted) return;
        resolve(true);
        await new Promise<void>((release) =>
          signal.addEventListener("abort", () => release(), { once: true }),
        );
      })
      .then(
        () => resolve(false),
        () => resolve(false),
      );
  });
}

export interface EditorTab {
  editor: string;
  session?: string;
  prompt: boolean;
  signal: AbortSignal;
  recovery?: TestRecovery;
  record: (session: string, recovery: TestRecovery) => void;
  remember: (session: string) => void;
  forget: () => void;
  leave: () => void;
}

// Mark a reload handoff only as a verified tab leaves its document. Even
// reloading a pending restoration still requires a choice. A back/forward
// cache restore takes a new lock and rechecks the session from scratch.
export async function acquireTab(
  scope: string,
  actor: string,
  signal: AbortSignal,
  reload: boolean,
): Promise<EditorTab | undefined> {
  const key = "muster.editor.test." + scope;
  let previous = read(key, actor);
  let locked = previous ? await claim(previous.editor, signal) : false;
  if (signal.aborted) return undefined;
  if (!locked) previous = undefined;
  const editor = previous?.editor ?? testKey();
  if (!previous) locked = await claim(editor, signal);
  if (signal.aborted) return undefined;
  const prompt = !!previous && !(previous.reload && reload);
  let reference: Reference | undefined = previous
    ? { actor, editor, session: previous.session, recovery: previous.recovery }
    : undefined;
  let active = false;
  persist(key, reference);
  return {
    editor,
    session: previous?.session,
    prompt,
    signal,
    recovery: reference?.recovery,
    record(session, recovery) {
      if (!active || signal.aborted || !locked || reference?.session !== session) return;
      reference.recovery = recoverySchema.safeParse(recovery).data;
      persist(key, reference);
    },
    leave() {
      if (!signal.aborted && reference && active) persist(key, { ...reference, reload: true });
    },
    remember(session) {
      if (signal.aborted || !locked) return;
      active = true;
      if (reference?.session !== session) reference = { actor, editor, session };
      persist(key, reference);
    },
    forget() {
      if (signal.aborted) return;
      reference = undefined;
      persist(key);
    },
  };
}

// The navigation entry describes the entire document, before any SPA links.
// A Route's Layout and its profile editor share a path and differ by query.
export function editorReload(
  navigation: Pick<PerformanceNavigationTiming, "type" | "name">,
  url: string,
) {
  if (navigation.type !== "reload") return false;
  const initial = new URL(navigation.name);
  const editor = new URL(url);
  return (
    initial.origin === editor.origin &&
    initial.pathname === editor.pathname &&
    initial.search === editor.search
  );
}

export function useEditorTab(scope: string, actor: string) {
  const [tab, setTab] = useState<EditorTab>();
  const [instance, setInstance] = useState(0);
  useEffect(() => {
    const lease = new AbortController();
    let current: EditorTab | undefined;
    const navigation = performance.getEntriesByType("navigation")[0];
    const reload =
      instance === 0 &&
      navigation instanceof PerformanceNavigationTiming &&
      editorReload(navigation, window.location.href);
    void acquireTab(scope, actor, lease.signal, reload).then((next) => {
      if (next && !lease.signal.aborted) {
        current = next;
        setTab(next);
      }
    });
    const hide = () => {
      current?.leave();
      lease.abort();
      setTab(undefined);
    };
    const show = (event: PageTransitionEvent) => {
      if (event.persisted) setInstance((n) => n + 1);
    };
    window.addEventListener("pagehide", hide);
    window.addEventListener("pageshow", show);
    return () => {
      lease.abort();
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", show);
    };
  }, [scope, actor, instance]);

  return {
    tab,
    startNew: () => {
      tab?.forget();
      setTab(undefined);
      setInstance((n) => n + 1);
    },
  };
}
