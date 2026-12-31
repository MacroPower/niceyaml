package niceyaml

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"weak"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/excerpt"
	"go.jacobcolvin.com/niceyaml/internal/multierr"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
)

// Detach returns err with each [*SourceError] in its tree replaced by a
// detached copy. A binding keeps its [Source] alive, with every line,
// token, and parse of it. A detached copy keeps what renders the error but
// not the Source. A program that keeps errors past the files they came
// from detaches each error first, as a check that reports every file at
// the end does. Here check returns the report of the file from
// [Warnings.Report], warnings included:
//
//	for _, path := range files {
//		if report := check(path); report != nil {
//			kept = append(kept, niceyaml.Detach(report))
//		}
//	}
//
// A detached binding keeps its message, its position, its range, its path,
// and its nearest path. It keeps the reason its location did not resolve,
// and the index and the lines of its document, which
// [SourceError.DocumentIndex] and [SourceError.DocumentSpan] report. It
// keeps the name and the file path of its source, which [SourceError.Name]
// and [SourceError.FilePath] report. [SourceError.Source] returns nil for
// it, and [SourceError.Node] and [SourceError.Document] report false, as
// they do for a binding outside any document.
//
// Detach detaches each binding below a binding too. The copy keeps the
// errors the binding wraps, so [errors.Is], [errors.As], [IsInvalid], and
// the severity of each problem answer as they did for err. A detached
// result of [BindValue] does not stand in a document, so a document can
// place it.
//
// Detach keeps a copy of each line that the excerpts of its bindings show
// with the context lines opts set. It keeps the lines of every problem,
// however many one line holds. The excerpt of one binding marks problems
// that the excerpt of the whole error only counts, so it shows those lines
// too. For a source with excerpts off, as [WithExcerpts] sets them, Detach
// does not keep any line for the excerpts of its bindings.
//
// The copy of a binding holds those lines and no other line of the source.
// Each go-yaml error that Detach rebuilds also keeps the lines of the
// excerpt that go-yaml renders for it, a fixed number of lines around its
// token. The memory that those lines take thus grows with the number of
// problems and with the context lines around each. It does not grow with
// the length of the file, with two exceptions. One line of a scalar that
// spans several lines carries the value of the whole scalar, and the copy
// of that line keeps that value. The token of a syntax error in a quoted
// scalar without a closing quote holds the rest of the source, and the
// copy of that token keeps it.
//
// Detach keeps the context lines, the width, and the number of marks on
// one line that opts set too, as [ExcerptOption] describes. A renderer
// takes each of them from opts unless an option of its own sets it. So
// [FormatError], [NewErrorReport], and [SourceError.Excerpt] without an
// option render a detached error as err renders with opts, and so does the
// %+v verb.
//
// The copy keeps each line whole and keeps the lines of every problem. So
// the width and the marks on one line that a renderer sets hold as they do
// for err. Context lines that the renderer sets hold up to the number that
// opts set, because the copy does not keep any line past those.
// [WithContextLines] in opts thus bounds the context lines of every
// excerpt of the copy. A renderer that passes an option at its default
// value can thus draw a detached error differently from a renderer that
// does not pass any option.
//
// Detach ignores [WithProblemLimit] and keeps every problem, so a renderer
// applies its own limit to a detached error. The lines of a detached
// binding are not part of any view of a source, so [Annotate] does not
// mark anything for it.
//
// The bindings of one source share the copy that one call of Detach keeps,
// so they render together as they did in err. A program might join the
// results of separate calls, or a result and a live binding. Each copy of
// a source then renders as a source of its own, with an excerpt of its
// own. A program thus calls Detach one time on the error that it keeps,
// after [Warnings.Report] adds the warnings of a collector to it. The
// collector keeps the Source of each warning it holds alive until the
// program drops the collector. A detached binding in the error of a
// [Locate] result with a location reads as a live binding when its Source
// binds the result, as Locate describes.
//
// Detach rebuilds the errors that this package builds around bindings, the
// joins of [errors.Join], and the wrappers of [fmt.Errorf], each with the
// message it had. It also rebuilds each [PanicError] whose Value is an
// error. An error of another type rebuilds itself when it has a
// DetachErrors method, as a
// [go.jacobcolvin.com/niceyaml/manifest.LoadError] does:
//
//	func (e *FileError) DetachErrors(detach func(error) error) error {
//		return &FileError{Path: e.Path, Err: detach(e.Err)}
//	}
//
// Detach calls the method with a function that detaches an error as part
// of the same call. The bindings below the error thus share the copies of
// their sources with the rest of err. The method passes each error that it
// wraps to that function, and returns a copy of itself around the results.
// A method that calls Detach itself starts a separate call, and its
// bindings render as sources of their own. Detach keeps the error as it is
// when the function did not change any error that the method passed to it.
//
// Any other error that wraps a binding keeps the Source of that binding.
// Detach keeps such an error as it is, so [errors.Is] and [errors.As] find
// it in the result as they find it in err.
//
// A go-yaml error holds a token of the parse, as the one behind
// [ErrSyntax] does. That token links to every other token of the parse.
// The message of the error holds an excerpt that go-yaml renders from
// those links. Detach replaces each go-yaml error that it reaches with a
// copy that holds copies of the tokens of that excerpt and no other token.
// [errors.As] finds the copy with the type, the message, the line, and the
// column of the original. Each error that takes its message from the
// go-yaml error keeps its message too. The copy is a new error, so
// [errors.Is] does not report it as the original.
//
// Detach rebuilds these go-yaml errors: [*yaml.SyntaxError],
// [*yaml.TypeError], [*yaml.OverflowError], [*yaml.DuplicateKeyError],
// [*yaml.UnknownFieldError], and [*yaml.UnexpectedNodeTypeError]. Detach
// does not copy a go-yaml error of another type, or one below a wrapper
// that it cannot rebuild. The copy keeps the lines of its excerpt even for
// a source with excerpts off. For a syntax error in a quoted scalar
// without a closing quote, that excerpt shows the rest of the source.
//
// Detach returns err itself when it changes nothing in err, as for a
// result of Detach or for an error that holds only detached bindings.
// Detach changes an error that holds a binding that is not yet detached.
// It also changes an error with a go-yaml error that Detach reaches, when
// the token of that go-yaml error links past its excerpt. It returns nil
// for a nil err, and for a nil [*Error] or [*SourceError] pointer.
func Detach(err error, opts ...ExcerptOption) error {
	if isNothing(err) {
		return nil
	}

	d := &detacher{
		cfg:      newExcerptConfig(opts),
		bindings: make(map[*SourceError]*SourceError),
		rebuilt:  make(map[error]error),
		sources:  make(map[*Source]*keptSource),
		docs:     make(map[*Node]*keptDocument),
	}

	detached, _ := d.walk(err)
	d.keepLines()

	return detached
}

