package layermerge

import "strings"

// Text returns the YAML text of a document that holds v below preamble, in
// block style, with one entry or element on each line. An entry that a
// layer removed does not take a line. For a nil v, the document holds only
// the preamble.
func Text(preamble string, v *Value) string {
	var b builder

	w := writer{sb: &b}

	b.writeString(preamble)
	w.document(v)

	return b.text.String()
}

// Size returns the count of the bytes that [Text] writes for v, and the
// count of the levels of mappings and sequences that v nests. With element
// set, v is an element of a sequence, and otherwise it is the value of a
// key. The entries and the elements of v lie at indent. That indent is two
// more than the indent of the key, or of the "-" of the element. The bytes
// start after the ":" of the key or after the "-", and they include the
// line break that ends v. For a nil v, Size returns zero for both counts.
func Size(v *Value, indent int, element bool) (int, int) {
	if v == nil {
		return 0, 0
	}

	var c counter

	w := writer{sb: &c}
	w.nested(v, indent, element)

	return int(c), v.levels()
}

// documentSize returns the count of the bytes that [Text] writes for v as
// the content of a document, without a preamble.
func documentSize(v *Value) int {
	var c counter

	w := writer{sb: &c}
	w.document(v)

	return int(c)
}

// levels returns the count of the levels of mappings and sequences that v
// nests. It returns zero for a scalar or a null. For a mapping or a
// sequence, it returns one more than the levels of its deepest entry or
// element.
func (v *Value) levels() int {
	if v.kind != kindMapping && v.kind != kindSequence {
		return 0
	}

	deepest := 0

	for _, entry := range v.entries {
		if !entry.removed {
			deepest = max(deepest, entry.value.levels())
		}
	}

	for _, item := range v.items {
		deepest = max(deepest, item.levels())
	}

	return deepest + 1
}

// textSink takes the text that a [writer] writes. A [builder] keeps the
// text, and a [counter] counts its bytes.
type textSink interface {
	writeString(s string)
	writeByte(c byte)
}

// builder is a [textSink] that keeps the text written to it.
type builder struct {
	text strings.Builder
}

func (b *builder) writeString(s string) {
	b.text.WriteString(s)
}

func (b *builder) writeByte(c byte) {
	b.text.WriteByte(c)
}

// counter is a [textSink] that counts the bytes written to it.
type counter int

func (c *counter) writeString(s string) {
	*c += counter(len(s))
}

func (c *counter) writeByte(byte) {
	*c++
}

// writer writes a [Value] to its sink as the text of a YAML document, in
// block style, with one entry or element on each line. [Text] and [Size]
// share it, so the size of a value is the length of its text.
type writer struct {
	sb textSink
}

// document writes v as the content of a document. It does not write
// anything for a nil v.
func (w *writer) document(v *Value) {
	switch {
	case v == nil:
	case !v.block():
		w.sb.writeString(v.inline(false))
		w.sb.writeByte('\n')

	default:
		if v.tag != "" {
			w.sb.writeString(v.tag)
			w.sb.writeByte('\n')
		}

		w.block(v, 0, false)
	}
}

// block writes the lines of v, a mapping or a sequence that is not empty,
// at indent. With first set, the first line continues the current line, as
// the first entry of a mapping follows the "-" of its element. An entry
// that a layer removed does not take a line.
func (w *writer) block(v *Value, indent int, first bool) {
	for _, entry := range v.entries {
		if entry.removed {
			continue
		}

		w.pad(indent, first)

		first = false

		w.sb.writeString(entry.key)
		w.sb.writeByte(':')
		w.nested(entry.value, indent+2, false)
	}

	for _, item := range v.items {
		w.pad(indent, first)

		first = false

		w.sb.writeByte('-')
		w.nested(item, indent+2, true)
	}
}

// pad writes the indentation of a line. It skips the indentation when
// started reports that the line already holds text.
func (w *writer) pad(indent int, started bool) {
	if !started {
		w.sb.writeString(strings.Repeat(" ", indent))
	}
}

// nested writes v after the ":" of its key or the "-" of its element, and
// ends the line. It writes a block at indent, on the lines below. With
// compact set, v is an element, and a block without a tag starts on the
// line of the "-". Under a key, an unwritten null without a tag does not
// add anything to the line, as [Value.inline] describes.
func (w *writer) nested(v *Value, indent int, compact bool) {
	switch {
	case !v.block():
		if text := v.inline(!compact); text != "" {
			w.sb.writeByte(' ')
			w.sb.writeString(text)
		}

		w.sb.writeByte('\n')

	case compact && v.tag == "":
		w.sb.writeByte(' ')
		w.block(v, indent, true)

	default:
		if v.tag != "" {
			w.sb.writeByte(' ')
			w.sb.writeString(v.tag)
		}

		w.sb.writeByte('\n')
		w.block(v, indent, false)
	}
}
