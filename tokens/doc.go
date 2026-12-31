// Package tokens reads the token streams of YAML files. It also prepares a
// stream for the go-yaml parser, shifts the positions of a cut stream, and
// trims line endings.
//
// # Tokenizing
//
// [Tokenize] returns the token stream for the text of a YAML file:
//
//	tks := tokens.Tokenize("key: value")
//
// The tokens hold the text of the file, whitespace included, and the
// position of each token names the rune where its text starts. [Tokenize]
// describes the text and the positions, and how its tokens differ from
// those of the go-yaml lexer.
//
// # Parser Input
//
// The go-yaml parser rejects some valid documents in a stream from
// [Tokenize], and in the tokens of a [go.jacobcolvin.com/niceyaml.Source].
// Hand the parser the stream that [ForParser] returns:
//
//	f, err := parser.Parse(tokens.ForParser(src.Tokens()), parser.ParseComments)
//
// The parser then builds the tree that go-yaml builds from the text. For
// the tree of [go.jacobcolvin.com/niceyaml.Source.File], take the File of
// a second Source, as Source.File describes.
//
// # Line Endings
//
// The go-yaml lexer keeps line endings in a token's Origin. A line ends
// with "\n", "\r\n", or a bare "\r". [TrimLineEnding] strips any of these
// endings, so callers can measure and compare content consistently.
//
// # Multi-Document YAML
//
// This package does not split a stream into documents. A cut at the "---"
// and "..." markers can give other documents than the parse does.
// [go.jacobcolvin.com/niceyaml.Source.AllDocuments] returns each document,
// including the documents that the parser rejects. The
// [go.jacobcolvin.com/niceyaml.Node.Tokens] of a document hold its tokens
// with the positions that they have in the whole stream. [ResetPositions]
// clones them with positions that count from line 1, as a fresh tokenize
// of their text does:
//
//	src := niceyaml.NewSourceFromString(text)
//	for _, doc := range src.AllDocuments() {
//		standalone := tokens.ResetPositions(doc.Tokens())
//	}
package tokens
