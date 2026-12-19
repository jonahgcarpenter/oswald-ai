package memory

import (
	"strings"
	"unicode"
)

// compileFTSQuery converts model/user text into safe FTS5 expressions.
// Punctuation is treated as token separators, quoted phrases remain phrases,
// uppercase boolean operators are preserved, and plain multi-term queries get
// an OR fallback when strict implicit-AND matching yields no hits.
func compileFTSQuery(raw string) (string, string) {
	runes := []rune(raw)
	type tokenKind int
	const (
		tokenTerm tokenKind = iota
		tokenOperator
	)
	type token struct {
		kind tokenKind
		expr string
	}
	var tokens []token
	word := func(start int) (string, int) {
		index := start
		var b strings.Builder
		for index < len(runes) {
			r := runes[index]
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
				b.WriteRune(r)
				index++
				continue
			}
			break
		}
		return b.String(), index
	}
	for index := 0; index < len(runes); {
		r := runes[index]
		if unicode.IsSpace(r) || r == '(' || r == ')' {
			index++
			continue
		}
		if r == '"' {
			index++
			var words []string
			for index < len(runes) && runes[index] != '"' {
				if unicode.IsLetter(runes[index]) || unicode.IsDigit(runes[index]) || runes[index] == '_' {
					value, next := word(index)
					if value != "" {
						words = append(words, value)
					}
					index = next
					continue
				}
				index++
			}
			if index < len(runes) && runes[index] == '"' {
				index++
			}
			if len(words) > 0 {
				tokens = append(tokens, token{kind: tokenTerm, expr: `"` + strings.Join(words, " ") + `"`})
			}
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			value, next := word(index)
			index = next
			if value == "" {
				continue
			}
			if (value == "AND" || value == "OR" || value == "NOT") && (index >= len(runes) || runes[index] != '*') {
				tokens = append(tokens, token{kind: tokenOperator, expr: value})
				continue
			}
			expr := value
			if index < len(runes) && runes[index] == '*' {
				expr += "*"
				index++
			}
			tokens = append(tokens, token{kind: tokenTerm, expr: expr})
			continue
		}
		index++
	}
	// Drop malformed leading/trailing/consecutive boolean operators.
	cleaned := make([]token, 0, len(tokens))
	hasOperator := false
	for _, current := range tokens {
		if current.kind == tokenOperator {
			if len(cleaned) == 0 || cleaned[len(cleaned)-1].kind == tokenOperator {
				continue
			}
			hasOperator = true
		}
		cleaned = append(cleaned, current)
	}
	for len(cleaned) > 0 && cleaned[len(cleaned)-1].kind == tokenOperator {
		cleaned = cleaned[:len(cleaned)-1]
	}
	if len(cleaned) == 0 {
		return "", ""
	}
	parts := make([]string, 0, len(cleaned))
	terms := make([]string, 0, len(cleaned))
	for _, current := range cleaned {
		parts = append(parts, current.expr)
		if current.kind == tokenTerm {
			terms = append(terms, current.expr)
		}
	}
	primary := strings.Join(parts, " ")
	if hasOperator || len(terms) < 2 {
		return primary, ""
	}
	return primary, strings.Join(terms, " OR ")
}
