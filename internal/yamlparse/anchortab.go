package yamlparse

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// anchorTab is a tab of src right after the name of an anchor, which
// [tokenize] lexes as a space.
//
// YAML ends the name of an anchor at a blank, so "&a\tb c" anchors the
// plain scalar "b c" with the name "a". Go-yaml's lexer ends the name at a
// space or a line break alone. It reads a tab inside the name into its
// Origin and drops it from its value. So it reads the anchor name "ab"
// and the value "c". A space in the place of the tab ends the name where
// YAML ends it.
type anchorTab struct {
	// The byte of src at the tab.
	tab int
	// The offset of the name of the anchor in the tokens of tokenize. It
	// counts the runes of src before the name, from one.
	name int
}

// anchorTabs returns each tab of src right after the name of an anchor in
// tks, the tokens of the scanner of internal/yamlscan for src. It returns
// only the tabs that the lexer reads into the name. The lexer ends the
// name at a space, a line break, a comment, and the end of src. In a flow
// collection, it also ends the name at a "," and at a closing bracket. So
// anchorTabs leaves out a run of tabs that one of those follows.
func anchorTabs(src string, tks []scanned) []anchorTab {
	var tabs []anchorTab

	for i, s := range tks {
		if s.tk.Type != token.AnchorType || i+1 == len(tks) {
			continue
		}

		name := tks[i+1]
		if name.text < 0 || name.tk.Position.Line != s.tk.Position.Line {
			continue
		}

		// The Origin of the name holds the runes of src from the text of
		// the name on, and the blanks after the name.
		runes := utf8.RuneCountInString(strings.TrimRight(name.tk.Origin, " \t\r\n"))

		tab, ok := runeOffset(src[name.text:], runes)
		if !ok {
			continue
		}

		tab += name.text

		after := tab + len(src[tab:]) - len(strings.TrimLeft(src[tab:], "\t"))
		if tab == after || after == len(src) || strings.IndexByte(" \r\n#,]}", src[after]) >= 0 {
			continue
		}

		tabs = append(tabs, anchorTab{
			tab:  tab,
			name: utf8.RuneCountInString(src[:name.text]) + 1,
		})
	}

	return tabs
}

// spaceAnchorTabs returns src with a space in the place of each of tabs.
func spaceAnchorTabs(src string, tabs []anchorTab) string {
	if len(tabs) == 0 {
		return src
	}

	b := []byte(src)
	for _, t := range tabs {
		b[t.tab] = ' '
	}

	return string(b)
}

// keepAnchorTabs puts each of tabs back in tks, the tokens of the lexer for
// src with a space in the place of each of tabs. The lexer puts that space
// at the start of the Origin of the token after the name of the anchor.
// KeepAnchorTabs finds the name from its offset, and it puts the tab in
// the place of the space. A token keeps its Origin when its offset or its
// Origin does not match.
func keepAnchorTabs(tks token.Tokens, tabs []anchorTab) token.Tokens {
	if len(tabs) == 0 {
		return tks
	}

	names := make(map[int]bool, len(tabs))
	for _, t := range tabs {
		names[t.name] = true
	}

	for i, tk := range tks {
		if i == 0 || i+1 == len(tks) || tks[i-1].Type != token.AnchorType || !names[tk.Position.Offset] {
			continue
		}

		if next := tks[i+1]; strings.HasPrefix(next.Origin, " ") {
			next.Origin = "\t" + next.Origin[1:]
		}
	}

	return tks
}