// detacher detaches the bindings of one error, as [Detach] describes.
type detacher struct {
	// The detached copy of each binding that the walk met, or the binding
	// itself when it does not need a copy.
	bindings map[*SourceError]*SourceError
	// The copy of each error that the walk rebuilt and that a pointer
	// stands for. An error that the tree reaches twice thus has one copy.
	rebuilt map[error]error
	// What the detached bindings keep of each Source, one per Source.
	sources map[*Source]*keptSource
	// What the detached bindings keep of the document and the Node each is
	// bound to, one per Node.
	docs map[*Node]*keptDocument
	// The bindings that the walk detached. Their marks decide the lines
	// that each source keeps.
	met []*SourceError
	cfg excerptConfig
}

// walk returns err with each binding in its tree detached, and whether the
// walk changed err. For an err that it cannot rebuild, walk returns err
// itself and false.
func (d *detacher) walk(err error) (error, bool) {
	if isNothing(err) {
		return err, false
	}

	// Only a pointer keys the map, because a key of a type that does not
	// compare panics.
	keyed := reflect.TypeOf(err).Kind() == reflect.Pointer
	if keyed {
		// A nil pointer does not hold anything to detach, and its methods
		// might not take a nil receiver.
		if reflect.ValueOf(err).IsNil() {
			return err, false
		}

		if done, ok := d.rebuilt[err]; ok {
			return done, true
		}
	}

	out, changed := d.rebuild(err)
	if changed && keyed {
		d.rebuilt[err] = out
	}

	return out, changed
}

