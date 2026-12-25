// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Adapter output is untrusted. Only known formatting becomes React elements.
// Links inside a selection button are labels. Entities are decoded once, after
// recognising markup, so a quoted "<s>" in a label is still literal text.
import type { ReactNode } from "react";

import type { MessageProfilePreview } from "../api/gen/model";

type Format = MessageProfilePreview["format"];
type Tag = "strong" | "s" | "em" | "u" | "code" | "blockquote";

const tags = new Map<string, Tag>([
  ["b", "strong"],
  ["strong", "strong"],
  ["i", "em"],
  ["em", "em"],
  ["u", "u"],
  ["ins", "u"],
  ["s", "s"],
  ["del", "s"],
  ["strike", "s"],
  ["code", "code"],
  ["pre", "code"],
  ["blockquote", "blockquote"],
  ["blockquote expandable", "blockquote"],
]);
const htmlTokens = /<\/?(?:b|strong|i|em|u|ins|s|del|strike|code|pre|blockquote|a)(?: [^>]*)?>/gi;
// Markdown permits backslash escapes only before ASCII punctuation.
const markdownTokens = /\\[\x21-\x2f\x3a-\x40\x5b-\x60\x7b-\x7e]|\*\*?|__?|~~|[\r\n]/g;
const slackTokens = /[*_~`@]\u200b|[*_~]|[\r\n]/g;

// Match slackStrikeContent: punctuation inside a word stays literal.
function slackBoundary(char: string | undefined) {
  return !char || " \t\r\n.,!?;:()[]*_~`".includes(char);
}

function textOnly(text: string, format: Format) {
  if (format === "html") {
    return text.replace(/&(?:quot|#34);/g, '"').replace(/&(?:apos|#39);/g, "'");
  }
  if (format === "mrkdwn") return text.replace(/<https?:\/\/[^>|]+\|([^>]+)>/g, "$1");
  // Preserve escaped brackets in Alert values.
  return text.replace(
    /\\.|\[((?:\\.|[^\]\\])*)\]\(https?:\/\/[^)\s]*\)/g,
    (match, label: string | undefined) => label ?? match,
  );
}

function marker(token: string, format: Format): Tag | undefined {
  if (format === "html") return tags.get(token.replace(/^<\/?|>$/g, "").toLowerCase());
  if (token === "~~" || token === "~") return "s";
  if (token === "_" || (token === "*" && format !== "mrkdwn")) return "em";
  if (token === "**" || token === "__" || token === "*") return "strong";
  return undefined;
}

interface Frame {
  tag: Tag;
  open: string;
  nodes: ReactNode[];
}

export function profileText(format: Format, kind: string, text: string): ReactNode[] {
  const input = textOnly(text, format);
  const tokens =
    format === "html" ? htmlTokens : format === "mrkdwn" ? slackTokens : markdownTokens;
  const out: ReactNode[] = [];
  const stack: Frame[] = [];
  const current = () => stack.at(-1)?.nodes ?? out;
  // A stray marker inside a resolved line must not swallow its closing
  // strike or pair with a marker on the next Alert.
  const flushUnpaired = (depth = 0) => {
    while (stack.length > depth) {
      const frame = stack.pop();
      if (frame) current().push(frame.open, ...frame.nodes);
    }
  };
  const literal = (value: string) => {
    if (!value) return;
    current().push(
      format === "html" || format === "mrkdwn"
        ? value.replaceAll("&lt;", "<").replaceAll("&gt;", ">").replaceAll("&amp;", "&")
        : value,
    );
  };
  let start = 0;
  for (const match of input.matchAll(tokens)) {
    const token = match[0];
    literal(input.slice(start, match.index));
    start = match.index + token.length;
    if (token === "\n" || token === "\r") {
      // Alert lines are independent. Summary and Description wrap a whole
      // value in bold, including its line breaks.
      if (kind === "alerts" && format !== "html") flushUnpaired();
      literal(token);
      continue;
    }
    if (token.startsWith("\\")) {
      literal(token.slice(1));
      continue;
    }
    if (token.endsWith("\u200b")) {
      literal(token.slice(0, -1));
      continue;
    }
    if (
      format === "mrkdwn" &&
      !slackBoundary(input[match.index - 1]) &&
      !slackBoundary(input[start])
    ) {
      literal(token);
      continue;
    }
    const Tag = marker(token, format);
    if (!Tag) continue;
    if (format !== "html") {
      const opening = stack.findLastIndex((frame) => frame.open === token);
      // Markdown underscores inside an identifier such as pod_name stay literal.
      if (
        format !== "mrkdwn" &&
        token.startsWith("_") &&
        /[\p{L}\p{N}]/u.test(input[match.index - 1] ?? "") &&
        /[\p{L}\p{N}]/u.test(input[start] ?? "")
      ) {
        literal(token);
        continue;
      }
      // A lone Markdown list marker followed by a space cannot start italics.
      if (Tag === "em" && !input[opening >= 0 ? match.index - 1 : start]?.trim()) {
        literal(token);
        continue;
      }
      if (opening >= 0) flushUnpaired(opening + 1);
    }
    const top = stack.at(-1);
    const closing = format === "html" ? token.startsWith("</") : top?.open === token;
    if (!closing) {
      stack.push({ tag: Tag, open: token, nodes: [] });
    } else if (top?.tag === Tag) {
      stack.pop();
      // Keep the entire quote visible and non-interactive inside the selection button.
      current().push(
        Tag === "blockquote" ? (
          <span key={start} role="blockquote" className="border-l-2 border-primary/60 pl-2">
            {top.nodes}
          </span>
        ) : (
          <Tag key={start}>{top.nodes}</Tag>
        ),
      );
    }
  }
  literal(input.slice(start));
  flushUnpaired();
  return out;
}
