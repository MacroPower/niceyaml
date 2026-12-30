// Package line provides line-by-line access to go-yaml tokens.
//
// # Token Splitting
//
// [NewLines] cuts [token.Tokens] into one [Line] per source line, and the
// lines keep references to the original tokens. YAML tokens such as block
// scalars and multiline strings can span several lines, but diffing and
// printing work one line at a time.
//
// Consider this YAML input with a block scalar:
//
//	┌───────────────────────────┐
//	│foo: |-                    │
//	│  hello                    │
//	│  world                    │
//	└───────────────────────────┘
//
// The go-yaml lexer produces a single token for the content of the block
// scalar. That token spans several lines:
//
//	┌──────┬────────────┬───────┐
//	│String│MappingValue│Literal│
//	├──────┴────────────┴───────┤
//	│String                     │
//	│                           │
//	└───────────────────────────┘
//
// [NewLines] cuts the tokens at line boundaries, and every part keeps a
// reference to its source token.
//
//	┌──────┬────────────┬───────┐
//	│String│MappingValue│Literal│
//	├──────┴────────────┴───────┤
//	│String                     │
//	├───────────────────────────┤
//	│String                     │
//	└───────────────────────────┘
//
// # Lines
//
// [Lines] is the ordered collection of [Line] values that a
// [go.jacobcolvin.com/niceyaml.Source] holds. It holds the tokens of each
// line and does not know about YAML documents, parsing, or files. A Lines
// value can therefore describe content that is not a YAML document, such
// as a diff that interleaves lines from two revisions.
//
// Create a Lines value from tokens and range over it:
//
//	tks := tokens.Tokenize(input)
//	lines := line.NewLines(tks)
//
//	for _, l := range lines.All() {
//		fmt.Printf("%d: %s\n", l.Number(), l.Content())
//	}
//
// Position-based token lookup uses [position.Position] values:
//
//	tk := lines.TokenAt(position.New(2, 4))  // Line 2, column 4, both counted from 0.
//	ranges := lines.TokenRanges(tk)          // Every line with runes of the token.
//	content := lines.ContentRanges(tk)       // The same without surrounding spaces and tabs.
//
// Each of these lookups finds its lines and its columns by a search, so it
// does not read every token. A lookup in a document minified onto one line
// thus takes about as long as in the same document with one value on each
// line.
//
// [Lines.TokenRanges] and [Lines.ContentRanges] search by the offset of
// the token, and they read the tokens that share that offset one by one.
// Every token without a position counts at offset 0. A lookup among such
// tokens thus takes time in proportion to their number.
//
// [Lines.Tokens] reverses the split. A token that the split cut across
// lines appears once in the result, which holds the lexer's original
// tokens in their original order.
//
// The lines never change after [NewLines] creates them, and code outside
// this package cannot add to, remove from, or reorder a Lines value. The
// finder and diff packages read one as it is, and any number of views can
// share it. [Collect] builds a Lines value from the lines of other values,
// the way that a diff interleaves two revisions. The result shares the
// lines with the values that they came from.
//
// A [Line] exposes its tokens in two forms. [Line.Tokens] returns the
// per-line parts, whose positions describe the line. [Line.SourceTokens]
// returns the lexer's original tokens, so every line that a token touches
// returns that token. [Line.TokenAt] looks up the source token at a
// column, and [Line.TokenSpan] and [Line.ContentSpan] find the columns
// that a token occupies on the line.
//
// [Line.Runes] iterates over the runes of the line by column. It yields
// the line ending as a single '\n' whether the source used LF, CRLF, or a
// bare CR. The column of that '\n' is thus always [Line.Width].
//
// [Line.Kind] returns the [kind.Kind] that the text of a token on the line
// renders with. It reads the kind from the type of the token and from its
// neighbors. A scalar before a colon is a mapping key, and the name after
// an anchor takes the kind of the anchor. [TokenKind] reads the kind of a
// token of a whole stream the same way.
//
// Every token that the package returns belongs to its line. Treat the
// tokens as read-only, and call [token.Token.Clone] before you modify one.
//
// # Views
//
// A [View] is what the printer renders. It is a Lines value together with
// the decoration of one rendering. [NewView] creates a view over any
// Lines, and [go.jacobcolvin.com/niceyaml.Source.View] returns one over
// the lines of a source. The view shares the lines and owns the
// decoration. Creating a view builds an index of the lines but does not
// copy their content, and decorating one view does not change another:
//
//	view := line.NewView(lines)
//
// [Annotations] add extra content above or below a line, such as an error
// message, a hint, or context. An [Annotation] takes a [Placement] of
// [Above] or [Below], and its Kind names the style that it renders in, as
// the Kind of an [Overlay] does. An annotation with the zero Kind renders
// in [kind.UIAnnotation].
//
// The Cols of an annotation name the columns of the line that it labels.
// Below the line, a renderer draws a caret under each cell of those
// columns, so a rune that takes two cells gets two carets. The content
// follows the carets. [View.Annotate] labels a [position.Range], such as a
// search match or the range of a node, and sets Cols from it:
//
//	view.Annotate(line.Annotation{
//	    Content:   "missing required field",
//	    Kind:      kind.TextError,
//	    Placement: line.Below,
//	}, errorRange)
//
// A range that spans several lines gets an annotation on each line that it
// covers, and the first of them carries the content. A range that does not
// cover any column, such as the point of a diagnostic, gets one annotation
// of zero width at its start. [View.AnnotateLine] adds an annotation to
// one line with the Cols that the caller sets:
//
//	view.AnnotateLine(i, line.Annotation{
//	    Content:   "Bestseller.",
//	    Placement: line.Above,
//	    Cols:      position.NewSpan(6, 6),
//	})
//
// [Overlays] define column ranges with associated styles. Their main use
// is highlighting. An [Overlay] replaces the style underneath it. With
// Blend set, it mixes with that style instead, so a search highlight keeps
// the token color that it covers. [View.AddOverlay] adds an overlay to each
// line where a range covers a column, and [View.BlendOverlay] adds them
// with Blend set:
//
//	view.AddOverlay(kind.GenericError, errorRange)
//	view.BlendOverlay(kind.GenericHighlight, matches...)
//
// An overlay does not draw a caret, so a range shows in plain output only
// when an annotation labels the same columns. View.Annotate takes the
// range that View.AddOverlay takes and labels every line that the range
// covers.
//
// [View.Segments] cuts a line into the runs that one kind and one set of
// overlays style, each with its text. A renderer that writes HTML, or any
// other format, styles the line from its segments and its flag alone. The
// View.Segments doc shows a renderer that nests the overlays of each
// segment in the order that the printer applies them. [View.Row] returns
// the segments, overlays, and annotations of a line as the printer shows
// them. When a clip shortens the line, their columns are those of the
// shortened row.
//
// [Flag] values categorize lines for special handling. A diff marks lines
// with [FlagInserted] and [FlagDeleted]:
//
//	view.SetFlag(i, line.FlagInserted) // Show with a "+" marker.
//	view.SetFlag(i, line.FlagDeleted)  // Show with a "-" marker.
//
// [Flag.Marker] returns the marker of a flag. [View.String] and the
// printer write it beside the number of the line, and a program that
// renders a view itself can read it too.
//
// To render the same content two different ways, take two views of it.
// [View.Clone] copies a view with its decoration. [View.Slice] returns a
// view of the lines within some spans, with their decoration. [View.Hunks]
// returns a view of the decorated lines with context lines around each.
// [View.Clip] cuts columns the way that Hunks cuts lines, so a long line
// shows a window of columns around each mark on it. An error excerpt clips
// its hunks this way.
//
// [Lines.All] yields every line, and [View.All] yields every line that the
// view holds. [Lines.Within] and [View.Within] yield the lines within some
// spans, and each yields an empty sequence when it gets zero spans. A view
// that [View.Slice] or [NewViewWithin] creates from an empty list of spans
// is empty. The [position.ContextSpans] of a search without matches are
// nil, so a slice by them is empty and does not render anything.
//
// The finder and diff packages read a [Sequence]. Both Lines and a [*View]
// implement it. A view yields the lines that it holds with the indices
// that they have in its content. A search of a slice therefore returns
// ranges that apply to the slice, and a diff of two slices compares the
// lines that they hold.
//
// [View.String] renders a view as plain text, without escape sequences.
// Each line follows its number. The annotations above it render on rows of
// their own, one row for each kind. Below the line, each run of columns
// that annotations of one kind label gets a row of its own. The row holds
// carets under the run and the contents of those annotations after the
// carets. A line that the view clips renders as its windows, with "..." in
// place of each run of columns that they leave out.
//
// A bar separates each number from its line, and the marker of an inserted
// or a deleted line takes the place of the bar. The plain text of a diff
// thus distinguishes the old line from the new one:
//
//	fmt.Println(hunks.String())
//	//      | @@ -1,4 +1,5 @@
//	//    1 | name: web
//	//    2 - replicas: 3
//	//    2 + replicas: 5
//	//    3 | ports:
//	//    4 |   - 80
//	//    5 +   - 443
//
// View.String shows the flags and the annotations of a view but not its
// overlays. A range thus shows in plain text only when an annotation
// labels it.
//
// The plain text of View.String is the rendering that
// [go.jacobcolvin.com/niceyaml.FormatError] prints for the excerpt of a
// bound error. It suits a log or a golden file. A printer renders the same
// view with styles.
package line
