package yamlscan

import (
	"fmt"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// coreTagPrefix is the prefix of the tags of the YAML core schema, which
// the "!!" handle names by default.
const coreTagPrefix = "tag:yaml.org,2002:"

// CoreTag returns the shorthand of text, the text of a tag, when text is a
// verbatim tag of the YAML core schema, such as "!!int" for
// "!<tag:yaml.org,2002:int>". It returns any other text unchanged.
//
// YAML reads a verbatim tag as the tag that it names, so
// "!<tag:yaml.org,2002:int> 3" reads as "!!int 3" does. Go-yaml compares
// the text of a tag with the shorthand, such as "!!int", so it reads a
// verbatim core tag as a local tag. So each reader of a tag passes its
// text through CoreTag before it compares the text with a
// [token.ReservedTagKeyword]. The token keeps the text as written.
//
// CoreTag reads the text alone. A "!!" tag under a "%TAG !!" directive
// with a custom prefix names a tag of that prefix. A tag such as "!e!int"
// names a core tag when a %TAG directive gives "!e!" the prefix
// "tag:yaml.org,2002:". So a reader of a token stream resolves tags with
// [TagHandles], and a reader of a parsed tag resolves it with [NodeTag].
func CoreTag(text string) token.ReservedTagKeyword {
	name, ok := strings.CutPrefix(text, "!<"+coreTagPrefix)
	if !ok {
		return token.ReservedTagKeyword(text)
	}

	name, ok = strings.CutSuffix(name, ">")
	if !ok {
		return token.ReservedTagKeyword(text)
	}

	return token.ReservedTagKeyword("!!" + name)
}

// TagHandles tracks the handles that the %TAG directives of a token stream
// declare, and it resolves the tags of the stream through them. YAML reads
// a tag shorthand as the prefix of its handle followed by its suffix. So
// when a directive gives "!e!" the prefix "tag:yaml.org,2002:", "!e!int"
// names the tag that "!!int" names. Go-yaml reads only the text of a tag,
// so it reads such a tag as a local tag. Create instances with the zero
// value.
type TagHandles struct {
	// Pending maps each handle that a directive before the next "---"
	// declares to its prefix.
	pending map[string]string
	// Active maps each handle that a directive of the current document
	// declares to its prefix.
	active map[string]string
	// Handle holds the handle of the directive that Track reads.
	handle string
	// Step counts the tokens of the directive that Track reads. It is 1
	// after the "%", 2 after "TAG", and 3 after the handle, and 0 outside
	// a %TAG directive.
	step int
}

// Track updates h with tk, the next token of the stream. The tokens of a
// %TAG directive record its handle and its prefix. The next "---" makes
// the recorded handles govern the document that it starts, so a directive
// governs only the document right after it. A "..." ends that document.
//
//	%TAG !e! tag:yaml.org,2002:
//	---
//	!e!int 3 <= "!!int"
//	---
//	!e!int 3 <= "!e!int"
func (h *TagHandles) Track(tk *token.Token) {
	switch tk.Type {
	case token.CommentType:
		return
	case token.DirectiveType:
		h.step = 1
		return

	case token.DocumentHeaderType:
		h.active, h.pending = h.pending, nil
		h.step = 0

		return

	case token.DocumentEndType:
		h.active = nil
		h.step = 0

		return

	default:
	}

	switch h.step {
	case 1:
		h.step = 0
		if tk.Value == "TAG" {
			h.step = 2
		}

	case 2:
		h.handle = tk.Value
		h.step = 3

	case 3:
		if h.pending == nil {
			h.pending = make(map[string]string)
		}

		h.pending[h.handle] = tk.Value
		h.step = 0

	default:
	}
}

// Tag returns the shorthand of text, the text of a tag in the current
// document, when the tag names a tag of the YAML core schema. For example,
// it returns "!!int" for "!e!int" when a directive gives "!e!" the prefix
// "tag:yaml.org,2002:". Every other text resolves as [CoreTag] resolves
// it. So the non-specific tag "!", each "!!" tag, and each tag with a
// handle that a directive does not declare keep their text.
func (h *TagHandles) Tag(text string) token.ReservedTagKeyword {
	handle, suffix, ok := splitShorthand(text)
	if !ok {
		return CoreTag(text)
	}

	prefix, ok := h.active[handle]
	if !ok {
		return CoreTag(text)
	}

	if name, ok := coreName(prefix, suffix); ok {
		return name
	}

	return CoreTag(text)
}

// Verbatim returns the verbatim form of text, the text of a tag in the
// current document, when a directive of that document declares the handle
// of the tag. So "!e!y" gives "!<tag:x,2000:y>" when a directive gives
// "!e!" the prefix "tag:x,2000:". The verbatim form names the same tag in
// any document, whatever directives that document has. It escapes each
// byte that is not a URI character, as [VerbatimTag] does.
//
// A "!!" tag takes a verbatim form when a directive gives "!!" a prefix
// other than "tag:yaml.org,2002:". So "!!int" gives "!<tag:a,2000:int>"
// when a directive gives "!!" the prefix "tag:a,2000:". Verbatim reports
// false for a "!!" tag under a directive that restates the default prefix,
// because "!!int" names the same tag without that directive. It also
// reports false for the non-specific tag "!", for "!!" alone, for a
// verbatim tag, and for each tag whose handle the directives do not
// declare.
func (h *TagHandles) Verbatim(text string) (string, bool) {
	handle, suffix, ok := splitShorthand(text)
	if !ok {
		// Under "%TAG !! !", the verbatim form of "!!" alone is "!<!>",
		// which the scanner refuses.
		suffix, ok = strings.CutPrefix(text, "!!")
		if !ok || suffix == "" {
			return "", false
		}

		handle = "!!"
	}

	prefix, ok := h.active[handle]
	if !ok || handle == "!!" && prefix == coreTagPrefix {
		return "", false
	}

	return VerbatimTag(prefix + suffix), true
}

// VerbatimTag returns the verbatim tag that names uri, as in
// "!<tag:x,2000:y>" for "tag:x,2000:y". YAML allows only the characters of
// a URI between the "!<" and the ">" of a verbatim tag. The scanner
// refuses a verbatim tag with any other byte. So VerbatimTag writes "%"
// and two hex digits for each byte of uri that is not a URI character, as
// in "!<tag:x:caf%C3%A9>" for "tag:x:café" and "!<tag:a%3Eb:x>" for
// "tag:a>b:x". It keeps a "%" that two hex digits follow, so it returns
// the verbatim tag of a URI that holds only such characters unchanged.
func VerbatimTag(uri string) string {
	var sb strings.Builder

	sb.WriteString("!<")

	for i := range len(uri) {
		c := uri[i]

		escape := c == '%' && i+2 < len(uri) && isHexDigit(uri[i+1]) && isHexDigit(uri[i+2])
		if isURIChar(c) || escape {
			sb.WriteByte(c)

			continue
		}

		fmt.Fprintf(&sb, "%%%02X", c)
	}

	sb.WriteString(">")

	return sb.String()
}

// Resolve returns the tag that text, the text of a tag in the current
// document, names. That is the prefix of the handle of the tag followed by
// its suffix, or the content of a verbatim tag. So "!e!y" names
// "tag:x,2000:y" when a directive gives "!e!" the prefix "tag:x,2000:".
// The "!!" handle has the prefix "tag:yaml.org,2002:", and the primary
// handle "!" has the prefix "!", unless a directive gives them another.
// Resolve reports false for the non-specific tag "!", for a "!!" tag
// without a suffix, and for a tag whose named handle the directives do not
// declare.
func (h *TagHandles) Resolve(text string) (string, bool) {
	if content, ok := strings.CutPrefix(text, "!<"); ok {
		return strings.CutSuffix(content, ">")
	}

	if suffix, ok := strings.CutPrefix(text, "!!"); ok {
		if suffix == "" {
			return "", false
		}

		prefix, ok := h.active["!!"]
		if !ok {
			prefix = coreTagPrefix
		}

		return prefix + suffix, true
	}

	handle, suffix, ok := splitShorthand(text)
	if !ok {
		return "", false
	}

	prefix, ok := h.active[handle]
	if !ok {
		if handle != "!" {
			return "", false
		}

		prefix = "!"
	}

	return prefix + suffix, true
}

// NodeTag returns the shorthand of tag, as [TagHandles.Tag] resolves it in
// the document of tag. The parser sets the Directive of a tag whose %TAG
// handle makes it a core tag, so NodeTag resolves such a tag through the
// handle and the prefix of that directive. It resolves every other tag as
// [CoreTag] does.
func NodeTag(tag *ast.TagNode) token.ReservedTagKeyword {
	if name, ok := directiveTag(tag); ok {
		return name
	}

	if tag.Start == nil {
		return ""
	}

	return CoreTag(tag.Start.Value)
}

// CoreDirective reports whether the Directive of tag makes tag a tag of
// the YAML core schema, as a directive that gives "!e!" the prefix
// "tag:yaml.org,2002:" does for "!e!int". A set Directive otherwise means
// a "%TAG !!" directive with a custom prefix, which makes a "!!" tag a tag
// of that prefix.
func CoreDirective(tag *ast.TagNode) bool {
	_, ok := directiveTag(tag)
	return ok
}

// directiveTag returns the shorthand of tag, as the handle and the prefix
// of its Directive resolve it. It reports false when tag does not have a
// Directive, or when the Directive declares the "!!" handle or another
// handle than the handle of tag. It also reports false when the tag does
// not resolve to a core tag.
func directiveTag(tag *ast.TagNode) (token.ReservedTagKeyword, bool) {
	if tag == nil || tag.Directive == nil || tag.Start == nil || len(tag.Directive.Values) != 2 {
		return "", false
	}

	key, ok := tag.Directive.Values[0].(*ast.StringNode)
	if !ok {
		return "", false
	}

	value, ok := tag.Directive.Values[1].(*ast.StringNode)
	if !ok {
		return "", false
	}

	handle, suffix, ok := splitShorthand(tag.Start.Value)
	if !ok || handle != key.Value {
		return "", false
	}

	return coreName(value.Value, suffix)
}

// splitShorthand returns the handle and the suffix of text, a tag
// shorthand with the primary handle "!" or a named handle such as "!e!".
// It reports false for the non-specific tag "!", for a verbatim tag, and
// for a tag with the "!!" handle, which keep their own readings.
func splitShorthand(text string) (string, string, bool) {
	if len(text) < 2 || text[0] != '!' || text[1] == '!' || text[1] == '<' {
		return "", "", false
	}

	handle, suffix := "!", text[1:]
	if i := strings.IndexByte(text[1:], '!'); i >= 0 {
		handle, suffix = text[:i+2], text[i+2:]
	}

	if suffix == "" {
		return "", "", false
	}

	return handle, suffix, true
}

// coreName returns the shorthand of the tag that prefix and suffix name,
// such as "!!int" for "tag:yaml.org,2002:" and "int". It reports false
// when the tag is not a tag of the YAML core schema.
func coreName(prefix, suffix string) (token.ReservedTagKeyword, bool) {
	name, ok := strings.CutPrefix(prefix+suffix, coreTagPrefix)
	if !ok || name == "" {
		return "", false
	}

	return token.ReservedTagKeyword("!!" + name), true
}
