package layermerge

import (
	"bytes"
	"context"
	"fmt"
	"strconv"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// spelling is the YAML text of a scalar or a null, as [Reader.respell]
// finds it.
type spelling struct {
	// The value that a decode of the layer reads.
	value any
	// The text of the tag, or empty for a scalar without a tag.
	tag string
	// The text after the tag, or empty when the tag stands alone.
	text string
	// The string that text spells, when quoted is set.
	unquoted string
	// Whether text holds the value in quotes, and not the text of the node.
	quoted bool
}

// respelling is the last call of [Reader.respell] for an outermost tag.
type respelling struct {
	// The source argument of the call.
	source string
	// The text that the call found.
	spelling

	// The bare argument of the call.
	bare bool
	// Whether a text reads as the alias does.
	ok bool
}

// String returns the text of s, the tag and then the text after it.
func (s spelling) String() string {
	switch {
	case s.tag == "":
		return s.text
	case s.text == "":
		return s.tag
	default:
		return s.tag + " " + s.text
	}
}

// holdsNull reports whether the value of s is what a tag without a value
// can give: a null, an empty string, or empty bytes.
func (s spelling) holdsNull() bool {
	switch v := s.value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []byte:
		return len(v) == 0
	default:
		return false
	}
}

// respell returns the text that reads, in the merged document, as an alias
// under tag reads in the layer. The alias leads to a scalar or a null, and
// source is the text of that node.
//
// A tag on an alias reads the value of the anchor, but a tag on a scalar
// reads the text of the scalar. So after "x: &x 0x10", "!!str *x" reads
// "16", and "!!str 0x10" reads "0x10". An alias under a local tag reads as
// the alias alone, but a plain scalar under such a tag reads as a string.
//
// The result is the first of these texts that reads as the alias does:
//
//   - The outermost tag before source.
//   - The outermost tag alone, when bare is set.
//   - The outermost tag before the value that it reads, in quotes, as in
//     `!!str "16"`.
//   - The same texts for each later tag on the way to the node. Only a tag
//     above an alias takes the text in quotes, because a tag below the
//     last alias reads the text of the node.
//   - Source without a tag.
//
// Respell tries only the first tag that does not convert a scalar, as
// [convertsScalar] reports, because every such tag reads a text the same
// way. So a long chain of such tags does not cost a decode for each tag.
//
// Respell skips source after a tag that reads a null as another value. So
// "!!binary *x" becomes `!!binary ""` when x anchors "!!null aGk=".
// Respell reports false when no text reads as the alias does, and when the
// alias does not decode.
//
// The reader keeps the last result of each outermost tag, because the
// aliases of one anchor all reach the tags of that anchor.
func (r *Reader) respell(tag takenTag, source string, bare bool) (spelling, bool) {
	kept, ok := r.respelled[tag.tags[0]]
	if ok && kept.source == source && kept.bare == bare {
		return kept.spelling, kept.ok
	}

	s, ok := r.findSpelling(tag, source, bare)

	if r.respelled == nil {
		r.respelled = map[*ast.TagNode]respelling{}
	}

	r.respelled[tag.tags[0]] = respelling{spelling: s, source: source, bare: bare, ok: ok}

	return s, ok
}

// findSpelling returns the result of [Reader.respell].
func (r *Reader) findSpelling(tag takenTag, source string, bare bool) (spelling, bool) {
	want, err := r.decode(tag.tags[0])
	if err != nil {
		return spelling{}, false
	}

	// Whether the loop reached a tag that does not convert a scalar.
	reached := false

	for i, node := range tag.tags {
		if !convertsScalar(node) {
			if reached {
				continue
			}

			reached = true
		}

		texts := []spelling{{text: source}}
		if bare {
			texts = append(texts, spelling{})
		}

		// The tag reads the value of an alias.
		if i < tag.aliased {
			value, err := r.decode(node.Value)
			if err != nil {
				return spelling{}, false
			}

			var unquoted string

			if value != nil {
				unquoted = fmt.Sprint(value)
			}

			// The text of a null can spell a value, as in "!!str null".
			if value == nil && want != nil {
				texts = texts[1:]
			}

			texts = append(texts, spelling{text: strconv.Quote(unquoted), unquoted: unquoted, quoted: true})
		}

		for _, s := range texts {
			s.value, s.tag = want, r.tagText(node)
			if s.reads(r.Ctx) {
				return s, true
			}
		}
	}

	s := spelling{value: want, text: source}

	return s, s.reads(r.Ctx)
}

// convertsScalar reports whether the decoder converts a scalar under tag,
// also when tag lies on an alias. The decoder converts a scalar under a
// scalar tag of the YAML core schema, such as "!!int". It also converts
// one under a "!!" tag that a %TAG directive gives another prefix. It
// reads an alias under any other tag as the alias alone.
func convertsScalar(tag *ast.TagNode) bool {
	if tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return true
	}

	switch yamlscan.NodeTag(tag) {
	case token.BinaryTag, token.BooleanTag, token.FloatTag, token.IntegerTag,
		token.NullTag, token.StringTag, token.TimestampTag:
		return true
	default:
		return false
	}
}

// reads reports whether a decode of the text of s reads its value.
func (s spelling) reads(ctx context.Context) bool {
	var got any

	err := yamldecode.UnmarshalContext(ctx, []byte(s.String()), &got)

	// The formatted text of two values compares two NaN as equal.
	return err == nil && fmt.Sprintf("%T %v", got, got) == fmt.Sprintf("%T %v", s.value, s.value)
}

// decode returns the value that a decode of the layer into any reads for
// node. Each alias on the way from node to its content reads the node that
// [Reader.follow] found for it.
func (r *Reader) decode(node ast.Node) (any, error) {
	if r.dec == nil {
		r.dec = yamldecode.NewDecoder(&bytes.Buffer{}, yamldecode.ResolveAlias(r.reads))
	}

	var v any

	err := astnode.DecodeNode(r.dec, node, &v)

	return v, err //nolint:wrapcheck // The caller drops the error.
}

// reads returns the node that [Reader.follow] found for alias. It reports
// false for an alias that the read did not follow.
func (r *Reader) reads(alias *ast.AliasNode) (ast.Node, bool) {
	value, ok := r.followed[alias]

	return value, ok
}
