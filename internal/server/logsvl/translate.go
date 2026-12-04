package logsvl

// The query translator maps the FTS5 query syntax the console has always
// sent (Filter.Query) to LogsQL, so an operator's saved searches and typing
// habits survive the storage switch unchanged (ADR 0086 decision 2).
//
// The two languages are structurally homomorphic, which is what makes a
// token-level translator enough:
//
//	FTS5                      LogsQL
//	error                     "error"            (word; quoted to survive keywords)
//	"out of memory"           "out of memory"    (phrase, identical form)
//	ERR*                      "ERR"*             (prefix filter, identical form)
//	AND / OR / NOT            AND / OR / NOT     (same operators)
//	( ... )                   ( ... )            (grouping)
//	col:value                 "value"            (a column filter indexed one
//	                                              text field, so the column
//	                                              carries no meaning)
//
// Both tokenize words on non-alphanumerics, so a bare word matches the same
// set of messages in either engine. FTS5's implicit AND between adjacent
// terms is NOT carried over implicitly — this translator keeps the
// operators the input wrote; the console's buildQuery always writes them.
//
// Quoting rule: LogsQL string literals double an embedded quote, the same
// rule FTS5 phrases follow, so phrase text passes through unchanged.

import (
	"fmt"
	"strings"
	"unicode"
)

// token is one translated piece of the query.
type token struct {
	kind string // "word" | "phrase" | "prefix" | "op"
	text string
}

// quote renders a LogsQL string literal: embedded quotes double.
func quote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// isIdent reports whether s is an identifier-like run (a potential FTS5
// column name ahead of a ':' filter).
func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

// tokenizeFTS5 splits the query into words, phrases, operators and
// parentheses. An unterminated phrase is an error, which the caller surfaces
// as a bad-query error like the SQLite implementation does for syntax
// mistakes.
func tokenizeFTS5(q string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(q) {
		c := q[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(' || c == ')':
			toks = append(toks, token{"op", string(c)})
			i++
		case c == '"':
			j := i + 1
			var sb strings.Builder
			for j < len(q) {
				if q[j] == '"' {
					if j+1 < len(q) && q[j+1] == '"' {
						sb.WriteByte('"')
						j += 2
						continue
					}
					break
				}
				sb.WriteByte(q[j])
				j++
			}
			if j >= len(q) {
				return nil, fmt.Errorf("unterminated phrase at offset %d", i)
			}
			toks = append(toks, token{"phrase", sb.String()})
			i = j + 1
		default:
			j := i
			for j < len(q) && !strings.ContainsRune(" \t\r\n()\"", rune(q[j])) {
				j++
			}
			raw := q[i:j]
			i = j
			switch strings.ToUpper(raw) {
			case "AND", "OR", "NOT":
				toks = append(toks, token{"op", strings.ToUpper(raw)})
			default:
				// A column filter (col:value) targeted the one indexed text
				// field; the column carries no meaning here. A quoted value
				// (col:"two words") reads as a phrase, not as a bare word,
				// so its spaces survive.
				if k := strings.IndexByte(raw, ':'); k > 0 && isIdent(raw[:k]) && j < len(q) && q[j] == '"' {
					// The value begins with an opening quote the tokenizer
					// has not consumed: read it as a phrase token.
					v, adv, err := readPhrase(q, j)
					if err != nil {
						return nil, err
					}
					toks = append(toks, token{"phrase", v})
					i = j + adv
					continue
				}
				if k := strings.IndexByte(raw, ':'); k > 0 && isIdent(raw[:k]) {
					raw = strings.Trim(raw[k+1:], `"`)
				}
				if strings.HasSuffix(raw, "*") {
					toks = append(toks, token{"prefix", strings.TrimSuffix(raw, "*")})
				} else {
					toks = append(toks, token{"word", raw})
				}
			}
		}
	}
	return toks, nil
}

// readPhrase reads a quoted phrase starting at q[start] (which must be '"')
// and returns its text plus the number of bytes consumed including both
// quotes.
func readPhrase(q string, start int) (text string, consumed int, err error) {
	if start >= len(q) || q[start] != '"' {
		return "", 0, fmt.Errorf("readPhrase: not at a quote")
	}
	j := start + 1
	var sb strings.Builder
	for j < len(q) {
		if q[j] == '"' {
			if j+1 < len(q) && q[j+1] == '"' {
				sb.WriteByte('"')
				j += 2
				continue
			}
			return sb.String(), j + 1 - start, nil
		}
		sb.WriteByte(q[j])
		j++
	}
	return "", 0, fmt.Errorf("unterminated phrase at offset %d", start)
}

// toLogsQL renders the tokens. Words and phrases are quoted (a bare word
// that happens to be a LogsQL keyword must not change meaning), prefixes
// keep their trailing * outside the quotes.
func toLogsQL(toks []token) string {
	var parts []string
	for _, t := range toks {
		switch t.kind {
		case "op":
			parts = append(parts, t.text)
		case "prefix":
			parts = append(parts, quote(t.text)+"*")
		default: // word, phrase
			parts = append(parts, quote(t.text))
		}
	}
	return strings.Join(parts, " ")
}

// translateQuery converts an FTS5 query to LogsQL. An empty input yields
// "*", which matches everything — the same as the SQLite path's empty
// query meaning "recent tail".
func translateQuery(fts string) (string, error) {
	if strings.TrimSpace(fts) == "" {
		return "*", nil
	}
	toks, err := tokenizeFTS5(fts)
	if err != nil {
		return "", err
	}
	if len(toks) == 0 {
		return "*", nil
	}
	return toLogsQL(toks), nil
}
