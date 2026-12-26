// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package requestlog

import (
	"bytes"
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
	previewToken       = regexp.MustCompile(`(?i)\b(?:xox[baprs]-|xapp-|(?:bot)?[0-9]{5,}:)[a-z0-9_-]{8,}|\b(?:bearer|basic)\s+[^\s<>"'|]+`)
	// Match parameter names before unescaping them. Keep ordinary query
	// parameters and HTML entities verbatim, including in link captions.
	previewParam      = regexp.MustCompile(`(?i)(?:[?&#;]|%3f|%26|%23)(?:amp;)?([^=&?#;\s<>"'|]+?)(?:=|%3d)[^&#\s<>"'|)]*`)
	previewAssignment = regexp.MustCompile(`(?i)\b(?:authorization|cookie|password|api[_-]?key|(?:access[_-]?)?token|signature|secret|callback[_-]?data)["']?\s*[:=]\s*["']?[^\s"'&<>|)]+`)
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
		return param[:end] + redacted
	})
	return previewAssignment.ReplaceAllStringFunc(s, func(part string) string {
		return part[:strings.IndexAny(part, ":=")+1] + redacted
	})
}
