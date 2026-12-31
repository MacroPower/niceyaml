package main

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strings"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/finder"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

//go:embed demo.yaml
var example string

func main() {
	source := niceyaml.NewSourceFromString(example)

	// Decorate a view as a program does for the printer. The search
	// highlight blends with the token colors, and the error mark replaces
	// them.
	view := source.View()
	view.BlendOverlay(kind.GenericHighlight, finder.New().Load(source.Lines()).Find("kaffe")...)

	// Lines and columns count from 0, so this range covers "45 kr" on the
	// line that the gutter numbers 9. The overlay and the annotation take
	// the same range.
	price := position.NewRange(position.New(8, 11), position.New(8, 16))
	view.AddOverlay(kind.GenericError, price)
	view.Annotate(line.Annotation{
		Content:   "the menu board says 40 kr",
		Kind:      kind.TextError,
		Placement: line.Below,
	}, price)

	fmt.Println("\nPrint the view as plain text:")

	// String renders the view as text without styles, so the text suits a
	// log or a golden file. The carets come from the annotation. Overlays
	// do not draw carets, so the search highlight does not show.
	fmt.Println(view.String())

	fmt.Println("\nRender the same view as HTML:")
	fmt.Println(renderHTML(view))

	fmt.Println("\nRender a diff with the same function:")

	// This diff corrects the price. Hunks returns the result as a view, so
	// renderHTML takes it too. The changed lines of that view carry flags,
	// and an annotation above the first line of each hunk holds the hunk
	// header.
	after := niceyaml.NewSourceFromString(strings.Replace(example, "45 kr", "40 kr", 1))
	result, err := diff.Diff(context.Background(), source.Lines(), after.Lines())
	if err != nil {
		fmt.Println(err)

		return
	}

	fmt.Println(renderHTML(result.Hunks(1)))
}

// renderHTML renders a view as HTML. For each line that the view holds, it
// reads the flag and the row that View.Row returns. The row holds the
// segments, overlays, and annotations of the line, in the columns of the
// text that the row shows.
func renderHTML(view *line.View) string {
	var sb strings.Builder

	// A browser starts a new row at each newline in a pre element, except
	// at one directly after the start tag. The element accepts only inline
	// elements such as span, so each row is a span with a newline after it.
	sb.WriteString("<pre>\n")

	// All yields each line that the view holds with its index in the
	// content of the view. Flag and Row take that index.
	for i, ln := range view.All() {
		// A diff flags the lines that it inserts or deletes, and every
		// other line has the default flag. The class of a changed line
		// names its flag. Marker returns the diff marker of the flag, which
		// follows the line number, as in the gutter of the printer.
		flag := view.Flag(i)

		class := "line"
		if flag != line.FlagDefault {
			class += " " + flag.String()
		}

		gutter := fmt.Sprintf("%4d %s", ln.Number(), flag.Marker())

		// Row returns the line as the printer shows it. A view that clips a
		// long line, as an error excerpt does, shows a window of columns
		// around each mark with "..." in place of the rest. The row then
		// holds that text, with the annotations in the columns of that
		// text. The views of this example do not clip, so their rows show
		// every line whole.
		row := view.Row(i)

		writeNotes(&sb, len(gutter), row.Content, row.Annotations, line.Above)

		fmt.Fprintf(&sb, "<span class=%q>%s", class, gutter)

		// The row cuts the line into segments, each with one kind and one
		// set of overlays, so the renderer never reads a token. A segment
		// ends where an overlay starts or ends, so the search match cuts
		// the quoted string into three segments. Each "..." of a clipped
		// line is a segment of its own in kind.UISeparator.
		//
		// By default, the printer draws every segment of a changed line in
		// the diff kind of its flag and applies the overlays over that
		// style. Here the class of the line stands for the diff kind, so
		// the segments of a changed line do not get spans for their kinds.
		// A printer with printer.WithFlagBlend keeps the kind of each
		// segment and tints it with the diff kind. A renderer that matches
		// that printer writes the spans of the kinds on changed lines too.
		tokens := flag == line.FlagDefault

		for _, seg := range row.Segments {
			sb.WriteString(renderSegment(seg, tokens))
		}

		sb.WriteString("</span>\n")

		writeNotes(&sb, len(gutter), row.Content, row.Annotations, line.Below)
	}

	sb.WriteString("</pre>")

	return sb.String()
}

// writeNotes writes the rows of the annotations on one side of a line. The
// class of each row is the kind that its annotations render in. The padding
// of a row covers the gutter and the cells before the column of the row.
func writeNotes(sb *strings.Builder, gutter int, content string, notes line.Annotations, placement line.Placement) {
	// Groups returns one group of annotations for each kind, in the order
	// that the printer draws them, so the errors below a line come first.
	// DefaultAnnotation lays out the rows of one group as the printer does
	// by default, and it returns them as text without styles. Any renderer
	// can call it, so the carets and the padding here match those of the
	// printer.
	for _, group := range notes.Groups(placement) {
		ctx := printer.AnnotationContext{Content: content, Annotations: group, Placement: placement}

		for _, row := range printer.DefaultAnnotation(ctx) {
			// A column counts runes, and ColWidth returns the width in
			// cells of the text before the column. A rune two cells wide
			// thus adds two spaces.
			pad := strings.Repeat(" ", gutter+ctx.ColWidth(row.Col))
			text := html.EscapeString(row.Marker + row.Text)
			fmt.Fprintf(sb, "<span class=%q>%s%s</span>\n", group[0].RenderKind(), pad, text)
		}
	}
}

// renderSegment renders the text of one segment inside a span for each
// overlay that covers it. With tokens set, a span with the class of the
// segment kind wraps the result, except for kind.Text.
func renderSegment(seg line.Segment, tokens bool) string {
	// The text holds the source as written, control characters included.
	// Control replaces each control character with one visible rune, as the
	// printer does, so the carets of DefaultAnnotation align with the runes
	// that they mark. EscapeString then escapes the text for HTML.
	out := html.EscapeString(escape.Control(seg.Text))

	// The overlays nest as the doc of View.Segments shows, with the last
	// one innermost. The overlay that the printer applies last thus wins in
	// CSS too. Each overlay is a span and not a mark element, because
	// browsers give every mark element a color and a background of their
	// own. A renderer that writes inline colors instead, blends included,
	// reads the style of each segment from Printer.Segments.
	for _, ov := range slices.Backward(seg.Overlays) {
		class := string(ov.Kind)
		if ov.Blend {
			class += " blend"
		}

		out = fmt.Sprintf("<span class=%q>%s</span>", class, out)
	}

	// The spaces around a token have the kind kind.Text. Every other kind
	// inherits from it, so the style of the page covers them without a span.
	if tokens && seg.Kind != kind.Text {
		out = fmt.Sprintf("<span class=%q>%s</span>", seg.Kind, out)
	}

	return out
}
