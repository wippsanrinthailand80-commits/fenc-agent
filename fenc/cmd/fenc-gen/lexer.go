package main

import "fmt"

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokString
	tokPunct
)

type token struct {
	kind tokKind
	text string
	pos  int
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

// lex tokenizes FenC source. Supports `//` line and `/* */` block comments.
func lex(src string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(src) {
		c := src[i]
		// whitespace
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		// comments
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			end := -1
			for j := i + 2; j+1 < len(src); j++ {
				if src[j] == '*' && src[j+1] == '/' {
					end = j
					break
				}
			}
			if end < 0 {
				return nil, fmt.Errorf("pos %d: unterminated block comment", i)
			}
			i = end + 2
			continue
		}
		// string literal
		if c == '"' {
			start := i + 1
			j := start
			for j < len(src) && src[j] != '"' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(src) {
				return nil, fmt.Errorf("pos %d: unterminated string", i)
			}
			toks = append(toks, token{kind: tokString, text: src[start:j], pos: i})
			i = j + 1
			continue
		}
		// identifier / keyword
		if isIdentStart(c) {
			start := i
			for i < len(src) && isIdentPart(src[i]) {
				i++
			}
			toks = append(toks, token{kind: tokIdent, text: src[start:i], pos: start})
			continue
		}
		// arrow `->`
		if c == '-' && i+1 < len(src) && src[i+1] == '>' {
			toks = append(toks, token{kind: tokPunct, text: "->", pos: i})
			i += 2
			continue
		}
		// single-char punctuation
		switch c {
		case '{', '}', '(', ')', ':', ';', ',', '@', '*', '<', '>':
			toks = append(toks, token{kind: tokPunct, text: string(c), pos: i})
			i++
			continue
		}
		return nil, fmt.Errorf("pos %d: unexpected character %q", i, c)
	}
	toks = append(toks, token{kind: tokEOF, pos: len(src)})
	return toks, nil
}
