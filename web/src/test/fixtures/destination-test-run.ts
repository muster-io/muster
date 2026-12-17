// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Builders of the step-by-step test of a Destination for the web tests: a run, a step's result, its requests, whom it
// would mention and the presses that reached Muster. Every required field holds a neutral value — a step that sent
// one request and got 200, nobody to mention, no button, no press — and a test passes only what it cares about.

import type {
  DestinationTestPress,
  DestinationTestRun,
  DestinationTestStepResult,
  TestMessageButton,
  TestRunRequest,
  TestRunStepName,
  WouldMention,
  WouldMentionEntry,
} from "../../api/gen/model";

/** A request of a step: the Root message posted, its answer 201, masked. */
export function runRequest(overrides: Partial<TestRunRequest> = {}): TestRunRequest {
  return {
    name: "message",
    request: {
      method: "POST",
      url: "https://chat.example.org/api/v4/posts",
      headers: [{ name: "Authorization", value: "Bearer [redacted]" }],
      body: '{"channel_id":"ch-alerts"}',
    },
    response_status: 201,
    response_body: '{"id":"p1"}',
    duration_ms: 12,
    error_class: "none",
    error: null,
    error_code: null,
    ...overrides,
  };
}

/** An entry of "Would mention:": a person it would mention, unless the test says otherwise. */
export function wouldMentionEntry(overrides: Partial<WouldMentionEntry> = {}): WouldMentionEntry {
  return { kind: "user", name: "ivan", team: null, reason: null, ...overrides };
}

export function wouldMention(...entries: WouldMentionEntry[]): WouldMention {
  return { entries };
}

/** A button of the Test message after a step. */
export function testButton(
  command: string,
  label: string,
  message: TestMessageButton["message"] = "root",
): TestMessageButton {
  return { message, command, label };
}

/** The result of a step: one request that succeeded, Quiet, no button. */
export function stepResult(
  name: TestRunStepName,
  overrides: Partial<DestinationTestStepResult> = {},
): DestinationTestStepResult {
  return {
    name,
    requests: [runRequest(name === "created" ? {} : { name: "update", response_status: 200 })],
    would_mention: null,
    buttons: [],
    made_at: "2026-12-09T10:00:00Z",
    ...overrides,
  };
}

/** A press on a button of a Test message that reached Muster. */
export function testPress(overrides: Partial<DestinationTestPress> = {}): DestinationTestPress {
  return {
    person: "ivan",
    user: null,
    action: "acknowledge",
    step: "created",
    pressed_at: "2026-12-09T10:01:00Z",
    ...overrides,
  };
}

/** A run from the example at critical with its first step made, as createDestinationTestRun answers it. */
export function testRun(overrides: Partial<DestinationTestRun> = {}): DestinationTestRun {
  return {
    id: "DT0000000000R1",
    source: { kind: "example" },
    severity_level: "critical",
    steps: [stepResult("created")],
    next_step: "new_alert",
    presses: [],
    created_at: "2026-12-09T10:00:00Z",
    expires_at: "2026-12-09T11:00:00Z",
    ...overrides,
  };
}
