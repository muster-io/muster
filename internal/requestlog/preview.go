// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package requestlog

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// Preview masks a JSON object before it leaves the preview operation.
// This path has no outbound client, request record or Connection secrets.
// Apply C-23 shape masking to the complete result, including rendered
// markup, block settings, captions and the Bridge's structured Layout.
func Preview(raw []byte) (map[string]any, error) {
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !json.Valid(raw) || d.Decode(&out) != nil || out == nil {
		return nil, errors.New("invalid message preview JSON")
	}
	maskPreview(out, "")
	return out, nil
}

func maskPreview(value any, parent string) any {
	switch v := value.(type) {
	case map[string]any:
		for name, child := range v {
			key := previewKey(name)
			// Display maps use Label, Annotation and field names as keys.
			// Keep those keys, even code or label:rotation_token, and mask
			// the display strings just like other rendered content.
			if display, ok := child.(map[string]any); ok && parent == "settings" && (key == "aliases" || key == "captions" || key == "icons") {
				for field, text := range display {
					display[field] = maskPreview(text, "")
				}
				continue
			}
			switch {
			case key == "value" && (parent == "elements" || parent == "options" || parent == "initialoption"),
				key == "id" && parent == "actions", key == "data" && parent == "buttons",
				key == "integration", key == "context", key == "actionid", key == "callbackdata",
				key == "callbackid", key == "responseurl", key == "keyid", key == "action":
				delete(v, name)
			case key != "key" && previewSecret(key):
				delete(v, name)
			default:
				v[name] = maskPreview(child, key)
			}
		}
	case []any:
		for i, item := range v {
			v[i] = maskPreview(item, parent)
		}
	case string:
		return previewText(v)
	}
	return value
}

var (
	previewPunctuation = strings.NewReplacer("_", "", "-", "", ".", "", "\\", "", "\u200b", "")
	previewUserInfo    = regexp.MustCompile(`(?i)(https?://)[^/?#\s<>"'|]+@`)
	previewToken       = regexp.MustCompile(`(?i)\b(?:xox[baprs]-|xapp-|(?:bot)?[0-9]{5,}:)[a-z0-9_-]{8,}|\bbearer\s+[^\s<>"'|]+`)
	previewBasic       = regexp.MustCompile(`(?i)\bbasic[ \t]+[a-z0-9+/]+={0,2}`)
	// Match parameter names before unescaping them. Keep ordinary query
	// parameters and HTML entities verbatim, including in link captions.
	// Parentheses can occur anywhere in a query value, including before
	// more credentials. Only a final Markdown delimiter can be restored.
	previewParam      = regexp.MustCompile(`(?i)(?:[?&#;]|%3f|%26|%23)(?:amp;)?([^=&?#;\s<>"'|]+?)(?:=|%3d)[^&#\s<>"'|]*`)
	previewAssignment = regexp.MustCompile(`(?i)\b(?:authorization|cookie|password|api[_-]?key|(?:access[_-]?)?token|signature|secret|callback[_-]?data)["']?\s*[:=]\s*["']?(?:basic[ \t]+)?[^\s"'&<>|]+`)
)

func previewKey(key string) string {
	return previewPunctuation.Replace(strings.ToLower(key))
}

func previewSecret(key string) bool {
	switch key {
	case "key", "sig", "auth", "code", "start", "ticket", "jwt", "session", "sessionid", "passwd", "accesskeyid":
		return true
	}
	for _, suffix := range []string{"signature", "token", "secret", "password", "apikey", "authorization", "credential", "cookie", "privatekey"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

func previewText(s string) string {
	s = maskShape(s)
	s = previewUserInfo.ReplaceAllString(s, "$1")
	s = previewToken.ReplaceAllString(s, redacted)
	s = previewBasic.ReplaceAllStringFunc(s, func(part string) string {
		// Basic credentials encode user:password. Leave ordinary phrases
		// such as "Basic checks failed" intact.
		token := strings.TrimSpace(part[len("Basic"):])
		raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(token, "="))
		if err == nil && bytes.ContainsRune(raw, ':') {
			return redacted
		}
		return part
	})
	markdown := strings.Contains(s, "](")
	maskValue := func(part string, start int) string {
		if markdown && strings.HasSuffix(part, ")") {
			return part[:start] + redacted + ")"
		}
		return part[:start] + redacted
	}
	s = previewParam.ReplaceAllStringFunc(s, func(param string) string {
		idx := previewParam.FindStringSubmatchIndex(param)
		key, err := url.QueryUnescape(param[idx[2]:idx[3]])
		if err == nil && !previewSecret(previewKey(key)) {
			return param
		}
		end := idx[3] + 1
		if param[idx[3]] == '%' {
			end += 2
		}
		return maskValue(param, end)
	})
	return previewAssignment.ReplaceAllStringFunc(s, func(part string) string {
		return maskValue(part, strings.IndexAny(part, ":=")+1)
	})
}
