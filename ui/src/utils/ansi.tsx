import type { ReactNode } from "react";

// ansi.ts renders container logs' ANSI escape sequences as styled React
// nodes, the way the engine printed them. Ported from VictoriaLogs' vmui
// (app/vmui/packages/vmui/src/utils/ansiParser.tsx, Apache-2.0) with two
// changes: the React import (Preact there) and style objects that omit
// null properties instead of forcing "inherit" (React style accepts
// partials; "inherit" would needlessly override the row's level color).

interface AnsiStyles {
  color: string | null;
  fontWeight: string | null;
  fontStyle: string | null;
  textDecoration: string | null;
  backgroundColor: string | null;
}

// The standard 16, 216-cube and grayscale colors, xterm order.
const getDefaultColors = (): Record<number, string> => {
  const colors: Record<number, string> = {
    0: "#000000", 1: "#AA0000", 2: "#00AA00", 3: "#AA5500",
    4: "#0000AA", 5: "#AA00AA", 6: "#00AAAA", 7: "#AAAAAA",
    8: "#555555", 9: "#FF5555", 10: "#55FF55", 11: "#FFFF55",
    12: "#5555FF", 13: "#FF55FF", 14: "#55FFFF", 15: "#FFFFFF",
  };
  for (let r = 0; r < 6; r++) {
    for (let g = 0; g < 6; g++) {
      for (let b = 0; b < 6; b++) {
        const index = 16 + (r * 36) + (g * 6) + b;
        const red = r > 0 ? r * 40 + 55 : 0;
        const green = g > 0 ? g * 40 + 55 : 0;
        const blue = b > 0 ? b * 40 + 55 : 0;
        colors[index] = `rgb(${red},${green},${blue})`;
      }
    }
  }
  for (let i = 0; i < 24; i++) {
    const index = 232 + i;
    const value = 8 + i * 10;
    colors[index] = `rgb(${value},${value},${value})`;
  }
  return colors;
};

const ansiColors = getDefaultColors();
const getAnsiColor = (code: number): string | null => ansiColors[code] || null;

const ST = "(?:\\u0007|\\u001B\\u005C|\\u009C)";
const ansiPattern = [
  `[\\u001B\\u009B][[\\]()#;?]*(?:(?:(?:(?:;[-a-zA-Z\\d\\/#&.:=?%@~_]+)*|[a-zA-Z\\d]+(?:;[-a-zA-Z\\d\\/#&.:=?%@~_]*)*)?${ST})`,
  "(?:(?:\\d{1,4}(?:;\\d{0,4})*)?[\\dA-PR-TZcf-nq-uy=><~]))",
].join("|");
const ansiRegex = new RegExp(ansiPattern, "g");

const styleProps = (styles: AnsiStyles): React.CSSProperties => {
  const out: React.CSSProperties = {};
  if (styles.color) out.color = styles.color;
  if (styles.fontWeight) out.fontWeight = styles.fontWeight;
  if (styles.fontStyle) out.fontStyle = styles.fontStyle;
  if (styles.textDecoration) out.textDecoration = styles.textDecoration;
  if (styles.backgroundColor) out.backgroundColor = styles.backgroundColor;
  return out;
};

const updateStyles = (styles: AnsiStyles, code: number): AnsiStyles => {
  switch (code) {
    case 0:
      return { color: null, fontWeight: null, fontStyle: null, textDecoration: null, backgroundColor: null };
    case 30: case 31: case 32: case 33:
    case 34: case 35: case 36: case 37:
      return { ...styles, color: getAnsiColor(code - 30) };
    case 90: case 91: case 92: case 93:
    case 94: case 95: case 96: case 97:
      return { ...styles, color: getAnsiColor(8 + (code - 90)) };
    // Extended foreground/background (38/48) are handled by the indexed
    // walk in parseAnsi, which owns their parameter consumption.
    case 40: case 41: case 42: case 43:
    case 44: case 45: case 46: case 47:
      return { ...styles, backgroundColor: getAnsiColor(code - 40) };
    case 100: case 101: case 102: case 103:
    case 104: case 105: case 106: case 107:
      return { ...styles, backgroundColor: getAnsiColor(8 + (code - 100)) };
    case 1:
      return { ...styles, fontWeight: "bold" };
    case 3:
      return { ...styles, fontStyle: "italic" };
    case 4:
      return { ...styles, textDecoration: "underline" };
    case 7: case 27:
      return { ...styles, color: styles.backgroundColor, backgroundColor: styles.color };
    case 22:
      return { ...styles, fontWeight: null };
    case 23:
      return { ...styles, fontStyle: null };
    case 24:
      return { ...styles, textDecoration: null };
    default:
      return styles;
  }
};

// hasAnsi reports whether the line carries escape sequences, so callers can
// skip the parse walk for the common plain line.
export const hasAnsi = (input: string): boolean => ansiRegex.test(input);

// parseAnsi splits a line into styled segments. A line without escapes
// comes back as one segment with null styles, which renders as plain text.
export interface AnsiSegment {
  text: string;
  styles: React.CSSProperties;
}

export const parseAnsi = (input: string): AnsiSegment[] => {
  ansiRegex.lastIndex = 0;
  let lastIndex = 0;
  const result: AnsiSegment[] = [];
  let current: AnsiStyles = {
    color: null, fontWeight: null, fontStyle: null, textDecoration: null, backgroundColor: null,
  };
  let match: RegExpExecArray | null;
  while ((match = ansiRegex.exec(input)) !== null) {
    const plain = input.slice(lastIndex, match.index);
    if (plain) result.push({ text: plain, styles: styleProps(current) });
    const codes = match[0].match(/\d+/g)?.map(Number) || [];
    // Walk with an index: 38/48 are extended-color heads that consume the
    // following two parameters (38;5;N / 38;2;R;G;B), which a plain
    // forEach cannot express — the ported-from-vmui version missed colors
    // whenever 38 was not the sequence's second code (e.g. "1;38;5;196").
    for (let i = 0; i < codes.length; i++) {
      const code = codes[i];
      if (code === 38 && codes[i + 1] === 5 && codes.length > i + 2) {
        current = { ...current, color: getAnsiColor(codes[i + 2]) };
        i += 2;
        continue;
      }
      if (code === 48 && codes[i + 1] === 5 && codes.length > i + 2) {
        current = { ...current, backgroundColor: getAnsiColor(codes[i + 2]) };
        i += 2;
        continue;
      }
      if (code === 38 && codes[i + 1] === 2 && codes.length > i + 4) {
        const [r, g, b] = codes.slice(i + 2, i + 5);
        current = { ...current, color: `rgb(${r},${g},${b})` };
        i += 4;
        continue;
      }
      if (code === 48 && codes[i + 1] === 2 && codes.length > i + 4) {
        const [r, g, b] = codes.slice(i + 2, i + 5);
        current = { ...current, backgroundColor: `rgb(${r},${g},${b})` };
        i += 4;
        continue;
      }
      current = updateStyles(current, code);
    }
    lastIndex = ansiRegex.lastIndex;
  }
  if (lastIndex < input.length) {
    result.push({ text: input.slice(lastIndex), styles: styleProps(current) });
  }
  return result;
};

// parseAnsiToNodes renders the segments as React nodes, for direct use in
// JSX where a per-segment wrapper element is wanted (a key keeps list
// reconciliation stable).
export const parseAnsiToNodes = (input: string): ReactNode[] =>
  parseAnsi(input).map((seg, i) => (
    <span key={i} style={seg.styles}>{seg.text}</span>
  ));
