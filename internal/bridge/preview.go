// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/messages"
)

// PreviewButtons are the `buttons` of the envelope of the Root message m as an edit of it carries them, built by
// content as delivery builds them (C-22.FR-5, C-38.FR-12), for a bridge whose info, as a Bridge Connection caches it,
// is info: none when it declares no `buttons`, at most its `buttons.max_per_message`. Without a cached info that
// decodes — no Bridge Destination, or a Connection never checked — they are every button of m, as a bridge that
// declares `buttons` with no lower limit receives them. No Connection is read and nothing is sent.
func PreviewButtons(m messages.Message, info json.RawMessage) (json.RawMessage, error) {
	i, ok := cachedInfo(info)
	if !ok {
		every := `{"buttons":{"max_per_message":` + strconv.Itoa(len(m.Buttons)) + `,"max_per_row":` +
			strconv.Itoa(len(m.Buttons)) + `,"data_max_bytes":` + strconv.Itoa(maxData) + `,"styles":[]}}`
		if err := json.Unmarshal([]byte(every), &i.Capabilities); err != nil {
			return nil, err
		}
	}
	return json.Marshal(content(m, i, nil).Buttons)
}

// PreviewFitter fits a Root message as an edit of it fits it for a bridge whose info, as a Bridge Connection caches
// it, is info: its body within limits.max_body_length, built by fitted as content builds it, the blocks cut, which the
// body and the layout lack, and the length of the body (C-38.FR-12). Nil without a cached info that decodes: the
// limit of such a bridge is not known.
func PreviewFitter(info json.RawMessage) func(messages.Message) messages.Fit {
	i, ok := cachedInfo(info)
	if !ok {
		return nil
	}
	return func(m messages.Message) messages.Fit {
		body, f := fitted(withFooterIn(m, 0), i, nil)
		f.Length = utf8.RuneCountInString(body)
		return f
	}
}

// PreviewBodyLimit is limits.max_body_length of the info that a Bridge Connection caches, info, which a preview gives
// as the limit of the bridge's CommonMark (C-22.FR-7, C-38.FR-12); 0 without a cached info that decodes.
func PreviewBodyLimit(info json.RawMessage) int {
	i, ok := cachedInfo(info)
	if !ok {
		return 0
	}
	return max(i.Limits.MaxBodyLength, 0)
}

// cachedInfo is the info a Bridge Connection caches, false when there is none or it does not decode.
func cachedInfo(info json.RawMessage) (Info, bool) {
	if len(info) == 0 {
		return Info{}, false
	}
	i, err := DecodeInfo(info)
	return i, err == nil
}

// SimulationPayload uses the cached capabilities for both messages.
// The body budget enforces the protocol minimum when info is absent.
func SimulationPayload(raw json.RawMessage, channel string) func(messages.ProfilePreview) messages.ProfilePayload {
	info, _ := cachedInfo(raw)
	target := profileTarget{info: info, channel: channel, threadRef: "preview"}
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		_, payload := target.render(unsignedPreview(p.Message))
		return payload
	}
}

// PreviewLayout reports why the exact wire body lacks Layout. Even a
// capable bridge receives no Layout when every visible part is the title.
func PreviewLayout(raw json.RawMessage, payload map[string]any) (assumed bool, reason string) {
	info, ok := cachedInfo(raw)
	switch {
	case !ok || info.Limits.MaxBodyLength < 500:
		return true, "no_cached_info"
	case !info.structured():
		return false, "structured_blocks_unsupported"
	case payload["layout"] == nil:
		return false, "no_visible_blocks"
	default:
		return false, ""
	}
}
