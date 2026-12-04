import type { CSSProperties } from "react";

// logLevel.ts guesses a severity for lines the agent's classifier did not
// stamp (old agents predate it), from the message content — the same idea
// vmui's logLevel util has, trimmed to the levels the platform renders.
// It never overrides a real Level field: the caller checks that first.

export type LogLevel = "debug" | "info" | "warn" | "error" | "fatal" | "";

// Patterns are ordered by severity descending: the first match wins, so
// "FATAL ... also mentions error" is fatal, not error.
const PATTERNS: Array<[LogLevel, RegExp]> = [
  ["fatal", /\b(fatal|panic|emergency|emerg|crit(ical)?)\b/i],
  ["error", /\b(error|err\b|failed|failure|traceback|out of memory|oom\b|no such container|cannot|exception)\b/i],
  ["warn", /\b(warn(ing)?|deprecated|retrying|timeout)\b/i],
  ["debug", /\b(debug|verbose|trace)\b/i],
];

export function guessLogLevel(line: string): LogLevel {
  for (const [level, re] of PATTERNS) {
    if (re.test(line)) return level;
  }
  return "";
}

// LEVEL_STYLES carries the per-level color pair on platform design tokens
// (both themes), replacing the hardcoded hex the page used before. info has
// no badge color of its own on the list: the row already reads as normal.
export const LEVEL_STYLES: Record<string, { color?: CSSProperties["color"]; bg?: CSSProperties["background"] }> = {
  fatal: { color: "#791F1F", bg: "#F7C1C1" },
  error: { color: "#A32D2D", bg: "#FCEBEB" },
  warn: { color: "#854F0B", bg: "#FAEEDA" },
  debug: { color: "#5F5E5A", bg: "#F1EFE8" },
};