// rebuild returns a copy of err with each binding below it detached and
// each go-yaml error below it cut from its parse, as [detacher.walk]
// describes.
func (d *detacher) rebuild(err error) (error, bool) {
	switch x := err.(type) { //nolint:errorlint // Walks the tree one node at a time.
	case *SourceError:
		return d.binding(x)

	case *Error:
		return d.error(x)

	case *markedError:
		inner, changed := d.walk(x.err)
		if !changed {
			return err, false
		}

		c := *x
		c.err = inner

		return &c, true

	case *callbackError:
		return d.callback(x)

	case yamldecode.Errors:
		problems, changed := d.walkAll(x)
		if !changed {
			return err, false
		}

		return yamldecode.Errors(problems), true

	case *PanicError:
		value, wraps := x.Value.(error)
		if !wraps {
			return err, false
		}

		inner, changed := d.walk(value)
		if !changed {
			return err, false
		}

		c := *x
		c.Value = inner

		return &c, true

	case *yaml.SyntaxError:
		return isolateToken(x, func(e *yaml.SyntaxError) **token.Token { return &e.Token })

	case *yaml.TypeError:
		return isolateToken(x, func(e *yaml.TypeError) **token.Token { return &e.Token })

	case *yaml.OverflowError:
		return isolateToken(x, func(e *yaml.OverflowError) **token.Token { return &e.Token })

	case *yaml.DuplicateKeyError:
		return isolateToken(x, func(e *yaml.DuplicateKeyError) **token.Token { return &e.Token })

	case *yaml.UnknownFieldError:
		return isolateToken(x, func(e *yaml.UnknownFieldError) **token.Token { return &e.Token })

	case *yaml.UnexpectedNodeTypeError:
		return isolateToken(x, func(e *yaml.UnexpectedNodeTypeError) **token.Token { return &e.Token })
	}

	joined, several := err.(interface{ Unwrap() []error }) //nolint:errorlint // The error itself, not a chain search.
	self, rebuilds := err.(interface {
		DetachErrors(detach func(error) error) error
	}) //nolint:errorlint // The error itself, not a chain search.

	switch {
	case rebuilds:
		// The error rebuilds itself around what the walk makes of each
		// error it wraps, so those share the kept sources of this call.
		var changed bool

		out := self.DetachErrors(func(inner error) error {
			walked, ok := d.walk(inner)
			changed = changed || ok

			return walked
		})
		if !changed {
			return err, false
		}

		return out, true //nolint:wrapcheck // The error rebuilds itself and keeps its type.

	case multierr.IsBuilt(err):
		// The copy of a stand-in holds what the walk makes of the error it
		// stands in for. It keeps that error of the program only when the
		// walk cannot rebuild it.
		return multierr.Map(err, d.walk)

	case several && multierr.IsJoin(err):
		branches, changed := d.walkAll(joined.Unwrap())
		if !changed {
			return err, false
		}

		return errors.Join(branches...), true

	case several && multierr.IsWrapErrors(err):
		branches, changed := d.walkAll(joined.Unwrap())
		if !changed {
			return err, false
		}

		return multierr.WrapErrors(branches, err.Error()), true

	case multierr.IsWrap(err):
		inner, changed := d.walk(errors.Unwrap(err))
		if !changed {
			return err, false
		}

		return multierr.Wrap(inner, err.Error()), true

	default:
		return err, false
	}
}

// isolateToken returns a copy of x, a go-yaml error, and whether x needed
// one. The token of x links through Prev and Next to every token of its
// parse and keeps each alive. The copy holds the token that
// [excerptTokens] returns for it. Field returns the address of the token
// in an error of the type of x. When x does not hold a token, or holds a
// token that does not link to any token past its excerpt, isolateToken
// returns x itself.
func isolateToken[T any, E interface {
	*T
	error
}](x E, field func(E) **token.Token) (error, bool) {
	tk := *field(x)
	if tk == nil || tk.Position == nil {
		return x, false
	}

	alone, cut := excerptTokens(tk)
	if !cut {
		return x, false
	}

	c := E(new(T))
	*c = *x
	*field(c) = alone

	return c, true
}

