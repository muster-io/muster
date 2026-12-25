// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"regexp"
	"strings"

	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/templates"
)

// A bare underscore between two alphanumerics cannot delimit CommonMark
// emphasis. This also accepts a literal identifier written in the template.
var lineIdentifier = regexp.MustCompile(`^[a-zA-Z0-9]+(_[a-zA-Z0-9]+)+$`)

// A Line has already run as CommonMark. Recover only a single literal
// line emitted by our escaper, optionally wrapped in strong emphasis.
// Anything more complex keeps the complete block's CommonMark fallback.
func plainLine(line string) (string, bool) {
	s := templates.ReplaceTokens(line, tokenText)
	if len(s) >= 4 && strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") {
		s = s[2 : len(s)-2]
	}
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\r\n") {
		return "", false
	}
	var b strings.Builder
	for n := 0; n < len(s); n++ {
		if s[n] == '\\' && n+1 < len(s) {
			n++
		}
		b.WriteByte(s[n])
	}
	plain := b.String()
	return plain, messages.EscapeCommonMark(plain) == s || lineIdentifier.MatchString(s)
}
