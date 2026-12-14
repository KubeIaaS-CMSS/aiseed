package testenv

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The fixture accepts the grammar emitted by logsvl, rejecting unsupported
// expressions before evaluating rows, including when the store is empty.
type vlPredicate func(map[string]string) bool
type vlParser struct {
	tokens []string
	pos    int
}

func vlTokens(s string) ([]string, error) {
	var out []string
	for i := 0; i < len(s); {
		if unicode.IsSpace(rune(s[i])) {
			i++
			continue
		}
		if strings.ContainsRune("():,*|", rune(s[i])) {
			out = append(out, s[i:i+1])
			i++
			continue
		}
		if s[i] == '"' {
			start := i
			i++
			closed := false
			for i < len(s) {
				if s[i] == '"' {
					i++
					if i < len(s) && s[i] == '"' {
						i++
						continue
					}
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string")
			}
			out = append(out, s[start:i])
			continue
		}
		start := i
		for i < len(s) && !unicode.IsSpace(rune(s[i])) && !strings.ContainsRune("():,*|\"", rune(s[i])) {
			i++
		}
		out = append(out, s[start:i])
	}
	return out, nil
}
func vlParse(query string) (vlPredicate, error) {
	toks, err := vlTokens(query)
	if err != nil {
		return nil, err
	}
	p := vlParser{tokens: toks}
	pred, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.pos != len(toks) {
		return nil, fmt.Errorf("unexpected token %q", toks[p.pos])
	}
	return pred, nil
}
func (p *vlParser) take(s string) bool {
	if p.pos < len(p.tokens) && p.tokens[p.pos] == s {
		p.pos++
		return true
	}
	return false
}
func (p *vlParser) or() (vlPredicate, error) {
	left, err := p.and()
	if err != nil {
		return nil, err
	}
	for p.take("OR") {
		right, err := p.and()
		if err != nil {
			return nil, err
		}
		a := left
		left = func(r map[string]string) bool { return a(r) || right(r) }
	}
	return left, nil
}
func (p *vlParser) and() (vlPredicate, error) {
	left, err := p.atom()
	if err != nil {
		return nil, err
	}
	for p.pos < len(p.tokens) && p.tokens[p.pos] != ")" && p.tokens[p.pos] != "OR" {
		p.take("AND")
		neg := p.take("NOT")
		right, err := p.atom()
		if err != nil {
			return nil, err
		}
		a := left
		left = func(r map[string]string) bool { return a(r) && (right(r) != neg) }
	}
	return left, nil
}
func (p *vlParser) atom() (vlPredicate, error) {
	if p.take("NOT") {
		a, err := p.atom()
		return func(r map[string]string) bool { return !a(r) }, err
	}
	if p.take("(") {
		a, err := p.or()
		if err != nil {
			return nil, err
		}
		if !p.take(")") {
			return nil, fmt.Errorf("missing closing parenthesis")
		}
		return a, nil
	}
	if p.take("*") {
		return func(map[string]string) bool { return true }, nil
	}
	if p.pos >= len(p.tokens) {
		return nil, fmt.Errorf("missing expression")
	}
	field := "_msg"
	if p.pos+1 < len(p.tokens) && p.tokens[p.pos+1] == ":" {
		field = p.tokens[p.pos]
		p.pos += 2
		switch field {
		case "instance", "node", "source", "level", "_msg":
		default:
			return nil, fmt.Errorf("unsupported field %q", field)
		}
	}
	if p.take("in") {
		if !p.take("(") {
			return nil, fmt.Errorf("missing in list")
		}
		var values []string
		for {
			v, err := p.literal()
			if err != nil {
				return nil, err
			}
			values = append(values, v)
			if p.take(")") {
				break
			}
			if !p.take(",") {
				return nil, fmt.Errorf("invalid in list")
			}
		}
		return func(r map[string]string) bool {
			for _, v := range values {
				if r[field] == v {
					return true
				}
			}
			return false
		}, nil
	}
	value, err := p.literal()
	if err != nil {
		return nil, err
	}
	prefix := p.take("*")
	return func(r map[string]string) bool { return vlPhraseMatches(r[field], value, prefix) }, nil
}

// LogsQL word, phrase and prefix filters are case-sensitive in every field.
// Preserve phrase punctuation, requiring word boundaries at the edges that
// contain a word character; a prefix drops only the right boundary check.
func vlPhraseMatches(text, phrase string, prefix bool) bool {
	first, _ := utf8.DecodeRuneInString(phrase)
	last, _ := utf8.DecodeLastRuneInString(phrase)
	for offset := 0; offset <= len(text); {
		index := strings.Index(text[offset:], phrase)
		if index < 0 {
			return false
		}
		index += offset
		end := index + len(phrase)
		before, _ := utf8.DecodeLastRuneInString(text[:index])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if (!vlWordRune(first) || !vlWordRune(before)) &&
			(prefix || !vlWordRune(last) || !vlWordRune(after)) {
			return true
		}
		offset = index + 1
	}
	return false
}

func vlWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

func (p *vlParser) literal() (string, error) {
	if p.pos >= len(p.tokens) {
		return "", fmt.Errorf("missing string")
	}
	v := p.tokens[p.pos]
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return "", fmt.Errorf("expected quoted string, got %q", v)
	}
	p.pos++
	return strings.ReplaceAll(v[1:len(v)-1], `""`, `"`), nil
}

func vlSplitPipes(query string) ([]string, error) {
	toks, err := vlTokens(query)
	if err != nil {
		return nil, err
	}
	var out []string
	start := 0
	for i, t := range toks {
		if t == "|" {
			out = append(out, strings.Join(toks[start:i], " "))
			start = i + 1
		}
	}
	out = append(out, strings.Join(toks[start:], " "))
	return out, nil
}