// excerptContext is the number of lines that go-yaml shows in the excerpt
// of an error before and after the lines of its token.
const excerptContext = 3

// excerptTokens returns a clone of tk and true. The clone links only to
// clones of the tokens that go-yaml reads to render the excerpt of an
// error at tk. The message of a go-yaml error holds the excerpt, so the
// clone renders the same message as tk. When tk does not link to any token
// past that excerpt, excerptTokens returns tk itself and false.
//
// The excerpt follows Prev from tk back to the first token on the lines of
// context before tk. From that token, it follows Next through the lines of
// context after tk. The parser can link a token on through Next to a token
// that does not link back through Prev. So those two walks can pass
// through different tokens, and the walk along Next can end before it
// reaches tk. The copy keeps each token of both walks and each link
// between two of them.
//
// The excerpt reads only the type, the line, and the trailing spaces of a
// token that a kept token links to past those walks. In place of such a
// token, the copy links to a stub that holds only those.
func excerptTokens(tk *token.Token) (*token.Token, bool) {
	first := max(tk.Position.Line-excerptContext, 1)
	last := tk.Position.Line + strings.Count(tk.Origin, "\n") + strings.Count(tk.Origin, "\r") + excerptContext

	kept := map[*token.Token]*token.Token{tk: nil}
	order := []*token.Token{tk}

	keep := func(t *token.Token) {
		if _, ok := kept[t]; !ok {
			kept[t] = nil
			order = append(order, t)
		}
	}

	// Each walk stops at a token it reached before, so a chain whose links
	// loop does not keep it walking.
	start := tk
	for start.Prev != nil && start.Prev.Position != nil && start.Prev.Position.Line >= first {
		if _, ok := kept[start.Prev]; ok {
			break
		}

		start = start.Prev
		keep(start)
	}

	walked := map[*token.Token]bool{start: true}

	for t := start.Next; t != nil && t.Position != nil && t.Position.Line <= last && !walked[t]; t = t.Next {
		walked[t] = true
		keep(t)
	}

	// The stub function reports whether a token past the walks does not
	// hold text and links only to kept tokens. A copy without the link to
	// such a token does not release anything. Each stub of an earlier copy
	// is such a token.
	stub := func(t *token.Token) bool {
		_, prevKept := kept[t.Prev]
		_, nextKept := kept[t.Next]

		return t.Value == "" && strings.Trim(t.Origin, " ") == "" &&
			(t.Prev == nil || prevKept) && (t.Next == nil || nextKept)
	}

	cut := false

	for _, t := range order {
		for _, link := range []*token.Token{t.Prev, t.Next} {
			if _, ok := kept[link]; link != nil && !ok && !stub(link) {
				cut = true
			}
		}
	}

	if !cut {
		return tk, false
	}

	for _, t := range order {
		c := t.Clone()
		c.Value = strings.Clone(c.Value)
		c.Origin = strings.Clone(c.Origin)
		kept[t] = c
	}

	stubs := map[*token.Token]*token.Token{}

	// The copy of link: the clone of a kept token, or the stub of any
	// other.
	copyOf := func(link *token.Token) *token.Token {
		if link == nil {
			return nil
		}

		if c, ok := kept[link]; ok {
			return c
		}

		if s, ok := stubs[link]; ok {
			return s
		}

		s := &token.Token{
			Type:     link.Type,
			Origin:   strings.Clone(link.Origin[len(strings.TrimRight(link.Origin, " ")):]),
			Position: clonePosition(link.Position),
			Prev:     kept[link.Prev],
			Next:     kept[link.Next],
		}
		stubs[link] = s

		return s
	}

	for _, t := range order {
		c := kept[t]
		c.Prev, c.Next = copyOf(t.Prev), copyOf(t.Next)
	}

	return kept[tk], true
}

// clonePosition returns a copy of pos, or nil for a nil pos.
func clonePosition(pos *token.Position) *token.Position {
	if pos == nil {
		return nil
	}

	c := *pos

	return &c
}

