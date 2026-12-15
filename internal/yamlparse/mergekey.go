package yamlparse

import (
	"github.com/goccy/go-yaml/token"
)

// mergeKeyPlace is the place of a "<<" key, for tokenize. The scanner of
// internal/yamlscan and go-yaml's lexer number the lines alike, but the
// lexer counts the columns after a tag one short. So a mergeKeyPlace
// names a "<<" by its line and its rank among the "<<" scalars of that
// line, as [lessLessScalars] counts them.
//
//nolint:unused // The fields tell the keys of the map apart.
type mergeKeyPlace struct {
	// The line of the "<<".
	line int
	// The count of the "<<" scalars before it on its line.
	rank int
}

// lessLessScalars counts the plain "<<" scalars on each line of a list of
// tokens. The scanner and the lexer read the same scalars, so their
// counts agree on each line. A "<<" that a ":" follows on its line is a
// merge key to both, and each other plain "<<" is a string to the lexer.
// The name of an anchor or of an alias does not count.
type lessLessScalars map[int]int

// rank returns the count of the "<<" scalars before tk on its line, and
// it counts tk. It reports false when tk is not a plain "<<" scalar.
// After is the token before tk, or nil.
func (l lessLessScalars) rank(tk, after *token.Token) (mergeKeyPlace, bool) {
	if tk.Value != "<<" || tk.Type != token.StringType && tk.Type != token.MergeKeyType ||
		after != nil && (after.Type == token.AnchorType || after.Type == token.AliasType) {
		return mergeKeyPlace{}, false
	}

	line := tk.Position.Line
	place := mergeKeyPlace{line: line, rank: l[line]}
	l[line]++

	return place, true
}

// mergeTagKeys returns the place of each merge key in tks, the tokens of
// the scanner of internal/yamlscan, whose node holds a merge tag.
// Comments and an anchor can stand between the tag and the key, as in
// "? !!merge &x\n  <<". The scanner makes a merge key of a "<<" after a
// tag only when the tag is "!" or names the merge tag. So each tag other
// than "!" before a merge key is a merge tag, except a tag on an earlier
// line of a block mapping. That tag can belong to the mapping, as "!t"
// does in "!t\n<<\t: x". The scanner ignores it and reads a merge key
// there anyway, so tokenize makes a merge key of that "<<" as well.
func mergeTagKeys(tks []scanned) map[mergeKeyPlace]bool {
	places := map[mergeKeyPlace]bool{}
	scalars := lessLessScalars{}

	for i, s := range tks {
		var after *token.Token

		if i > 0 {
			after = tks[i-1].tk
		}

		place, ok := scalars.rank(s.tk, after)
		if !ok || s.tk.Type != token.MergeKeyType {
			continue
		}

		if tag := propsBefore(tks, i); tag >= 0 && tks[tag].tk.Type == token.TagType && tks[tag].tk.Value != "!" {
			places[place] = true
		}
	}

	return places
}

// propsBefore returns the index of the last token before tks[i] that is
// not a comment, an anchor, or the name of an anchor, or -1 when there is
// none.
func propsBefore(tks []scanned, i int) int {
	j := i - 1
	for j >= 0 {
		switch {
		case tks[j].tk.Type == token.CommentType, tks[j].tk.Type == token.AnchorType:
			j--
		case tks[j].tk.Type == token.StringType && j > 0 && tks[j-1].tk.Type == token.AnchorType:
			j -= 2
		default:
			return j
		}
	}

	return -1
}

// mergeKeysAfterTags returns tks, the tokens of go-yaml's lexer, with the
// "<<" at each of places made a merge key when the lexer reads a plain
// scalar after a tag there. Places holds the place of each merge key after
// a merge tag that the scanner of internal/yamlscan reads, as
// [mergeTagKeys] returns them.
//
// The lexer makes a merge key of a "<<" only when a ":" follows it on its
// line. So it reads the "<<" of "? !!merge <<\n: {a: 1}" and of
// "? !!merge\n  <<\n: {a: 1}" as a plain scalar. The parser then refuses
// the merge tag with "could not find merge key", but the scanner reads a
// merge of {a: 1}. The formatter of internal/yamldecode writes such a key
// under its `?` in the text that the decoder hands an unmarshaler. The
// decoder reads that text with [ParseBytes]. A "<<" after the tag "!", or
// without a tag, keeps the reading of the lexer, because go-yaml reads it
// as a string. The formatter writes a "<<" string key that way.
//
// MergeKeysAfterTags finds the "<<" of each merge key by its place, so a
// tagged "<<" string on the line of a merge key keeps its reading, as in
// "{a: !!str <<, ? !!merge <<\n  : {b: 1}}".
func mergeKeysAfterTags(tks token.Tokens, places map[mergeKeyPlace]bool) token.Tokens {
	if len(places) == 0 {
		return tks
	}

	scalars := lessLessScalars{}

	for i, tk := range tks {
		var after *token.Token

		if i > 0 {
			after = tks[i-1]
		}

		place, ok := scalars.rank(tk, after)
		if !ok || !places[place] || tk.Type != token.StringType || !lexedAfterTag(tks, i) {
			continue
		}

		tk.Type = token.MergeKeyType
		tk.CharacterType = token.CharacterTypeMiscellaneous
		tk.Indicator = token.NotIndicator
	}

	return tks
}

// lexedAfterTag reports whether the last token before tks[i], the tokens
// of go-yaml's lexer, that is not a comment, an anchor, or the name of an
// anchor is a tag.
func lexedAfterTag(tks token.Tokens, i int) bool {
	j := i - 1
	for j >= 0 {
		switch {
		case tks[j].Type == token.CommentType, tks[j].Type == token.AnchorType:
			j--
		case tks[j].Type == token.StringType && j > 0 && tks[j-1].Type == token.AnchorType:
			j -= 2
		default:
			return tks[j].Type == token.TagType
		}
	}

	return false
}
