// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Only opaque references cross a navigation. An address, an acknowledgement,
// the draft and operation bodies stay out of browser storage.
import { useEffect, useState } from "react";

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
  let reference = previous ? { actor, editor, session: previous.session } : undefined;
  let active = false;
  persist(key, reference);
  return {
    editor,
    session: previous?.session,
    prompt,
    signal,
    leave() {
      if (!signal.aborted && reference && active) persist(key, { ...reference, reload: true });
    },
    remember(session) {
      if (signal.aborted || !locked) return;
      active = true;
      reference = { actor, editor, session };
      persist(key, reference);
    },
    forget() {
      if (signal.aborted) return;
      reference = undefined;
      persist(key);
    },
  };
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
      navigation.type === "reload";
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