// walkAll returns errs with each walked as [detacher.walk] walks it, and
// whether the walk changed any of them. It returns errs itself when the
// walk did not change any of them.
func (d *detacher) walkAll(errs []error) ([]error, bool) {
	var out []error

	for i, err := range errs {
		walked, changed := d.walk(err)
		if changed && out == nil {
			out = slices.Clone(errs)
		}

		if out != nil {
			out[i] = walked
		}
	}

	if out == nil {
		return errs, false
	}

	return out, true
}

// error returns a copy of x with the errors it wraps, the problems it
// heads, and its details walked. The copy does not hold the Error that x
// is a copy of, because the walk does not detach the errors below that one.
func (d *detacher) error(x *Error) (error, bool) {
	inner, wraps := d.walk(x.err)
	members, heads := d.walkAll(x.errors)
	details, explains := d.walkAll(x.details)

	if !wraps && !heads && !explains {
		return x, false
	}

	c := *x
	c.err, c.errors, c.details, c.copyOf = inner, members, details, nil

	return &c, true
}

// callback returns a copy of x that does not hold a node of the document,
// and whether x needed one. The error of the decoder in the copy keeps the
// path of its value, and it holds the error below it with each binding
// detached. The cause of the copy holds the detached error too. A binding
// above the copy thus reports the path that it reports above x. The copy
// shares the identity of x, so the decode that returned x reads the copy as
// x, as [Node.placeRejections] describes.
func (d *detacher) callback(x *callbackError) (error, bool) {
	at, pathed := x.err.(*yamldecode.PathError) //nolint:errorlint // The decoder returns it unwrapped.
	inner := withoutPaths(x.err)
	held := false

	own, decodesItself := inner.(*yamldecode.UnmarshalerError) //nolint:errorlint // The decoder returns it unwrapped.
	if decodesItself {
		inner = own.Err
		held = own.Node != nil
	}

	walked, changed := d.walk(inner)
	if decodesItself {
		walked = &yamldecode.UnmarshalerError{Err: walked}
	}

	if pathed {
		steps := slices.Clone(at.Path)
		for i := range steps {
			held = held || steps[i].Node != nil
			steps[i].Node = nil
		}

		walked = &yamldecode.PathError{Path: steps, Err: walked}
	}

	if !changed && !held {
		return x, false
	}

	// The cause of the copy holds the walked error, so the copy does not
	// walk the errors below x a second time.
	c := *x
	c.err, c.cause = walked, callbackCause(walked)

	return &c, true
}

// binding returns the detached copy of x, and whether x needed one. The
// copy keeps the location x resolved and drops its source, its node, and
// the token its path resolved to. When an earlier call of [Detach]
// detached x and every binding below it, the result is x itself.
func (d *detacher) binding(x *SourceError) (*SourceError, bool) {
	if c, ok := d.bindings[x]; ok {
		return c, c != x
	}

	inner, wraps := d.walk(x.err)
	free, frees := d.walk(x.free)
	locErr, reasons := d.walk(x.locErr)
	unfollowed, aliases := d.walk(x.loc.unfollowed)
	below, heads := d.children(x.below)

	var (
		lead  *SourceError
		leads bool
	)

	found := x.passedLead()
	if found != nil {
		lead, leads = d.binding(found)
	}

	if x.kept != nil && !wraps && !frees && !reasons && !aliases && !heads && !leads {
		d.bindings[x] = x

		return x, false
	}

	c := &SourceError{
		err:     inner,
		free:    free,
		locErr:  locErr,
		lead:    lead,
		kept:    x.kept,
		keptDoc: x.keptDoc,
		loc:     x.loc,
		end:     x.end,
		ranges:  x.ranges,
		below:   below,
		rng:     x.rng,
		adopted: x.adopted,
	}

	c.loc.tk = nil
	c.loc.unfollowed = unfollowed
	c.end.err = d.mapped(x.end.err)

	// The lead of x stands for the lead of the copy, so the copy does not
	// search for one of its own.
	c.leadOnce.Do(func() {})

	if c.kept == nil {
		c.kept, c.keptDoc = d.keep(x)
		d.met = append(d.met, x)
	}

	d.bindings[x] = c

	return c, true
}

