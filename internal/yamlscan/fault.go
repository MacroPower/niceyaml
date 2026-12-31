package yamlscan

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// The messages of the invalid tokens whose fault lies right after the end
// of their Origin. The scanner builds each of these tokens from its origin
// buffer before the rune of the fault joins it.
const (
	// The Origin ends with the backslash, and the fault is the escape
	// character after it. The message names that character after the
	// prefix and a space.
	unknownEscapeMessage = "found unknown escape character"

	// The Origin ends before the backslash of the escape, and the fault is
	// that backslash, which opens the next token.
	shortUTF16Message     = "not enough length for escaped UTF-16 character"
	shortSurrogateMessage = "not enough length for escaped UTF-16 surrogate pair"
	afterHighMessage      = "found unexpected character after high surrogate for UTF-16 surrogate pair"
	lowAfterHighMessage   = "found unexpected low surrogate after high surrogate"
	shortUTF32Message     = "not enough length for escaped UTF-32 character"

	// The Origin ends with the line break before a "---" or "..." marker
	// inside a quoted scalar, and the fault is the marker.
	documentMarkerMessage = "found unexpected document separator"
)

// FaultPlace returns the place of the fault of tk when the fault lies
// right after the end of its Origin. It returns nil for every other token.
//
// Tokenize places each token at the rune where its text starts, invalid
// tokens too. For some of them, the scanner finds the fault in the rune
// right after the Origin. A bad escape or a "---" or "..." marker inside a
// quoted scalar gives such a token. In "a: \"xyz \\q\"", the Origin of the
// token ends with the backslash, and the fault is the "q".
//
// FaultPlace knows these tokens by their Error. It counts from the
// Position of tk over its text, as Tokenize counts, so a CRLF moves the
// place one line. The result names the place where the token after tk
// starts in the stream of Tokenize.
func FaultPlace(tk *token.Token) *token.Position {
	if tk == nil || tk.Position == nil || tk.Type != token.InvalidType || !faultAfterOrigin(tk.Error) {
		return nil
	}

	c := cursor{line: tk.Position.Line, col: tk.Position.Column, off: tk.Position.Offset - 1}
	c.over(strings.TrimLeft(tk.Origin, " \t\r\n"))

	place := *tk.Position
	place.Line, place.Column, place.Offset = c.line, c.col, c.off+1

	return &place
}

// faultAfterOrigin reports whether msg is the message of an invalid token
// whose fault lies right after the end of its Origin.
func faultAfterOrigin(msg string) bool {
	switch msg {
	case shortUTF16Message, shortSurrogateMessage, afterHighMessage,
		lowAfterHighMessage, shortUTF32Message, documentMarkerMessage:
		return true
	}

	return strings.HasPrefix(msg, unknownEscapeMessage+" ")
}
