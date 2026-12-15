package yamlparse

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
)

// nameTab is a run of blanks of src right after a tag or the name of an
// anchor or an alias that holds a tab. [tokenize] lexes each tab of the
// run as a space.
//
// YAML ends the name of an anchor or an alias at a blank. So "&a\tb c"
// anchors the plain scalar "b c" with the name "a", and "*a\t: c" holds a
// key with the alias "a". Go-yaml's lexer ends the name at a space or a line
// break alone. It reads a tab inside the name into its Origin and drops it
// from its value. So it reads the anchor name "ab" and the value "c", and
// the alias name "a:". A space in the place of each tab ends the name
// where YAML ends it.
//
// YAML also allows blanks between an implicit key and its ":", so
// "&a \t: c" holds an empty key with the anchor "a". The lexer ends the
// name at the space there. It then refuses the tab before the ":". It
// also refuses the tab of "&a \tb: c", before the plain key "b". A space
// in the place of each tab of the run lets the lexer read both as YAML
// does.
//
// YAML ends a tag at a blank as well, so "!!map\tk: c" holds the key "k"
// under the tag "!!map". The lexer ends a tag at a space or a line break
// alone, and it reads a tab after the tag, and the text after the tab,
// into the tag. So it reads the tag "!!map\tk:" on the scalar "c". It
// also reads the tag "!!str\t#" on the scalar "c" of "k: !!str\t# c",
// and the tag "!!str\t" on a null in "k: !!str\t". A space in the place
// of each tab ends the tag where YAML ends it.
type nameTab struct {
	// The blanks of src that the run spans.
	blanks string
	// The bytes of src that the run spans.
	start, end int
	// The offset of the name, or of the tag, in the tokens of tokenize.
	// It counts the runes of src before the name, from one.
	name int
	// Whether the run follows a tag.
	tag bool
}

// nameTabs returns each run of blanks of src right after a tag or the
// name of an anchor or an alias in tks, the tokens of the scanner of
// internal/yamlscan for src, that holds a tab. After a name, it leaves
// out a run that a line break, a comment, or the end of src follows. It
// also leaves out a run that a "," or a closing bracket follows, which
// ends the name in a flow collection. The lexer reads the tabs of those
// runs as blanks. It reads each tab after a tag into the tag, so
// nameTabs keeps each run after a tag.
func nameTabs(src string, tks []scanned) []nameTab {
	var tabs []nameTab

	for i, s := range tks {
		name := s

		switch s.tk.Type {
		case token.TagType:
		case token.AnchorType, token.AliasType:
			if i+1 == len(tks) {
				continue
			}

			name = tks[i+1]
			if name.tk.Position.Line != s.tk.Position.Line {
				continue
			}

		default:
			continue
		}

		if name.text < 0 {
			continue
		}

		// The Origin of the name or the tag holds the blanks and the line
		// breaks before its text, the runes of src of the text, and the
		// blanks after it.
		runes := utf8.RuneCountInString(strings.Trim(name.tk.Origin, " \t\r\n"))

		tab, ok := runeOffset(src[name.text:], runes)
		if !ok {
			continue
		}

		tab += name.text

		after := tab + len(src[tab:]) - len(strings.TrimLeft(src[tab:], " \t"))
		if !strings.Contains(src[tab:after], "\t") {
			continue
		}

		tag := s.tk.Type == token.TagType
		if !tag && (after == len(src) || strings.IndexByte("\r\n#,]}", src[after]) >= 0) {
			continue
		}

		tabs = append(tabs, nameTab{
			blanks: src[tab:after],
			start:  tab,
			end:    after,
			name:   utf8.RuneCountInString(src[:name.text]) + 1,
			tag:    tag,
		})
	}

	return tabs
}

// spaceNameTabs returns src with a space in the place of each tab of the
// runs in tabs.
func spaceNameTabs(src string, tabs []nameTab) string {
	if len(tabs) == 0 {
		return src
	}

	b := []byte(src)
	for _, t := range tabs {
		for i := t.start; i < t.end; i++ {
			if b[i] == '\t' {
				b[i] = ' '
			}
		}
	}

	return string(b)
}

// keepNameTabs puts each run of blanks back in tks, the tokens of the
// lexer for src with a space in the place of each tab of the runs in
// tabs. The lexer puts the blanks of a run after a name at the start of
// the Origin of the token after the name. It ends the Origin of a tag
// with the first blank of a run after the tag, and it puts the other
// blanks at the start of the Origin of the token after the tag. Before a
// ":" or a line break, it leaves them out of the Origins. KeepNameTabs
// finds the name or the tag from its offset, and it puts the blanks of
// the run in the place of the spaces. A token keeps its Origin when its
// offset or its Origin does not match.
func keepNameTabs(tks token.Tokens, tabs []nameTab) token.Tokens {
	if len(tabs) == 0 {
		return tks
	}

	// The runs after the names, by the offset of the name, and after the
	// tags, by the offset of the tag.
	names := make(map[int]nameTab, len(tabs))
	tags := make(map[int]nameTab, len(tabs))

	for _, t := range tabs {
		if t.tag {
			tags[t.name] = t
		} else {
			names[t.name] = t
		}
	}

	for i, tk := range tks {
		var (
			run nameTab
			ok  bool
		)

		if tk.Type == token.TagType {
			run, ok = tags[tk.Position.Offset]
		} else if i > 0 {
			if prev := tks[i-1].Type; prev == token.AnchorType || prev == token.AliasType {
				run, ok = names[tk.Position.Offset]
			}
		}

		if !ok {
			continue
		}

		blanks := run.blanks

		if run.tag {
			held := min(len(tk.Origin)-len(strings.TrimRight(tk.Origin, " ")), len(blanks))
			tk.Origin = tk.Origin[:len(tk.Origin)-held] + blanks[:held]
			blanks = blanks[held:]
		}

		if blanks == "" || i+1 == len(tks) {
			continue
		}

		if next := tks[i+1]; strings.HasPrefix(next.Origin, strings.Repeat(" ", len(blanks))) {
			next.Origin = blanks + next.Origin[len(blanks):]
		}
	}

	return tks
}