// children returns below, the children of a binding, with each bound child
// detached, and whether the walk changed any of them.
func (d *detacher) children(below []boundChild) ([]boundChild, bool) {
	var out []boundChild

	for i, child := range below {
		bound, changed := d.binding(child.bound)
		if changed && out == nil {
			out = slices.Clone(below)
		}

		if out != nil {
			out[i].bound = bound
		}
	}

	if out == nil {
		return below, false
	}

	return out, true
}

// mapped returns the copy the walk made of err, or err itself when the
// walk did not make one.
func (d *detacher) mapped(err error) error {
	if isNothing(err) || reflect.TypeOf(err).Kind() != reflect.Pointer {
		return err
	}

	if x, ok := err.(*SourceError); ok { //nolint:errorlint // The error itself, not a chain search.
		if c, done := d.bindings[x]; done {
			return c
		}
	}

	if done, ok := d.rebuilt[err]; ok {
		return done
	}

	return err
}

// keep returns what a detached copy of x keeps of the source and the
// document x is bound in. The copies of the bindings of one source share
// what they keep of it, and so do those of one Node.
func (d *detacher) keep(x *SourceError) (*keptSource, *keptDocument) {
	src, ok := d.sources[x.source]
	if !ok {
		src = &keptSource{
			from:     weak.Make(x.source),
			name:     x.source.Name(),
			filePath: x.source.FilePath(),
			shows:    x.source.ShowsExcerpts(),
			cfg:      d.cfg,
		}

		d.sources[x.source] = src
	}

	if x.node == nil {
		return src, nil
	}

	doc, ok := d.docs[x.node]
	if !ok {
		doc = &keptDocument{
			index: x.node.DocumentIndex(),
			label: documentName(x.node),
			path:  x.node.Path(),
			span:  x.node.Document().Span(),
			spans: x.source.ReportsPositions(),
		}
		d.docs[x.node] = doc
	}

	return src, doc
}

// keepLines copies the lines that the excerpts of the detached bindings
// show, for each source that the walk detached bindings of.
func (d *detacher) keepLines() {
	sources, positions := treePositions(d.met, true, nil, nil, nil)

	for _, origin := range sources {
		src := origin.live()
		if src == nil {
			continue
		}

		if kept := d.sources[src]; kept != nil {
			kept.keep(src, positions[origin])
		}
	}
}

// keptSource is what a detached binding keeps of the [Source] it was bound
// in. It holds the name, the file path, and whether the Source shows
// excerpts, as [Source.ShowsExcerpts] reports. It also holds the options
// [Detach] received and a copy of the lines that the excerpts of its
// bindings show. One call of Detach makes one keptSource per Source, which
// every binding it detaches from that Source shares.
type keptSource struct {
	// The Source the text came from. The weak pointer does not keep the
	// Source alive, and [sameSource] compares a detached binding with a
	// live one through it.
	from     weak.Pointer[Source]
	name     string
	filePath string
	// A copy of each line that an excerpt shows, in the order of the
	// source. An empty line stands in for the lines between two copies
	// that are not next to each other in the source.
	lines line.Lines
	// The index in the source of each copied line, ascending.
	rows []int
	// The index in lines of the copy of each line of rows.
	at  []int
	cfg excerptConfig
	// Whether the source shows its text in an excerpt, as
	// [Source.ShowsExcerpts] reports.
	shows bool
}

// Name returns the name the Source had, as [Source.Name] returned it.
func (k *keptSource) Name() string {
	return k.name
}

// FilePath returns the file path the Source had, as [Source.FilePath]
// returned it.
func (k *keptSource) FilePath() string {
	return k.filePath
}

// live returns nil, because k does not hold a Source.
func (*keptSource) live() *Source {
	return nil
}

// identity returns the weak pointer to the Source that k came from.
func (k *keptSource) identity() weak.Pointer[Source] {
	return k.from
}

