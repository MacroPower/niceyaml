// Package escape draws the control characters of a text as visible
// characters.
//
// A terminal acts on the control characters it receives. An escape
// sequence can clear the screen or move the cursor. A carriage return lets
// the text after it overwrite the start of its row. Text that a program
// did not write can hold either. The error of an unmarshaler that quotes a
// value of the document is such a text, and so is the name of a file.
//
// [go.jacobcolvin.com/niceyaml.FormatError] and
// [go.jacobcolvin.com/niceyaml/printer.Printer.PrintError] escape the text
// they draw, with the functions of this package. A program that draws an
// error itself passes each text it shows through the function that fits
// the text, as a listing with one row per problem does:
//
//	for problem := range niceyaml.Problems(err) {
//		fmt.Println(escape.Line(problem.Message()))
//	}
//
// [Control] lists the characters that it replaces. They include the
// bidirectional overrides, which can make a name read as another. Control
// puts one rune in place of each character, so every other rune of the
// text keeps its column.
//
// # Rows and Tabs
//
// A line feed and a tab are C0 controls, so Control draws them as "␊" and
// "␉". The picture of a tab suits the excerpt of an error, where a tab is
// often the fault and the reader wants to see it. In a name or a message,
// a tab is layout instead, because it aligns the text after it. A line
// feed in a message is layout too, because it starts a new row.
//
// In a valid document, a tab in a block scalar also aligns text. A viewer
// of such a document therefore sets a tab width with
// [go.jacobcolvin.com/niceyaml/printer.WithTabWidth]. The printer then
// draws each tab of the content as spaces up to a tab stop.
//
// A program picks the function by the rows that its text takes. [Line]
// suits text that takes one row, such as the name of a source or a message
// on a row of its own. It draws each tab as spaces and each line feed as
// "␊", so a line feed does not start a new row. [Message] suits text that
// keeps its rows, such as each message of an error tree. It draws each tab
// as spaces too, but it keeps each line feed as a line break.
//
// FormatError draws each name with Line and each message of its tree with
// Message. A renderer that calls the same functions thus draws the text as
// the library does.
package escape
