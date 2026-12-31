export type CustomArgRow = {
  flag: string;
  value: string;
};

export type CustomArgValidation = "missing_flag" | "invalid_flag" | "unquoted_value" | "invalid_value";

function quoteArgument(value: string): string {
  if (value === "") return "''";
  if (!/[\s'"\\]/u.test(value)) return value;
  return "'" + value.split("'").join("'\\''") + "'";
}

function looksLikeNegativeNumber(value: string): boolean {
  return /^-\d+(?:\.\d+)?$/u.test(value);
}

function tokenize(input: string): string[] {
  const args: string[] = [];
  let current = "";
  let quote = "";
  let escaped = false;
  let hasToken = false;

  const flush = () => {
    if (!hasToken) return;
    args.push(current);
    current = "";
    hasToken = false;
  };

  for (const character of input.trim()) {
    if (escaped) {
      escaped = false;
      current += character;
      hasToken = true;
      continue;
    }
    if (character === "\\" && quote !== "'") {
      escaped = true;
      current += character;
      continue;
    }
    if (quote) {
      current += character;
      if (character === quote) quote = "";
      hasToken = true;
      continue;
    }
    if (character === "'" || character === '"') {
      current += character;
      quote = character;
      hasToken = true;
      continue;
    }
    if (/\s/u.test(character)) {
      flush();
      continue;
    }
    current += character;
    hasToken = true;
  }
  if (escaped) current += "\\";
  flush();
  return args;
}

function hasUnterminatedShellSyntax(input: string): boolean {
  let quote = "";
  let escaped = false;
  for (const character of input) {
    if (escaped) {
      escaped = false;
      continue;
    }
    if (character === "\\" && quote !== "'") {
      escaped = true;
      continue;
    }
    if (quote) {
      if (character === quote) quote = "";
      continue;
    }
    if (character === "'" || character === '"') quote = character;
  }
  return Boolean(quote || escaped);
}

function isWholeQuotedValue(value: string): boolean {
  const quote = value[0];
  return (
    (quote === "'" || quote === '"') &&
    value[value.length - 1] === quote &&
    !hasUnterminatedShellSyntax(value) &&
    tokenize(value).length === 1
  );
}

export function validateCustomArgRow(row: CustomArgRow): CustomArgValidation | undefined {
  const flag = row.flag;
  const value = row.value;
  if (!flag.trim() && !value.trim()) {
    if (!flag && !value) return undefined;
    return value ? "unquoted_value" : "invalid_flag";
  }
  if (!flag.trim()) return "missing_flag";
  if (!flag.startsWith("-") || /\s|['"\\]/u.test(flag)) return "invalid_flag";
  if (hasUnterminatedShellSyntax(value)) return "invalid_value";
  if (/\s/u.test(value) && !isWholeQuotedValue(value)) return "unquoted_value";
  return undefined;
}

function appendValue(row: CustomArgRow, value: string): void {
  row.value = row.value ? `${row.value} ${value}` : value;
}

export function rowsFromCustomArgs(input: string | undefined): CustomArgRow[] {
  const text = String(input || "").trim();
  if (!text) return [];

  if (text.startsWith("[")) {
    try {
      const decoded: unknown = JSON.parse(text);
      if (Array.isArray(decoded) && decoded.every((item) => typeof item === "string")) {
        return rowsFromTokens(decoded as string[], true);
      }
    } catch {
      // Keep malformed JSON-array input visible as one editable argument.
    }
  }
  return rowsFromTokens(tokenize(text));
}

function rowsFromTokens(tokens: string[], canonicalizeValues = false): CustomArgRow[] {
  const rows: CustomArgRow[] = [];
  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index];
    if (!token.startsWith("-")) {
      if (rows.length > 0) appendValue(rows[rows.length - 1], canonicalizeValues ? quoteArgument(token) : token);
      else rows.push({ flag: token, value: "" });
      continue;
    }

    const equals = token.indexOf("=");
    if (equals > 0) {
      const flag = token.slice(0, equals);
      const value = token.slice(equals + 1);
      rows.push({ flag, value: value || "''" });
      continue;
    }

    const next = tokens[index + 1];
    if (next !== undefined && (!next.startsWith("-") || looksLikeNegativeNumber(next))) {
      rows.push({ flag: token, value: canonicalizeValues ? quoteArgument(next) : next });
      index += 1;
      continue;
    }
    rows.push({ flag: token, value: "" });
  }
  return rows;
}

export function customArgsFromRows(rows: CustomArgRow[]): string {
  return rows
    .map(({ flag, value }) => [flag.trim(), value].filter(Boolean).join(" "))
    .filter(Boolean)
    .join("\n");
}
