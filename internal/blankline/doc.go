// Package blankline holds the rules for the blank lines that the go-yaml
// printer adds to a tree and the empty lines that it drops from a block
// scalar.
//
// The printer writes a blank line before some keys and comment lines that
// sit two or more lines after the token before them. Code that prints a
// tree, or changes a tree that the printer writes, calls [After] to learn
// where the printer adds a line, rather than repeating the rule. [Drop]
// rewrites a tree so that the printer does not add such a line.
//
// The printer also trims every space and then every "\n" from the end of
// the text of a block scalar. So it drops the empty lines after the last
// line with content. A block scalar with the keep indicator "+" reads each
// of those lines as a line break of its value. [Keep] rewrites the text of
// such a scalar so that the printer writes each of them. [Bare] turns the
// lines of that text back into empty lines without spaces.
// [EndsAtContent] reports whether a scalar lacks those lines. Each of them
// finds the empty lines of a scalar by the indentation that [Indent]
// returns.
//
//	blank := blankline.After(doc)
//	tk := lit.Value.GetToken()
//	tk.Origin = blankline.Keep(tk.Origin, lit.Value.Value, blank[tk])
package blankline
