# Bridge v1 conformance cases

Both SDKs consume `corpus.json` at the exact revision of `api/bridge.yaml`. Run each case against every
operation in `requests`, except that `root_only` restricts it to postMessage and editMessage. The server offers both
optional features. Use a fresh token or fixture state per case. Use parent `m1`, Thread reference `t-m1` and
reply `r1` at the fake, replacing those IDs with the results of the corresponding operations at another server.

1. Copy the named request. If present, replace body and buttons with the case values. Remove the field named
   by omit. On legacy cases start layout from the complete legacy object and set the envelope title to
   `#1 Disk full`. For attached, also set layout.summary to the empty string and layout.notices to the display array.
2. If present, put blocks into layout. For Root messages with blocks set show_number to the case's legacy flag
   (default false) and show_status_word to false. Thread layouts contain only blocks. A literal layout in the case
   replaces the whole optional layout. Leave it absent for old-body.
3. Check the HTTP status in success or the explicit status for a rejection. Reject means the handler was never
   called. Body means no layout reaches the handler, and one complete CommonMark body is shown. Legacy means the
   original projection is available. Blocks means identical ordered data and one display entry per occurrence.
   Compare the CommonMark equivalent of those entries with display. Use each unfamiliar ID in fallback_ids exactly
   once, in place. The remaining known blocks keep their typed data. A damaged final occurrence discards all
   preceding occurrences before any display.
4. For json_bytes use the same four envelopes, including buttons, a person Mention in Loud creates, an escaped
   channel or Thread reference where applicable, and an unfamiliar block with CommonMark fallback, text containing
   quotes, backslashes and non-ASCII characters. Append ASCII x to that block's text until the complete serialized
   UTF-8 request has exactly size bytes. Never include a trailing newline. A larger request is rejected before the
   handler. For title_code_points repeat a non-ASCII character in the Root title. The envelope emoji is separate.
   For every body_code_points limit try limit minus one, limit and limit plus one. Only the first two fit.
   Do not store the expanded requests in the repository.

For each row in `features`, start with the number hidden on a custom heading and a nonempty body. Run Root
post and edit, then create a Thread reply and attempt the edit. The two layout columns say which requests carry
blocks. A false patch means the caller sends no PATCH at all. Otherwise patch_layout determines whether it has
blocks. Run each row with and without deletion. A missing flag is equivalent to false.

For each row in `refresh`, first post and reply with both features enabled, then refresh the same Connection
on another replica with the indicated flags. The first replica retains its warm cache. Attempt an edit with the
original ID, channel, parent ID and Thread reference. Apply the row's expected patch and patch_layout and
require zero replacements. A changed Connection generation or channel always forbids this edit.
