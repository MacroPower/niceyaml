// Package blankline holds the rules of the go-yaml printer for blank lines
// and empty lines. The printer adds blank lines when it prints a tree, and
// it drops empty lines from a block scalar.
//
// The printer writes a blank line before some keys and comment lines that
// sit two or more lines after the token before them. Code that prints a
// tree, or changes a tree that the printer writes, calls [After] to learn
// where the printer adds a line, rather than repeating the rule. [Drop]
// rewrites a tree so that the printer does not add such a line.
//
// The printer also trims every space and then every "\n" from the end of
// the text of a block scalar. So it drops the empty lines without spaces
// after the last line with content. The value of a block scalar with the
// keep indicator "+" holds a line break for each of those lines.
//
// [Keep] adds the indentation of such a scalar to those lines, so that the
// printer writes each of them. [Bare] removes the spaces that Keep adds.
// [EndsAtContent] reports whether a scalar lacks those lines. Each of these
// functions tells an empty line from a line with content by the indentation
// that [Indent] returns.
//
//	blank := blankline.After(doc)
//	tk := lit.Value.GetToken()
//	tk.Origin = blankline.Keep(tk.Origin, lit.Value.Value, blank[tk])
package blankline
