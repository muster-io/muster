---
id: S-286
title: "Inspect Bridge blocks and export sanitized payloads (FE)"
capability: C-45
kind: fe
layer: L2
depends_on: [S-285]
covers: [C-45.FR-3, C-45.FR-10, C-45.AC-3]
files_touched:
  - web/src/components/message-profile-preview.tsx
  - web/src/components/message-profile-preview.test.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-preview-payload.tsx
  - web/src/components/message-preview-payload.test.tsx
  - web/src/components/message-bridge-preview.tsx
  - web/src/components/message-bridge-preview.test.tsx
  - web/src/lib/message-payload.ts
  - web/src/lib/message-payload.test.ts
  - web/e2e/message-payload-fixtures.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/inspect-message-payloads.spec.ts
acceptance:
  - "[C-45.FR-3, C-45.AC-3] For each channel the copied value and downloaded JSON parse to the displayed payload. Normalizing dynamic IDs and test markers yields the corresponding fake request. A legacy bridge shows an explicit reason for an absent Layout."
  - "[C-45.FR-10, C-45.AC-3] No live callback action, credential, signature or sensitive URL parameter is present in the export. Invalidated results cannot be downloaded. A denied clipboard operation leaves download usable."
verify: "make ci e2e"
operator_attention: false
issue: 1015
---

# S-286. Inspect Bridge blocks and export sanitized payloads (FE)

## Scope

**IN**

- Offer a universal Bridge visualization, Body and Layout views, and Payload for each channel. Explain missing optional layout. Copying and downloading export the same sanitized JSON shown on screen.

**OUT**

- S-284 owns server sanitization. S-290 sends through the server independently of exported JSON.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-3, C-45.FR-10, C-45.AC-3.
- `MessageProfilePreview`, `previewMessageProfile`, `Body`, `Layout`, `Payload`, `C-23 Request log masking`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Show the technical views of the explicit source separately for the Root message and the selected
   Thread reply. Use only the sanitized adapter payload. Test one serialization for display, copy
   and download, failed copy, changed input, lost rights and a different user. Keep exports out of
   draft storage. Check the Bridge visualization with repeated and unknown kinds, missing capability,
   empty and invalid Layout and Body fallback.
3. Compare the exported JSON with the recorded requests of the four fakes for both messages. Use
   a saved equivalent and an ack timeout notice on the development clock. Check the legacy Bridge
   separately. Exercise denied clipboard access, invalidated results and no writes from the preview
   in `web/e2e/inspect-message-payloads.spec.ts`. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Use a synthetic Alert Group, a saved profile and Quiet events on the development fakes. Record
the actual create and reply request bodies through `/_fake/requests` outside preview. Switch the
Bridge capability on and off and refresh its cached info. For the same source, profile, channel,
Destination and event, compare the JSON on screen, in the clipboard and in the downloaded file.
Compare each complete object with the corresponding fake request after masking the synthetic
values and normalizing only dynamic IDs and inert controls. Probe forbidden fields in both slots.
Verify Body, Layout, fallback and the reason for a missing Layout. Deny clipboard access and
confirm Download still works.

**Failure check.** No live callback action, credential, signature or sensitive URL parameter is present in the export. Invalidated results cannot be downloaded. A denied clipboard operation leaves download usable.

## Open questions

None.

## Notes

- The S-285 browser checks cover the starting editor, including the viewer and both locales at both
  widths. Only an explicit source has technical data. Keep the original C-38 preview unchanged.
- The mounted editor owns the request lifetime, so test revocation and invalidation there too.
  The fixture helper creates fresh synthetic inputs and reads the actual fakes. Static response
  files cannot prove agreement with delivery. Do not change an external messenger.
- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): inspect Bridge blocks and export sanitized payloads`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-3 | full | — |
| C-45.FR-10 | partial | S-284, S-285, S-288, S-289, S-290 |
| C-45.AC-3 | full | — |
