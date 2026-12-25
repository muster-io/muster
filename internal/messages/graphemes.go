// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"
)

// fitGraphemes returns the text and whether it fit in full. A positive limit
// includes the ellipsis. Measure the channel's units, but only cut between
// extended grapheme clusters, even when the last cluster spans several runes.
func fitGraphemes(text string, maxRunes, maxBytes int) (string, bool) {
	if (maxBytes <= 0 || len(text) <= maxBytes) && (maxRunes <= 0 || utf8.RuneCountInString(text) <= maxRunes) {
		return text, true
	}
	if maxBytes > 0 && maxBytes < len(ellipsis) {
		return "", false
	}
	var end, runes int
	for it := graphemes.FromString(text); it.Next(); {
		if maxBytes > 0 && it.End() > maxBytes-len(ellipsis) {
			break
		}
		if maxRunes > 0 {
			runes += utf8.RuneCountInString(it.Value())
			if runes >= maxRunes {
				break
			}
		}
		end = it.End()
	}
	return text[:end] + ellipsis, false
}
