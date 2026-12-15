package yamlparse

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// nameTab is a run of tabs of src right after the name of an anchor or an
// alias, which [tokenize] lexes as spaces.
//
// YAML ends the name of an anchor or an alias at a blank. So "&a\tb c"
// anchors the plain scalar "b c" with the name "a", and "*a\t: c" holds a
// key with the alias "a". Go-yaml's lexer ends the name at a space or a line
// break alone. It reads a tab inside the name into its Origin and drops it
// from its value. So it reads the anchor name "ab" and the value "c", and
// the alias name "a:". A space in the place of each tab ends the name
// where YAML ends it.
type nameTab struct {
	// The bytes of src that the tabs span.
	start, end int
	// The offset of the name in the tokens of tokenize. It counts the
	// runes of src before the name, from one.
	name int
}

// nameTabs returns each run of tabs of src right after the name of an anchor or an
// alias in tks, the tokens of the scanner of internal/yamlscan for src. It
// returns only the runs that the lexer reads into the name. The lexer ends
// the name at a space, a line break, a comment, and the end of src. In a
// flow collection, it also ends the name at a "," and at a closing
// bracket. So nameTabs leaves out a run of tabs that one of those follows.
func nameTabs(src string, tks []scanned) []nameTab {
	var tabs []nameTab

	for i, s := range tks {
		if s.tk.Type != token.AnchorType && s.tk.Type != token.AliasType || i+1 == len(tks) {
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

		tabs = append(tabs, nameTab{
			start: tab,
			end:   after,
			name:  utf8.RuneCountInString(src[:name.text]) + 1,
		})
	}

	return tabs
}

// spaceNameTabs returns src with a space in the place of each tab of tabs.
func spaceNameTabs(src string, tabs []nameTab) string {
	if len(tabs) == 0 {
		return src
	}

	b := []byte(src)
	for _, t := range tabs {
		for i := t.start; i < t.end; i++ {
			b[i] = ' '
		}
	}

	return string(b)
}

// keepNameTabs puts each run of tabs back in tks, the tokens of the lexer
// for src with a space in the place of each tab of tabs. The lexer puts
// those spaces at the start of the Origin of the token after the name.
// Before a ":", it leaves the spaces out of the Origins. KeepNameTabs
// finds the name from its offset, and it puts the tabs in the place of
// the spaces. A token keeps its Origin when its offset or its Origin does
// not match.
func keepNameTabs(tks token.Tokens, tabs []nameTab) token.Tokens {
	if len(tabs) == 0 {
		return tks
	}

	// The count of the tabs after each name, by the offset of the name.
	names := make(map[int]int, len(tabs))
	for _, t := range tabs {
		names[t.name] = t.end - t.start
	}

	for i, tk := range tks {
		n := names[tk.Position.Offset]
		if i == 0 || i+1 == len(tks) || n == 0 {
			continue
		}

		if prev := tks[i-1].Type; prev != token.AnchorType && prev != token.AliasType {
			continue
		}

		if next := tks[i+1]; strings.HasPrefix(next.Origin, strings.Repeat(" ", n)) {
			next.Origin = strings.Repeat("\t", n) + next.Origin[n:]
		}
	}

	return tks
}
