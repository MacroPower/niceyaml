package paths

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/aliaslimit"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
)

var (
	// ErrNoDocument indicates that a path does not select anything because
	// the document does not have content, such as an empty document or one
	// that holds only comments. Every error that wraps ErrNoDocument also
	// wraps [ErrNotFound].
	ErrNoDocument = errors.New("document has no content")

	// ErrNotFound indicates that nothing exists at the path in the
	// document.
	ErrNotFound = errors.New("not found")

	// ErrNoCurrentNode indicates an `@` path given to a method that
	// resolves paths from the document root, such as [Resolver.Node].
	// [Resolver.NodeFrom] and [Resolver.MatchesFrom] take the node that an
	// `@` path reads from. A caller that knows the `$` path of that node
	// can put it in front of the `@` path with [Path.Join] instead.
	ErrNoCurrentNode = errors.New("@ path needs a current node")

	// ErrAlias indicates an alias on the path that does not name an anchor
	// or that leads back to itself. Such an alias does not resolve to any
	// content. The error wraps the reason too: [ErrAliasCycle],
	// [ErrAnchorMissing], or [ErrReferenceAlias]. An [*AliasError] in the
	// error carries the alias.
	ErrAlias = errors.New("alias does not resolve")

	// ErrAliasCycle indicates an alias on the path that leads back to
	// itself, such as one inside the content of the anchor it refers to.
	// The decoder reads an alias there as null, but a path cannot enter
	// it. Every error that wraps ErrAliasCycle also wraps [ErrAlias].
	ErrAliasCycle = errors.New("alias forms a cycle")

	// ErrAnchorMissing indicates an alias on the path that does not have
	// an anchor of its name before it in the document. Every error that
	// wraps ErrAnchorMissing also wraps [ErrAlias]. An alias whose anchor
	// a reference document defines wraps [ErrReferenceAlias] instead.
	ErrAnchorMissing = errors.New("alias has no anchor before it")

	// ErrReferenceAlias indicates that the value at the path lies in a
	// reference document, as [WithReferenceAnchors] names the anchors of
	// those documents. A path can end at an alias that reads such an
	// anchor, and it then selects the alias. A path cannot enter the
	// alias, and it cannot select an entry that a `<<` merge key brings in
	// from such an anchor. Every error that wraps ErrReferenceAlias also
	// wraps [ErrAlias].
	ErrReferenceAlias = errors.New("alias reads a reference document")

	// ErrWildcard indicates a request for a single node or token from a
	// path with a `.*`, `[*]`, or `..` selector. [Path.HasWildcard]
	// reports such paths. Use [Resolver.Nodes] for them.
	ErrWildcard = errors.New("wildcard path matches any number of nodes")

	// ErrNoYAMLPath indicates a path with a `~`, `.*`, or `..*` selector.
	// The goccy/go-yaml path syntax does not have a selector for any of
	// them. [Path.YAMLPath] returns it.
	ErrNoYAMLPath = errors.New("selector has no goccy/go-yaml equivalent")

	// ErrExcessiveAliasing indicates a path with a selector that aliases
	// lead to far more nodes than the document holds. A few hundred bytes
	// of nested aliases can make a path select millions of nodes, so the
	// resolve of such a path stops with this error. [WithAliasLimit] turns
	// the limit off for a document that the program trusts.
	//
	// ErrExcessiveAliasing is the same error value as
	// [go.jacobcolvin.com/niceyaml.ErrExcessiveAliasing].
	ErrExcessiveAliasing = aliaslimit.ErrExcessiveAliasing

	// ErrExcessiveMerging indicates a path whose key lookups read far more
	// nodes under `<<` merge keys than the document holds. One lookup can
	// read a long chain of merges, and one selector can look up many keys.
	// A small document can thus make a path do a lot of work, so the
	// resolve of such a path stops with this error.
	//
	// The limit applies to each selector of a path, to each call of
	// [Resolver.Entry], and to all the lookups of one [EntryFinder]
	// together. [WithAliasLimit] turns it off for a document that the
	// program trusts.
	ErrExcessiveMerging = errors.New("excessive merging")

	// The nameEscaper replacer escapes the backslashes and single quotes
	// of a selector name before goccyString wraps the name in single
	// quotes. A [strings.Replacer] is safe for concurrent use, so every
	// call of goccyString shares this one.
	nameEscaper = strings.NewReplacer(`\`, `\\`, `'`, `\'`)
)

// segmentKind identifies the selector a [segment] applies.
type segmentKind int

const (
	segmentChild        segmentKind = iota // .name
	segmentIndex                           // [n]
	segmentIndexAll                        // [*]
	segmentRecursive                       // ..name
	segmentKey                             // ~
	segmentChildAll                        // .*
	segmentRecursiveAll                    // ..*
)

// segment is one selector of a [Path].
type segment struct {
	name  string
	index int
	kind  segmentKind
}

// String returns the segment in path expression syntax.
func (s segment) String() string {
	switch s.kind {
	case segmentChild:
		return "." + quoteName(s.name)
	case segmentIndex:
		return "[" + strconv.Itoa(s.index) + "]"
	case segmentIndexAll:
		return "[*]"
	case segmentRecursive:
		return ".." + quoteName(s.name)
	case segmentKey:
		return "~"
	case segmentChildAll:
		return ".*"
	case segmentRecursiveAll:
		return "..*"
	default:
		return ""
	}
}

// reservedNameChars are the characters of the path syntax that force a
// selector name into single quotes. [Parse] ends an unquoted name at `.`,
// `[`, or `~`, and it rejects an unquoted name that holds any of the
// others.
const reservedNameChars = ".*[]$~'\"\\"

// lineSeparator is the Unicode line separator, U+2028.
const lineSeparator = '\u2028'

// paragraphSeparator is the Unicode paragraph separator, U+2029.
const paragraphSeparator = '\u2029'

// reordersText reports whether r is an explicit bidirectional embedding or
// override, U+202A through U+202E, or a bidirectional isolate, U+2066
// through U+2069. A display that applies the Unicode bidirectional
// algorithm reorders the text around each of them.
func reordersText(r rune) bool {
	return (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
}

// escapesInName reports whether [singleQuote] writes an escape sequence,
// such as `\n` or `\u202e`, in place of r, so that r itself does not reach
// the output. It reports each control character, the Unicode line and
// paragraph separators, and each rune that [reordersText] reports. It does
// not report `'` or `\`, which singleQuote writes after a backslash.
func escapesInName(r rune) bool {
	return unicode.IsControl(r) || r == lineSeparator || r == paragraphSeparator || reordersText(r)
}

// quoteName returns name as [Path.String] writes it in a child or
// recursive selector. It wraps the name in single quotes when the name is
// empty or holds a character that [forcesQuotes] reports. [Parse] reads an
// unquoted name only when quoteName returns it as it is, so a name has one
// unquoted spelling.
//
// A name that holds a control character comes back with the character
// written as an escape that Parse reads back. The escape is `\n` for a
// line feed, `\r` for a carriage return, `\t` for a tab, and `\u` with
// four hexadecimal digits for any other control character. The Unicode
// line and paragraph separators, U+2028 and U+2029, are not control
// characters, but they also come back as `\u` escapes. So do the
// bidirectional embeddings, overrides, and isolates that [reordersText]
// reports. A path thus prints on one line and does not send a control
// character to a terminal, whatever key it names. Its text also keeps its
// order on a display that applies the Unicode bidirectional algorithm.
func quoteName(name string) string {
	if name != "" && !strings.ContainsFunc(name, forcesQuotes) {
		return name
	}

	return singleQuote(name)
}

// singleQuote returns name in single quotes, with the escapes that
// [quoteName] describes.
func singleQuote(name string) string {
	var sb strings.Builder

	sb.Grow(len(name) + len("''"))
	sb.WriteByte('\'')

	for i := 0; i < len(name); {
		r, size := utf8.DecodeRuneInString(name[i:])

		switch {
		case r == '\\' || r == '\'':
			sb.WriteByte('\\')
			sb.WriteRune(r)

		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r == '\t':
			sb.WriteString(`\t`)
		case escapesInName(r):
			fmt.Fprintf(&sb, `\u%04x`, r)
		default:
			// A name that is not valid UTF-8 keeps its bytes, because the
			// loop copies them unchanged.
			sb.WriteString(name[i : i+size])
		}

		i += size
	}

	sb.WriteByte('\'')

	return sb.String()
}

// forcesQuotes reports whether r forces the selector name that holds it
// into single quotes. Each character of [reservedNameChars] does, because
// it is part of the path syntax or of the quoting of another path syntax.
// A `:` or whitespace reads as part of the text around a path, such as the
// ": " that follows a path in an error message. The quotes also keep a
// space at either end of a name visible. A control character changes how a
// terminal shows that text, and a bidirectional embedding, override, or
// isolate changes the order in which a display shows it. Each rune that
// [escapesInName] reports thus forces the quotes, so that singleQuote can
// escape it.
func forcesQuotes(r rune) bool {
	return strings.ContainsRune(reservedNameChars, r) || r == ':' || unicode.IsSpace(r) || escapesInName(r)
}

// Path is a location in a YAML document, given as a sequence of selectors
// that apply from where the path starts. A path that starts at `$` reads
// from the document root, and a path that starts at `@` reads from the
// current node. The Starting Points section of the package documentation
// describes both.
//
// A Path is a value and never changes. Each selector method returns a new
// Path and leaves the receiver as it was, so a Path is safe to share as a
// common prefix:
//
//	spec := paths.Doc().Child("spec")
//	replicas := spec.Child("replicas") // $.spec.replicas
//	image := spec.Child("image")       // $.spec.image
//
// The zero value is `@` with no selectors, the same as [Current]. A path
// selects a node, and for a mapping entry that node is the value.
// [Path.Key] appends the `~` selector, which picks the key of the entry
// instead. One Path thus names either node of an entry. [Resolver.Token],
// [go.jacobcolvin.com/niceyaml.AtPath], and every other function that
// takes a Path read the key or the value from the Path alone.
//
// [Path.String] returns the path as a path expression, `$` or `@` and the
// selectors after it, and [Parse] reads it back as an equal Path. The `==`
// operator does not compile for a Path, so [Path.Equal] compares two
// paths. A Path writes itself as that expression through
// [Path.MarshalText] and reads it through [Path.UnmarshalText], so it
// encodes as a string in JSON and YAML. [Path.Selectors] yields the
// selectors themselves, so a caller reads each name and index without
// parsing that expression.
//
// Create instances with [Doc], [Current], [Parse], or [MustParse].
type Path struct {
	segments []segment
	// Whether the path starts at `$`, the document root, rather than at
	// `@`, the current node.
	absolute bool
}

// Doc creates a new [Path] at the document root, `$`, with no selectors.
func Doc() Path {
	return Path{absolute: true}
}

// Current creates a new [Path] at the current node, `@`, with no
// selectors. It is the zero Path.
func Current() Path {
	return Path{}
}

// extend returns a copy of p with segs appended to its selectors. The copy
// owns its selectors, so extending the same prefix twice yields two
// independent paths. The copy starts where p does. With no segs, extend
// returns p itself.
func (p Path) extend(segs ...segment) Path {
	if len(segs) == 0 {
		return p
	}

	merged := make([]segment, 0, len(p.segments)+len(segs))
	merged = append(merged, p.segments...)
	merged = append(merged, segs...)

	return Path{segments: merged, absolute: p.absolute}
}

// Child returns a copy of the path with a `.name` selector appended for
// each name.
func (p Path) Child(name ...string) Path {
	segs := make([]segment, 0, len(name))
	for _, n := range name {
		segs = append(segs, segment{kind: segmentChild, name: n})
	}

	return p.extend(segs...)
}

// ChildAll returns a copy of the path with a `.*` wildcard selector
// appended. The `.*` selector selects the value of each entry that a
// `.name` selector resolves in a mapping, one for each name. It thus sees
// the entries that a `<<` merge key brings in. It leaves out the merge key
// itself and an entry whose key does not have a name, as
// [Resolver.KeyName] reports it:
//
//	paths.Doc().Child("jobs").ChildAll()                 // $.jobs.*
//	paths.Doc().Child("jobs").ChildAll().Child("steps")  // $.jobs.*.steps
//	paths.Doc().Child("jobs").ChildAll().Key()           // $.jobs.*~
//
// The selector for the one key named `*` is Child("*"), which prints as
// `.'*'`.
func (p Path) ChildAll() Path {
	return p.extend(segment{kind: segmentChildAll})
}

// Index returns a copy of the path with an `[idx]` selector appended for
// each index.
//
// Panics if an index is negative, because a sequence does not have an
// element at a negative index and [Parse] rejects the selector. A search
// such as [slices.Index] returns -1 when it does not find a match, so a
// caller should check that result before it builds the path.
func (p Path) Index(idx ...int) Path {
	segs := make([]segment, 0, len(idx))
	for _, i := range idx {
		if i < 0 {
			panic(fmt.Sprintf("paths.Path.Index: index %d is below 0", i))
		}

		segs = append(segs, segment{kind: segmentIndex, index: i})
	}

	return p.extend(segs...)
}

// IndexAll returns a copy of the path with a `[*]` wildcard selector
// appended.
func (p Path) IndexAll() Path {
	return p.extend(segment{kind: segmentIndexAll})
}

// Key returns a copy of the path with a `~` selector appended. The `~`
// selector picks the key of the mapping entry that the selector before it
// picked, rather than its value:
//
//	name := paths.Doc().Child("metadata", "name")
//	r := paths.NewResolver(doc)
//	value, err := r.Token(name)         // the token of the value
//	key, err := r.Token(name.Key())     // the key token "name"
//
// A sequence element and the root do not have a key, so a `~` after either
// selects nothing. The path `$..*~` thus selects the key of each entry
// that `..*` selects and none of the sequence elements. No selector after
// a `~` selects anything, because a path does not reach into a key.
//
// For a path that ends in a `~` without a key to select, [Resolver.Token]
// still points where the path before the `~` does. A check that reports
// each problem at the key of the node it checks thus also binds on a
// sequence element and on the root.
//
// A second `~` does not change a path. Key returns a path that already
// ends in `~` as it is. [Path.Join] and [Path.Append] drop a `~` that
// follows another one, and [Parse] rejects `~~`. [Path.IsKey] reports
// whether a path ends in `~`, and [Path.Value] drops that `~`.
func (p Path) Key() Path {
	if p.IsKey() {
		return p
	}

	return p.extend(segment{kind: segmentKey})
}

// IsKey reports whether the path ends in the `~` selector from [Path.Key].
// Such a path names the key of a mapping entry rather than its value. A
// path that the library returns for a key, such as the path that
// [go.jacobcolvin.com/niceyaml.Node.PathAt] gives for a position in a key,
// ends in `~`.
func (p Path) IsKey() bool {
	n := len(p.segments)

	return n > 0 && p.segments[n-1].kind == segmentKey
}

// Value returns the path without the `~` selector that ends it, or the
// path as it is when it does not end in `~`. For the path of a key, the
// result names the value of the same entry. [Path.Last] of the result thus
// names the entry, and [Path.Parent] of it names the mapping that holds
// the entry. Both hold whether or not the path named the key:
//
//	p := paths.MustParse("$.jobs.build~")
//	p.IsKey()                       // true
//	sel, _ := p.Value().Last()      // .build
//	holder, _ := p.Value().Parent() // $.jobs
func (p Path) Value() Path {
	if !p.IsKey() {
		return p
	}

	parent, _ := p.Parent()

	return parent
}

// Recursive returns a copy of the path with a `..selector` recursive
// descent selector appended.
func (p Path) Recursive(selector string) Path {
	return p.extend(segment{kind: segmentRecursive, name: selector})
}

// RecursiveAll returns a copy of the path with a `..*` recursive wildcard
// selector appended. The `..*` selector selects every node below the node
// that the path before it selects, at any depth and in document order.
// Those nodes are the value of each mapping entry and each element of a
// sequence. The selector lists each node once, where the source writes it,
// and does not follow aliases. It leaves out the entry of a `<<` merge
// key, but it lists the entries of a mapping written inline there. It also
// leaves out an entry that a later entry with the same key shadows, and an
// entry whose key does not have a name, as [Resolver.KeyName] reports it.
// It selects nothing below either:
//
//	paths.Doc().RecursiveAll()               // $..*
//	paths.Doc().Child("spec").RecursiveAll() // $.spec..*
//	paths.Doc().RecursiveAll().Key()         // $..*~
//
// The selector for every entry with the key `*` is Recursive("*"), which
// prints as `..'*'`.
func (p Path) RecursiveAll() Path {
	return p.extend(segment{kind: segmentRecursiveAll})
}

// Join returns a copy of the path with the selectors of each of qs
// appended in order. With Join, a path written from one node of a document
// resolves from the root:
//
//	hours := paths.Doc().Child("spec", "hours")
//	open := paths.Current().Child("open")
//	hours.Join(open) // $.spec.hours.open
//
// An `@` path in qs reads from the node that the path before it selects,
// so Join appends its selectors. A `$` path reads from the document root
// wherever it appears, so it replaces the path before it, and Join appends
// the paths after it:
//
//	hours.Join(paths.Doc().Child("name")) // $.name
//
// Join drops a `~` that follows another one, as [Path.Key] describes.
func (p Path) Join(qs ...Path) Path {
	start, rest := p, qs

	for i, q := range slices.Backward(qs) {
		if q.absolute {
			start, rest = q, qs[i+1:]

			break
		}
	}

	n := len(start.segments)
	for _, q := range rest {
		n += len(q.segments)
	}

	if n == len(start.segments) {
		return start
	}

	merged := make([]segment, 0, n)
	merged = append(merged, start.segments...)

	for _, q := range rest {
		segs := q.segments
		if len(segs) > 0 && segs[0].kind == segmentKey && len(merged) > 0 && merged[len(merged)-1].kind == segmentKey {
			segs = segs[1:]
		}

		merged = append(merged, segs...)
	}

	return Path{segments: merged, absolute: start.absolute}
}

// CutPrefix returns the path without the leading selectors of prefix and
// reports whether the path starts with prefix, as [strings.CutPrefix] does
// for a string. It undoes [Path.Join], so a path that reads from the root
// of a document becomes one that reads from a node of it:
//
//	hours := paths.Doc().Child("spec", "hours")
//	open := paths.Doc().Child("spec", "hours", "open")
//	open.CutPrefix(hours) // @.open, true
//
// The rest reads from the node that prefix selects, so it is an `@` path
// wherever the receiver starts. It does not hold a `~` that Join dropped.
//
// A path starts with prefix when both start at the same point and the
// selectors of prefix lead its own. CutPrefix compares two selectors as
// [Path.Equal] does. A path that does not start with prefix comes back as
// it is, with false.
func (p Path) CutPrefix(prefix Path) (Path, bool) {
	n := len(prefix.segments)
	if p.absolute != prefix.absolute || n > len(p.segments) || !slices.Equal(p.segments[:n], prefix.segments) {
		return p, false
	}

	if n == len(p.segments) {
		return Current(), true
	}

	return Path{segments: slices.Clone(p.segments[n:])}, true
}

// Parent returns the path without its last selector and true, or the path
// as it is and false for a path with no selector to drop:
//
//	name := paths.Doc().Child("items").Index(0).Child("name")
//	name.Parent() // $.items[0], true
//
// The parent starts where the path does. Parent drops one selector of any
// kind. The parent of a path that ends in `~` is the path to the value of
// the same entry, as [Path.Value] gives it. The parent of a path that ends
// in `.*`, `[*]`, `..name`, or `..*` is the path to the node that selector
// reads.
func (p Path) Parent() (Path, bool) {
	n := len(p.segments)

	switch n {
	case 0:
		return p, false
	case 1:
		return Path{absolute: p.absolute}, true
	}

	return Path{segments: slices.Clone(p.segments[:n-1]), absolute: p.absolute}, true
}

// Prefix returns the path of the first n selectors of the path. The prefix
// starts where the path does, so Prefix(0) gives [Doc] or [Current].
// [Path.CutPrefix] gives the selectors after the prefix as an `@` path:
//
//	name := paths.Doc().Child("items").Index(3).Child("name")
//	holder := name.Prefix(2)          // $.items[3]
//	rest, _ := name.CutPrefix(holder) // @.name
//
// Panics when n is less than 0 or more than [Path.Len], as a slice
// expression does.
func (p Path) Prefix(n int) Path {
	if n < 0 || n > len(p.segments) {
		panic(fmt.Sprintf("paths.Path.Prefix: %d is out of range [0, %d]", n, len(p.segments)))
	}

	if n == 0 {
		return Path{absolute: p.absolute}
	}

	return Path{segments: slices.Clone(p.segments[:n]), absolute: p.absolute}
}

// IsRoot reports whether the path names the document root: `$` with no
// selectors, as [Doc] creates. A path of `@` with no selectors names the
// current node. That node is the root only for a resolve without a current
// node, so IsRoot reports false for such a path. [Path.Len] counts the
// selectors of a path that starts at either point.
func (p Path) IsRoot() bool {
	return p.absolute && len(p.segments) == 0
}

// IsAbsolute reports whether the path starts at `$`, the document root,
// rather than at `@`, the current node.
func (p Path) IsAbsolute() bool {
	return p.absolute
}

// Equal reports whether the path starts at the same point as q and holds
// the same selectors, in the same order. A Path holds a slice, so the `==`
// operator does not compile for it, and Equal compares two paths in its
// place.
//
// Equal compares the selectors and not the nodes that they select. The
// path `$.items[*]` thus differs from `$.items[0]`, and `$.name` differs
// from `@.name`. Paths that print the same [Path.String] are equal, so a
// caller can key a map of paths by that string.
func (p Path) Equal(q Path) bool {
	return p.absolute == q.absolute && slices.Equal(p.segments, q.segments)
}

// String returns the path expression, such as "$.metadata.name" or
// "@.name", which [Parse] reads back. It starts with `$` or `@`.
//
// A name comes back in single quotes, as in "$.'x: y'", when it is empty
// or holds whitespace, a control character, a bidirectional embedding,
// override, or isolate, or one of the characters `.`, `*`, `[`, `]`, `$`,
// `~`, `:`, `'`, `"`, and `\`. Parse reads a name without quotes only when
// String writes it without them. Inside the quotes, a `\` comes before
// each `'` and each `\` of the name, as in `$.'a\\b'` for the name `a\b`.
//
// A control character in a name comes back as an escape inside the quotes,
// as in `$.'a\nb'` for a line feed and `$.'a\u001bb'` for an escape. A
// Unicode line or paragraph separator also comes back as an escape. So
// does each bidirectional embedding, override, or isolate, U+202A through
// U+202E and U+2066 through U+2069. The expression thus prints on one line
// and does not send a control character to a terminal that prints it. It
// also keeps its order on a display that applies the Unicode bidirectional
// algorithm.
func (p Path) String() string {
	var sb strings.Builder

	if p.absolute {
		sb.WriteByte('$')
	} else {
		sb.WriteByte('@')
	}

	for _, seg := range p.segments {
		sb.WriteString(seg.String())
	}

	return sb.String()
}

// MarshalText implements [encoding.TextMarshaler]. The text is the path
// expression [Path.String] returns, so a Path in a report writes as a
// string, such as "$.items[0].name" in JSON.
func (p Path) MarshalText() ([]byte, error) {
	return []byte(p.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler]. It reads a path
// expression as [Parse] does, so a Path decodes from a string of JSON or
// YAML, and from the text [Path.MarshalText] writes.
//
// Returns the error of Parse for a malformed expression and leaves the
// path as it was. That error wraps [ErrInvalidPath].
func (p *Path) UnmarshalText(text []byte) error {
	parsed, err := Parse(string(text))
	if err != nil {
		return err
	}

	*p = parsed

	return nil
}

// YAMLPath returns the equivalent [*yaml.Path] for use with the
// goccy/go-yaml API, such as [yaml.Path.FilterNode] on a tree the caller
// parsed. Every [go.jacobcolvin.com/niceyaml.Node] of a
// [go.jacobcolvin.com/niceyaml.Source] shares the tree that
// [go.jacobcolvin.com/niceyaml.Source.File] returns.
// [go.jacobcolvin.com/niceyaml.Node.AST] and
// [go.jacobcolvin.com/niceyaml.Node.DocumentAST] return parts of that
// tree. A caller should thus run a call that edits a tree, such as
// [yaml.Path.ReplaceWithNode], on a tree of its own.
//
// A goccy/go-yaml path always reads from the node that a call such as
// FilterNode starts at. YAMLPath thus writes `$` for both `$` and `@`. A
// caller with an `@` path should pass FilterNode the node that the path
// reads from.
//
// The result can select another node than [Resolver.Node] does, or no
// node. The goccy/go-yaml API compares a name with the text of the first
// token of each key. It thus does not find an alias key or a key with an
// anchor, a tag, or a `?` by its name. It does not see the entries that a
// `<<` merge key brings in. Among duplicate keys, FilterNode selects the
// first, but Resolver.Node selects the last. ReplaceWithNode does not
// return an error when it does not find a key, and it replaces the value
// of every duplicate.
//
// The String of the result is the goccy/go-yaml form, which [Parse] does
// not always read. Use [Path.String] for a form that Parse reads back.
//
// The goccy/go-yaml syntax does not have the `~`, `.*`, and `..*`
// selectors, so YAMLPath returns an error wrapping [ErrNoYAMLPath] for a
// path that holds one. A caller that wants the value of the entry under a
// `~` converts [Path.Value] instead. For a path with a wildcard, a caller
// can call [Resolver.Matches] and convert the path of each match.
func (p Path) YAMLPath() (*yaml.Path, error) {
	// Only a path that yaml.PathString reads holds a quoted name as its
	// raw text. The builder holds a name with `.` or `*` still quoted, and
	// the goccy replace compares that quoted text with each key, so it
	// matches none. A path from PathString does not take further builder
	// selectors, so a path without a string form comes from the builder
	// whole.
	if s, ok := p.goccyString(); ok {
		yp, err := yaml.PathString(s)
		if err == nil {
			return yp, nil
		}
	}

	pb := (&yaml.PathBuilder{}).Root()

	for _, seg := range p.segments {
		switch seg.kind {
		case segmentChild:
			pb = pb.Child(builderName(seg.name))
		case segmentIndex:
			pb = pb.Index(uint(seg.index)) //nolint:gosec // Index and Parse never store a negative.
		case segmentIndexAll:
			pb = pb.IndexAll()
		case segmentRecursive:
			pb = pb.Recursive(seg.name)
		case segmentKey, segmentChildAll, segmentRecursiveAll:
			return nil, fmt.Errorf("convert %s: %w", p, ErrNoYAMLPath)
		}
	}

	return pb.Build(), nil
}

// builderName returns the text to pass [yaml.PathBuilder.Child] so that
// [yaml.Path.FilterNode] compares keys with name. The builder puts single
// quotes around a name with `.` or `*` and escapes the quotes inside it.
// FilterNode strips the outer quotes but keeps the escapes, so a path that
// the builder makes from the name a'.b does not match any key. The builder
// keeps a name that starts and ends with a single quote as it is, so
// builderName wraps the raw name itself.
func builderName(name string) string {
	enclosed := strings.HasPrefix(name, "'") && strings.HasSuffix(name, "'")
	if enclosed || !strings.ContainsAny(name, ".*") {
		return name
	}

	return "'" + name + "'"
}

// goccyString returns the path in the syntax that [yaml.PathString] reads,
// with every child name quoted so that PathString holds it as its raw
// text. It reports false for a path that syntax cannot hold. PathString
// rejects an empty name and reads a name that is not valid UTF-8 as a
// different name. The syntax does not quote a recursive name. It lacks a
// selector for the key of an entry, for every entry of a mapping, and for
// every node below one.
func (p Path) goccyString() (string, bool) {
	var sb strings.Builder

	sb.WriteByte('$')

	for _, seg := range p.segments {
		if !utf8.ValidString(seg.name) {
			return "", false
		}

		switch seg.kind {
		case segmentChild:
			if seg.name == "" {
				return "", false
			}

			sb.WriteString(".'" + nameEscaper.Replace(seg.name) + "'")

		case segmentIndex:
			sb.WriteString("[" + strconv.Itoa(seg.index) + "]")
		case segmentIndexAll:
			sb.WriteString("[*]")
		case segmentRecursive:
			if seg.name == "" || strings.ContainsAny(seg.name, ".[]$*") {
				return "", false
			}

			sb.WriteString(".." + seg.name)

		case segmentKey, segmentChildAll, segmentRecursiveAll:
			return "", false
		}
	}

	return sb.String(), true
}

// HasWildcard reports whether the path holds a `.*`, `[*]`, `..name`, or
// `..*` selector. Each of those selects any number of nodes, so a method
// that resolves a single node, such as [Resolver.NodeFrom], returns
// [ErrWildcard] for such a path. A caller can thus reject such a path
// where it builds one:
//
//	if p.HasWildcard() {
//		return fmt.Errorf("%s can select several nodes", p)
//	}
//
// The `~` selector does not count as a wildcard.
func (p Path) HasWildcard() bool {
	for _, seg := range p.segments {
		switch seg.kind {
		case segmentChildAll, segmentIndexAll, segmentRecursive, segmentRecursiveAll:
			return true
		case segmentChild, segmentIndex, segmentKey:
		}
	}

	return false
}

// matches resolves the path in doc with r, a resolver for doc, and returns
// every match.
//
// A document under a "---" header is the null document when it does not
// hold content. Its body is nil, or the body holds only comments or
// directives. A parse that keeps comments leaves them in the body of a
// comment-only document. A path with no selectors matches that null at the
// header. The path with only a `~` selector gives the keyless match of
// that null, as [match.key] describes. It points at the header but does
// not select a node. An error about the document as a whole thus points at
// its header line. No deeper path matches anything there.
//
// In a document without content and without a header, no path matches
// anything. A file of whitespace alone parses to such a document, whose
// body is a placeholder scalar, and [astnode.HasContent] does not find
// content in it.
//
// Returns an error wrapping [ErrNoCurrentNode] for an `@` path, because a
// document does not have a current node. Returns an error wrapping
// [ErrNotFound] and [ErrNoDocument] when doc is nil.
func (p Path) matches(r *resolver, doc *ast.DocumentNode) ([]match, error) {
	if !p.absolute {
		return nil, fmt.Errorf("resolve %s: %w", p, ErrNoCurrentNode)
	}

	if doc != nil && doc.Start != nil && !astnode.HasContent(doc.Body) && p.selectsRoot() {
		return []match{{
			node: ast.Null(doc.Start),
			segs: slices.Clone(p.segments),
			// The root does not have a key for a `~` to select.
			keyless: len(p.segments) > 0,
		}}, nil
	}

	if doc == nil {
		return nil, fmt.Errorf("resolve %s: %w: %w", p, ErrNotFound, ErrNoDocument)
	}

	if !astnode.HasContent(doc.Body) {
		return nil, nil
	}

	found, err := r.resolve(doc.Body, p.segments)
	if err != nil {
		return nil, resolveError(p, err)
	}

	return found, nil
}

// selectsRoot reports whether the path points at the root node. A path
// points at the root when it does not have segments, or has only the `~`
// segment of [Path.Key]. The root does not have a key, so a `~` segment
// there points where the root path does.
func (p Path) selectsRoot() bool {
	return p.Value().Len() == 0
}

// single resolves the path in doc with r, a resolver for doc, to exactly
// one match.
//
// A path that ends in a `~` without a key to select resolves to the
// keyless match of that `~`, as [match.key] describes. The caller decides
// whether such a match serves it.
//
// Wraps [ErrNoCurrentNode] for an `@` path. Returns [ErrWildcard] for a
// path with a `.*`, `[*]`, or `..` selector and wraps [ErrNotFound] when
// nothing exists at the path, together with [ErrNoDocument] when doc is
// nil or does not hold content.
func (p Path) single(r *resolver, doc *ast.DocumentNode) (match, error) {
	if !p.absolute {
		return match{}, fmt.Errorf("resolve %s: %w", p, ErrNoCurrentNode)
	}

	if p.HasWildcard() {
		return match{}, fmt.Errorf("resolve %s: %w", p, ErrWildcard)
	}

	found, err := p.matches(r, doc)
	if err != nil {
		return match{}, err
	}

	if len(found) == 0 {
		if !astnode.HasContent(doc.Body) {
			return match{}, fmt.Errorf("resolve %s: %w: %w", p, ErrNotFound, ErrNoDocument)
		}

		return match{}, fmt.Errorf("resolve %s: %w", p, ErrNotFound)
	}

	return found[0], nil
}

// singleFrom resolves the path from node with r, a resolver for the
// document that node belongs to, to exactly one match, as [Path.single]
// resolves it from the root of a document.
//
// Returns [ErrWildcard] for a path with a `.*`, `[*]`, or `..` selector
// and wraps [ErrNotFound] when nothing exists at the path.
func (p Path) singleFrom(r *resolver, node ast.Node) (match, error) {
	if p.HasWildcard() {
		return match{}, fmt.Errorf("resolve %s: %w", p, ErrWildcard)
	}

	found, err := r.resolve(node, p.segments)
	if err != nil {
		return match{}, resolveError(p, err)
	}

	if len(found) == 0 {
		return match{}, fmt.Errorf("resolve %s: %w", p, ErrNotFound)
	}

	return found[0], nil
}

// Match is one node a [Path] selects in a document, together with the path
// that selects that node alone. That path is the path as given, with each
// `[*]` selector replaced by the index of the element and each `.*`
// selector by the name of the entry, as [Resolver.KeyName] gives it. In
// place of each `..name` or `..*` selector, the path holds the selectors
// from the node that selector applied to down to the node it found. The
// path starts at `$` or at `@`, as the path as given does.
//
// A match also carries what holds its node in the document. That holder is
// the mapping entry whose value the node is, or the sequence that holds
// the node as an element. A caller can thus read the key of an entry, or
// the element as the document writes it, without a second resolve:
//
//	for _, m := range matches {
//		key := m.Entry.Key // $.jobs.* selects the value of each entry
//	}
//
// The holder shows the node as the document writes it, where the document
// writes it. Entry.Value can thus be an alias, or an anchor or a tag on
// Node. When the path reaches Node through an alias or a `<<` merge key,
// the holder lies where the document writes Node, such as in the content
// of the anchor.
//
// Three nodes do not have a holder: the key that a `~` selector selects,
// the root of the document, and the node that [Resolver.MatchesFrom]
// starts at. Entry and Sequence are both nil for each of them.
//
// Receive instances from [Resolver.Matches] or [Resolver.MatchesFrom].
type Match struct {
	// The node that Path selects, as [Resolver.Node] gives it.
	Node ast.Node
	// The entry whose value is Node, or nil.
	Entry *ast.MappingValueNode
	// The sequence that holds Node as an element, or nil.
	Sequence *ast.SequenceNode
	// The node as the document writes it, for [Match.Token].
	written ast.Node
	// The path that selects Node alone.
	Path Path
	// The index of Node in Sequence.
	Index int
}

// Token returns the token that the match points at in the source, where an
// error at the match binds. For a match of [Resolver.Matches], it is the
// token that [Resolver.Token] gives for the path of the match. The node
// that [Resolver.MatchesFrom] starts at does not have a holder, so a
// mapping or a sequence there points at its own first token.
//
// Token returns nil for a match without such a token, such as a Match
// built by hand.
func (m Match) Token() *token.Token {
	return astnode.PathToken(m.written, astnode.Parent{Entry: m.Entry, Sequence: m.Sequence, Index: m.Index})
}

// tokenOf returns the token that p points at for m, a match of p, as
// [astnode.PathToken] finds it. A tree built by hand might hold a typed
// nil where the parser always puts a node. Such a node does not have a
// token to point at, so tokenOf returns an error wrapping [ErrNotFound].
func (p Path) tokenOf(m match) (*token.Token, error) {
	tk := astnode.PathToken(m.node, m.parent())
	if tk == nil {
		return nil, fmt.Errorf("resolve %s: %w: node has no token", p, ErrNotFound)
	}

	return tk, nil
}
