package yamlscan

import (
	"io"

	"github.com/goccy/go-yaml/token"
)

// Tokenize split to token instances from string
func Tokenize(src string) token.Tokens {
	var s Scanner
	s.Init(src)
	var tokens token.Tokens
	for {
		subTokens, err := s.Scan()
		if err == io.EOF {
			break
		}
		tokens.Add(subTokens...)
	}
	switch {
	case len(tokens) > 0:
		// niceyaml: the last token takes the text that ends the input,
		// because the last scan did not hold a token to take it. The settle
		// pass then places the restored whitespace, and the position pass
		// counts the positions from the joined origins.
		tokens[len(tokens)-1].Origin += s.rest
		settleWhitespace(tokens, s.drops)
		setPositions(tokens)
		// niceyaml: refuse each token that the go-yaml parser misreads,
		// with the positions that the check of a line needs.
		refuseMisreads(tokens)
	case src != "":
		// niceyaml: a source of whitespace alone, which the scan does not
		// emit a token for, gets one token that holds its text.
		tokens = token.Tokens{{
			Type:          token.StringType,
			CharacterType: token.CharacterTypeMiscellaneous,
			Indicator:     token.NotIndicator,
			Value:         src,
			Origin:        src,
			Position:      &token.Position{Line: 1, Column: 1, Offset: 1},
		}}
	}
	return tokens
}
