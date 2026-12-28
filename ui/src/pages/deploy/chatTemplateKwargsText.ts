import { isMap, isScalar, isSeq, parseDocument } from "yaml";

export const chatTemplateKwargsKey = "default_chat_template_kwargs";

export function parseChatTemplateKwargs(text: string) {
  JSON.parse(text);
  const doc = parseDocument(text, { schema: "json", uniqueKeys: false });
  if (doc.errors.length || !isMap(doc.contents)) throw new Error("expected a JSON object");
  return doc.contents;
}

// With no indent, serialize a comparison value with sorted object keys and
// decoded string escapes. Both forms copy number tokens from the source text.
function renderJSON(node: unknown, source: string, indent: string | undefined): string {
  if (isScalar(node) && node.range) {
    return indent === undefined && typeof node.value === "string"
      ? JSON.stringify(node.value)
      : source.slice(node.range[0], node.range[1]);
  }
  const nextIndent = indent === undefined ? undefined : `${indent}  `;
  if (isSeq(node)) {
    return joinJSON("[", "]", node.items.map((item) => renderJSON(item, source, nextIndent)), indent);
  }
  if (!isMap(node)) throw new Error("expected a JSON value");

  const entries = node.items.map(({ key, value }): [string, string] => {
    if (!isScalar(key) || typeof key.value !== "string") throw new Error("expected a JSON key");
    return [renderJSON(key, source, nextIndent), renderJSON(value, source, nextIndent)];
  });
  const members = indent === undefined
    ? Array.from(new Map(entries), ([key, value]) => `${key}:${value}`).sort()
    : entries.map(([key, value]) => `${key}: ${value}`);
  return joinJSON("{", "}", members, indent);
}

function joinJSON(open: string, close: string, entries: string[], indent: string | undefined): string {
  if (indent === undefined || !entries.length) return `${open}${entries.join(",")}${close}`;
  return `${open}\n${indent}  ${entries.join(`,\n${indent}  `)}\n${indent}${close}`;
}

export function formatChatTemplateKwargs(text: string): string {
  try {
    return renderJSON(parseChatTemplateKwargs(text), text, "");
  } catch {
    return text;
  }
}

export function displayChatTemplateKwargs(value: string, current: unknown): string {
  if (value === current) return value;
  if (typeof current === "string" && current.trim()) {
    try {
      const before = renderJSON(parseChatTemplateKwargs(current), current, undefined);
      const after = renderJSON(parseChatTemplateKwargs(value), value, undefined);
      if (before === after) return current;
    } catch {
      // Validation remains with the server. A new value is still displayable.
    }
  }
  return formatChatTemplateKwargs(value);
}