// keep copies the lines of src that an excerpt with any of marks shows,
// with the context lines that the options of k set. It copies the lines of
// every mark, however many one line holds. The excerpt of one binding
// marks problems that the excerpt of the whole error only counts. It finds
// the lines of those problems in the copy.
func (k *keptSource) keep(src *Source, marks []excerpt.Mark) {
	if !k.shows {
		return
	}

	// [line.View.Hunks] gives an excerpt the same spans around the lines
	// that it marks.
	marked := excerpt.Lines(src.lines, marks)
	if len(marked) == 0 {
		return
	}

	for _, span := range position.ContextSpans(marked, k.cfg.context, src.lines.Len()) {
		for i := span.Start; i < span.End; i++ {
			k.rows = append(k.rows, i)
		}
	}

	k.lines, k.at = copyLines(src.lines, k.rows)
}

// excerpt returns a fresh view of the lines k kept, with marks on them,
// cut to hunks and clipped as cfg sets. When no option set a setting of
// cfg, the options of k give it. The context lines do not exceed those
// that k kept. It marks at most the number of marks that the settings give
// each line and counts the rest, as [WithExcerptMarks] describes. The
// marks lie in the lines of the source, which k does not hold. So excerpt
// first moves each mark to the lines that k kept.
func (k *keptSource) excerpt(marks []excerpt.Mark, cfg excerptConfig) (*line.View, bool) {
	if !k.shows {
		return nil, false
	}

	context, width, limit := k.cfg.context, k.cfg.width, k.cfg.marks

	// The copy holds every line within its own context lines of a mark.
	// The hunks of a smaller count thus match those of the source.
	if cfg.contextSet {
		context = min(context, cfg.context)
	}

	// The copy holds each line whole, so any width clips it as it clips
	// the line of the source.
	if cfg.widthSet {
		width = cfg.width
	}

	// The copy holds the lines of every mark, so any limit marks what it
	// marks in the source.
	if cfg.marksSet {
		limit = cfg.marks
	}

	// The limit counts the marks of each line of the source, so it comes
	// before the move. The move puts every mark of a line that k did not
	// keep on line -1.
	marks = excerpt.Limit(marks, limit)

	moved := make([]excerpt.Mark, 0, len(marks))
	for _, m := range marks {
		moved = append(moved, k.move(m))
	}

	view := line.NewView(k.lines)

	if !excerpt.Annotate(view, k.lines, moved) {
		return nil, false
	}

	return view.Hunks(context).Clip(width), true
}

// move returns m, a mark in the lines of the source, in the lines k kept.
// A position on a line k did not keep moves to line -1, so it does not
// mark any line. Each range becomes one range per line k kept, with the
// columns [line.Lines.SliceLines] gives the range on that line.
func (k *keptSource) move(m excerpt.Mark) excerpt.Mark {
	moved := excerpt.Mark{Message: m.Message, Warning: m.Warning, More: m.More, Pos: position.New(-1, m.Pos.Col)}

	if n, ok := slices.BinarySearch(k.rows, m.Pos.Line); ok {
		moved.Pos.Line = k.at[n]
	}

	for _, r := range m.Ranges {
		last := r.LastLine()
		from, _ := slices.BinarySearch(k.rows, r.Start.Line)

		for n := from; n < len(k.rows) && k.rows[n] <= last; n++ {
			i, j := k.rows[n], k.at[n]
			start, end := 0, k.lines.Line(j).Width()

			if i == r.Start.Line {
				start = max(0, r.Start.Col)
			}

			if i == r.End.Line {
				end = min(end, r.End.Col)
			}

			if end > start {
				moved.Ranges = append(moved.Ranges, position.NewRange(position.New(j, start), position.New(j, end)))
			}
		}
	}

	return moved
}

// keptDocument is what a detached binding keeps of the document it was
// bound in and of the Node it was bound to.
type keptDocument struct {
	// The label that names the document in the message of a binding that
	// does not carry a position, as "document 3", or "" in a file of one
	// document.
	label string
	// The path of the Node, as [Node.Path] reports it.
	path paths.Path
	// The lines of the document, as [SourceError.DocumentSpan] reports
	// them.
	span position.Span
	// The index of the document among every document of its file.
	index int
	// Whether [SourceError.DocumentSpan] reports span, which it does not
	// for a source with positions off.
	spans bool
}

