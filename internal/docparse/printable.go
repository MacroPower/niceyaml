package docparse

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// CharacterError is the failure of a run that holds a character that YAML
// does not allow. [ParseLimits] reports it in place of a parse of the run
// when [Limits.Printable] is set, so the parser never reads such a run.
type CharacterError struct {
	// Token is the token of the input stream whose Origin holds the
	// character. [tokens.ForParser] has not trimmed that Origin.
	Token *token.Token
	// Index is the byte index of the character in the Origin of Token.
	Index int
	// Char is the character.
	Char rune
}

// Error returns the message of e, such as "found character U+0001 that
// YAML does not allow".
func (e *CharacterError) Error() string {
	return fmt.Sprintf("found character %U that YAML does not allow", e.Char)
}

// Unprintable returns the first character of tks that YAML 1.2 does not
// allow, as a [*CharacterError]. It returns nil when YAML allows every
// character of tks. It reads the Origin of every token, invalid tokens
// included.
//
// Outside a single-quoted or a double-quoted scalar, YAML allows only the
// characters of production [1] c-printable. Those are the tab, LF, CR,
// U+0085, and the ranges U+0020 to U+007E, U+00A0 to U+D7FF, U+E000 to
// U+FFFD, and U+10000 to U+10FFFF, each inclusive. Inside such a scalar,
// YAML refuses only a C0 control character other than the tab, LF, and CR.
// Production [2] nb-json allows every other character there for JSON
// compatibility.
//
// An invalid token counts as a quoted scalar when its Origin starts with a
// quote after its leading spaces, tabs, and line breaks. So a quoted
// scalar that lacks its closing quote fails with the error of the scanner,
// even when it holds a character that YAML allows only inside quotes. A
// byte that is not valid UTF-8 counts as allowed, because the caller
// refuses such a text before the parse.
func Unprintable(tks token.Tokens) *CharacterError {
	for _, tk := range tks {
		if tk == nil {
			continue
		}

		quoted := quotedScalar(tk)

		for i, r := range tk.Origin {
			if r == utf8.RuneError {
				continue
			}

			if quoted && !c0Control(r) || !quoted && printable(r) {
				continue
			}

			return &CharacterError{Token: tk, Index: i, Char: r}
		}
	}

	return nil
}

// quotedScalar reports whether tk is a single-quoted or a double-quoted
// scalar, or an invalid token that starts one, such as a quoted scalar
// that lacks its closing quote.
func quotedScalar(tk *token.Token) bool {
	switch tk.Type {
	case token.SingleQuoteType, token.DoubleQuoteType:
		return true
	case token.InvalidType:
		lead := strings.TrimLeft(tk.Origin, " \t\r\n")
		return strings.HasPrefix(lead, "\"") || strings.HasPrefix(lead, "'")

	default:
		return false
	}
}

// printable reports whether YAML 1.2 production [1] c-printable holds r.
func printable(r rune) bool {
	switch {
	case r == '\t', r == '\n', r == '\r', r == 0x85:
		return true
	case r >= 0x20 && r <= 0x7e:
		return true
	case r >= 0xa0 && r <= 0xd7ff:
		return true
	case r >= 0xe000 && r <= 0xfffd:
		return true
	default:
		return r >= 0x10000 && r <= utf8.MaxRune
	}
}

// c0Control reports whether r is a C0 control character other than the
// tab, LF, and CR. YAML does not allow such a character even inside
// quotes.
func c0Control(r rune) bool {
	return r < 0x20 && r != '\t' && r != '\n' && r != '\r'
}