// copyLines returns copies of the lines of src at held, and the index of
// each copy in the result. The indexes in held ascend. An empty line
// stands in for each run of lines between two of held. The hunks of a view
// of the result thus remain apart where those of the source do.
func copyLines(src line.Lines, held []int) (line.Lines, []int) {
	var c lineCopier

	out := make([]*line.Line, 0, len(held))
	at := make([]int, 0, len(held))

	for n, i := range held {
		if n > 0 && i > held[n-1]+1 {
			out = append(out, new(line.Line))
		}

		at = append(at, len(out))
		out = append(out, c.copy(src.Line(i)))
	}

	return line.Collect(out...), at
}

// lineCopier copies lines of a source onto clones of their tokens.
type lineCopier struct {
	// For each token type, the token that stands in for every neighbor of
	// that type.
	stubs map[token.Type]*token.Token
}

// copy returns a copy of ln that holds clones of its tokens. The tokens of
// ln link to the rest of their source through Next and Prev, and the
// clones do not. Each clone links instead to tokens that carry only the
// types of the neighbors its token has in the source. [line.Line.Kind]
// reads those types, so the copy renders as ln does. A line the clones do
// not rebuild becomes one token of plain text with the text of ln.
//
// Each clone holds a copy of the Origin of its part, so the copy of ln
// does not keep the text of any other line. A clone keeps the Value of its
// part. On one line of a scalar that spans several lines, that Value is
// the value of the whole scalar.
func (c *lineCopier) copy(ln *line.Line) *line.Line {
	parts := ln.Tokens()
	sources := ln.SourceTokens()

	tks := make(token.Tokens, 0, len(parts)+1)

	for n, part := range parts {
		clone := part.Clone()
		clone.Prev, clone.Next = nil, nil

		// The Origin of a part shares its memory with the Origin of its
		// source token. That Origin holds every line of a scalar that
		// spans several lines.
		clone.Origin = strings.Clone(clone.Origin)

		// Each part of a line comes from its own source token, so when the
		// counts match, part n pairs with source token n.
		if len(sources) == len(parts) {
			clone.Prev = c.stub(sources[n].Prev)
			clone.Next = c.stub(significant(sources[n].Next))
		}

		tks = append(tks, clone)
	}

	if copied, ok := rebuildLine(tks, ln); ok {
		return copied
	}

	text := ln.Content()
	plain := &token.Token{
		Type:     token.StringType,
		Value:    text,
		Origin:   text + "\n",
		Position: &token.Position{Line: ln.Number(), Column: 1, Offset: 1},
	}

	copied, _ := rebuildLine(token.Tokens{plain}, ln)

	return copied
}

// stub returns a token of the type of tk that does not link to any token,
// or nil for a nil tk.
func (c *lineCopier) stub(tk *token.Token) *token.Token {
	if tk == nil {
		return nil
	}

	if c.stubs == nil {
		c.stubs = make(map[token.Type]*token.Token)
	}

	s, ok := c.stubs[tk.Type]
	if !ok {
		s = &token.Token{Type: tk.Type}
		c.stubs[tk.Type] = s
	}

	return s
}

// significant returns the first token from tk on that is not a comment, or
// nil when the chain ends first.
func significant(tk *token.Token) *token.Token {
	for tk != nil && tk.Type == token.CommentType {
		tk = tk.Next
	}

	return tk
}

// rebuildLine returns the first line that [line.NewLines] cuts from tks,
// the tokens of ln, and whether it holds the number and the text of ln. A
// token of text on the line after ln closes the line. The cut thus always
// holds a line, and a line of whitespace alone keeps its number.
func rebuildLine(tks token.Tokens, ln *line.Line) (*line.Line, bool) {
	closing := &token.Token{
		Type:     token.StringType,
		Value:    "-",
		Origin:   "-",
		Position: &token.Position{Line: ln.Number() + 1, Column: 1, Offset: 1},
	}

	got := line.NewLines(append(tks, closing)).Line(0)

	return got, got.Number() == ln.Number() && got.Content() == ln.Content()
}
