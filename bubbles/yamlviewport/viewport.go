package yamlviewport

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/finder"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style/kind"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

const defaultHorizontalStep = 6

// Searcher builds an [Index] over the content of a view. The viewport
// calls Load the first time it searches for a term after its content
// changes or after a call to [Model.SetSearcher]. It runs every term
// through the Index that it gets back until the next such change. A
// side-by-side diff has two panes, and the viewport calls Load once for
// each of them.
//
// Load receives the view as a [line.Sequence], which yields the lines that
// the view holds, each with its index in the content of the view. The
// ranges that the Index finds are in the coordinates of that content. A
// match on a line of a hunk therefore reports the index of that line in
// the unified diff. In hunks mode the view skips the lines between the
// hunks, so a match does not start on one of them. A nil Index, or one
// holding a nil pointer, does not match any term.
//
// The viewport keeps the matches of a term until the content or the term
// changes, or until a call to [Model.SetSearcher]. Between calls to
// [Model.SetSearcher], a Searcher must therefore find the same matches
// each time it searches the same content for the same term. To change how
// terms match, a parent calls [Model.SetSearcher] with another Searcher,
// or with the same one after it changes its behavior. Each call loads the
// content again and searches again.
//
// [WithFinder] adapts a [finder.Finder] to this interface.
type Searcher interface {
	Load(lines line.Sequence) Index
}

// Index finds each [position.Range] that matches a search string in the
// lines that it indexes. Find can return the ranges in any order, because
// the viewport sorts them into document order.
//
// See [finder.Index] for an implementation.
type Index interface {
	Find(search string) position.Ranges
}

// finderSearcher adapts a [finder.Finder] to [Searcher].
type finderSearcher struct {
	finder *finder.Finder
}

// Load implements [Searcher].
func (s finderSearcher) Load(lines line.Sequence) Index {
	return s.finder.Load(lines)
}

// Revision is one version of a document in the viewport's history: a name
// for the revision picker and a view of its content. A [*niceyaml.Source]
// is a Revision, so you can pass a source to [Model.SetRevisions] or
// [Model.AppendRevision] as it is. For a view that carries decoration,
// such as the marks that [niceyaml.Annotate] adds, call [NewRevision]:
//
//	view := source.View()
//	niceyaml.Annotate(err, view)
//	m.SetRevisions(yamlviewport.NewRevision(source.Name(), view))
//
// Without a diff, the viewport reads the view of the revision on display
// when that revision changes, or when [Model.SetDiffMode] turns the diff
// off. It adds its search highlights to a copy, so it never decorates the
// view itself.
//
// The viewport computes the diff between two revisions from their views,
// and the diff keeps the marks that the views carry then. The viewport
// keeps that diff until one of these events:
//   - The viewport compares another pair of revisions.
//   - [Model.ReplaceRevision] swaps one of the two revisions.
//   - [Model.SetRevisions] or [Model.ClearRevisions] replaces the history.
//   - [Model.SetDiffer] sets another differ.
//
// A change of view mode or hunk context reuses the diff and its marks,
// and it does not read the views again. When a caller adds marks to a
// view after the viewport read it, the marks show after the caller
// passes the revision to [Model.ReplaceRevision]:
//
//	// A validation result for revision i arrives after the first render.
//	view := sources[i].View()
//	niceyaml.Annotate(err, view)
//	m.ReplaceRevision(i, yamlviewport.NewRevision(sources[i].Name(), view))
//
// A diff shows lines of two revisions. Each line carries the overlays and
// annotations that it has in the view of the revision that it comes from.
// For a deleted line, and for every line of the left pane of
// [ViewModeSideBySide], that is the revision that the diff compares with,
// at [Model.DiffBaseIndex]. For any other line it is the current revision.
// Outside that pane, an unchanged line comes from the current revision, so
// a mark that it has in the other revision does not show. [ViewModeHunks]
// shows only the changed lines and the lines around them, so it does not
// show a mark on any other line. The diff sets the flag of each line and
// shows the line whole. The viewport therefore shows the flags of a view,
// and the clip that [line.View.Clip] sets, only without a diff.
//
// The viewport renders the lines that the view holds in content order,
// which is the order of [line.View.All]. It selects the lines on screen by
// their index. A search reads the lines that the view holds, and the
// viewport drops a match that a [Searcher] reports on any other line.
//
// See [ViewRevision] and [niceyaml.Source] for implementations.
type Revision interface {
	Name() string
	View() *line.View
}

var (
	_ Revision = (*niceyaml.Source)(nil)
	_ Revision = ViewRevision{}

	// ErrUnknownDiffMode reports text or a [DiffMode] value that does not
	// name one of the DiffMode constants. [DiffMode.MarshalText] and
	// [DiffMode.UnmarshalText] return it.
	ErrUnknownDiffMode = errors.New("unknown diff mode")

	// ErrUnknownViewMode reports text or a [ViewMode] value that does not
	// name one of the ViewMode constants. [ViewMode.MarshalText] and
	// [ViewMode.UnmarshalText] return it.
	ErrUnknownViewMode = errors.New("unknown view mode")
)

// ViewRevision is a [Revision] that pairs a name with a view that the
// caller built, such as a view with decoration.
//
// Create instances with [NewRevision].
type ViewRevision struct {
	view *line.View
	name string
}

// NewRevision creates a new [ViewRevision] from a name and a view of its
// content.
func NewRevision(name string, view *line.View) ViewRevision {
	return ViewRevision{name: name, view: view}
}

// Name implements [Revision].
func (r ViewRevision) Name() string {
	return r.name
}

// View implements [Revision].
func (r ViewRevision) View() *line.View {
	return r.view
}

// DiffMode specifies how the viewport computes diffs between revisions.
//
// Use [Model.SetDiffMode] to change the mode, or [Model.ToggleDiffMode] to
// cycle through modes.
//
// The text form of a DiffMode is its name, "adjacent", "origin", or
// "none". So a DiffMode decodes from a YAML or JSON string, and
// [flag.TextVar] reads one from a flag:
//
//	diffMode := yamlviewport.DiffModeAdjacent
//	flag.TextVar(&diffMode, "diff", diffMode, "adjacent, origin, or none")
//	flag.Parse()
//
//	m.SetDiffMode(diffMode)
//
// A type that holds a DiffMode reads text. A niceyaml decode into such a
// type counts the text that the aliases of the decoded value write out
// against the alias limit. It also counts the text that it writes for the
// aliases of each DiffMode against the document byte limit and the depth
// limit. The Decoding section of [niceyaml] describes both counts. A
// config loader whose documents repeat large anchors decodes the mode as a
// string and calls [DiffMode.UnmarshalText] itself.
type DiffMode int

const (
	// DiffModeAdjacent compares the current revision with the immediately
	// preceding revision. It is the default mode.
	DiffModeAdjacent DiffMode = iota
	// DiffModeOrigin compares the current revision with the first (origin)
	// revision, so the diff shows cumulative changes.
	DiffModeOrigin
	// DiffModeNone displays the current revision without any diff markers.
	DiffModeNone
)

// String returns "adjacent" for [DiffModeAdjacent], "origin" for
// [DiffModeOrigin], "none" for [DiffModeNone], and "DiffMode(n)" for any
// other value n.
func (d DiffMode) String() string {
	switch d {
	case DiffModeAdjacent:
		return "adjacent"
	case DiffModeOrigin:
		return "origin"
	case DiffModeNone:
		return "none"
	default:
		return "DiffMode(" + strconv.Itoa(int(d)) + ")"
	}
}

// MarshalText implements [encoding.TextMarshaler]. The text is the name
// that [DiffMode.String] returns. For a value that is not one of the
// DiffMode constants, MarshalText returns an error that wraps
// [ErrUnknownDiffMode].
func (d DiffMode) MarshalText() ([]byte, error) {
	if d < DiffModeAdjacent || d > DiffModeNone {
		return nil, fmt.Errorf("%w: %v", ErrUnknownDiffMode, d)
	}

	return []byte(d.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler]. It reads the name
// of a mode, "adjacent", "origin", or "none", as [DiffMode.String] writes
// it. For any other text, it returns an error that wraps
// [ErrUnknownDiffMode] and leaves d as it was.
func (d *DiffMode) UnmarshalText(text []byte) error {
	for mode := DiffModeAdjacent; mode <= DiffModeNone; mode++ {
		if string(text) == mode.String() {
			*d = mode

			return nil
		}
	}

	return fmt.Errorf("%w %q, want adjacent, origin, or none", ErrUnknownDiffMode, text)
}

// ViewMode specifies how the viewport renders diff content. A view mode is
// a presentation of a diff. Without a diff every mode renders the revision
// as [ViewModeFull] does, and the mode takes effect when a diff shows.
//
// Use [Model.SetViewMode] to change the mode, or [Model.ToggleViewMode] to
// cycle through modes.
//
// The text form of a ViewMode is its name, "full", "hunks", or
// "side-by-side". So a ViewMode decodes from a YAML or JSON string, and
// [flag.TextVar] reads one from a flag:
//
//	view := yamlviewport.ViewModeFull
//	flag.TextVar(&view, "view", view, "full, hunks, or side-by-side")
//	flag.Parse()
//
//	m.SetViewMode(view)
//
// A type that holds a ViewMode reads text. A niceyaml decode into such a
// type counts the text that the aliases of the decoded value write out
// against the alias limit. It also counts the text that it writes for the
// aliases of each ViewMode against the document byte limit and the depth
// limit. The Decoding section of [niceyaml] describes both counts. A
// config loader whose documents repeat large anchors decodes the mode as a
// string and calls [ViewMode.UnmarshalText] itself.
type ViewMode int

const (
	// ViewModeFull displays all lines, including unchanged content. It is
	// the default mode.
	ViewModeFull ViewMode = iota
	// ViewModeHunks displays only changed lines with surrounding context.
	ViewModeHunks
	// ViewModeSideBySide displays before and after content in separate
	// panes.
	ViewModeSideBySide
)

// String returns "full" for [ViewModeFull], "hunks" for [ViewModeHunks],
// "side-by-side" for [ViewModeSideBySide], and "ViewMode(n)" for any other
// value n.
func (v ViewMode) String() string {
	switch v {
	case ViewModeFull:
		return "full"
	case ViewModeHunks:
		return "hunks"
	case ViewModeSideBySide:
		return "side-by-side"
	default:
		return "ViewMode(" + strconv.Itoa(int(v)) + ")"
	}
}

// MarshalText implements [encoding.TextMarshaler]. The text is the name
// that [ViewMode.String] returns. For a value that is not one of the
// ViewMode constants, MarshalText returns an error that wraps
// [ErrUnknownViewMode].
func (v ViewMode) MarshalText() ([]byte, error) {
	if v < ViewModeFull || v > ViewModeSideBySide {
		return nil, fmt.Errorf("%w: %v", ErrUnknownViewMode, v)
	}

	return []byte(v.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler]. It reads the name
// of a mode, "full", "hunks", or "side-by-side", as [ViewMode.String]
// writes it. For any other text, it returns an error that wraps
// [ErrUnknownViewMode] and leaves v as it was.
func (v *ViewMode) UnmarshalText(text []byte) error {
	for mode := ViewModeFull; mode <= ViewModeSideBySide; mode++ {
		if string(text) == mode.String() {
			*v = mode

			return nil
		}
	}

	return fmt.Errorf("%w %q, want full, hunks, or side-by-side", ErrUnknownViewMode, text)
}

// Hit is a place in a revision of the viewport's history. [Model.HitAt]
// returns the Hit that the cell under a pointer shows, and [Model.Reveal]
// scrolls the viewport to a Hit.
type Hit struct {
	// Position is the place in the revision, in the coordinates of the
	// content of the view that the revision returns. For a
	// [*niceyaml.Source] those are the coordinates of
	// [niceyaml.Source.Lines], so you can pass the position to
	// [niceyaml.Node.PathAt] or [niceyaml.Source.Offset] as it is.
	Position position.Position
	// Revision is the index in the history of the revision that holds the
	// position, as [Model.RevisionIndex] counts.
	Revision int
}

// Match is a search match of the viewport: the [Hit] of its first column
// and the end of its range. [Model.SearchMatch] returns the Match of a
// search match by its index, and [Model.SearchMatches] yields every one.
type Match struct {
	Hit
	// End is the position after the last column of the match, in the
	// coordinates of [Hit.Position]. The match thus covers the half-open
	// range from Hit.Position to End. A match that crosses a line break
	// ends on a later line of the revision. When a diff shows the next
	// line of the match from the other revision, End names the start of
	// the line after the last line that the revision holds.
	End position.Position
}

// Option configures a [Model].
//
// Available options:
//   - [WithPrinter]
//   - [WithContainerStyle]
//   - [WithSearcher]
//   - [WithFinder]
//   - [WithDiffer]
type Option func(*config)

// config holds the settings that an [Option] configures. An option takes
// it in place of the [Model] that embeds it, so only [New] can apply one.
type config struct {
	// The container style applied to the viewport frame.
	style    lipgloss.Style
	printer  *printer.Printer
	searcher Searcher
	// The differ that computes the diff on display. A nil differ selects
	// the default of [diff.Diff].
	differ *diff.Differ
}

// WithPrinter is an [Option] that sets the [*printer.Printer] the viewport
// renders with. Without it, the viewport creates a printer that renders
// with the theme from [theme.Charm] inside the box of [printer.WithBox]. A
// nil p selects that same default. Pass [printer.WithBox] to a printer of
// your own to draw the same box, with one cell of padding at the right of
// each row.
//
// The viewport never modifies the printer. Each render derives a copy with
// [printer.Printer.With] and the viewport's wrap width, so other renderers
// can share the same printer. The viewport pins that copy's container to
// the width of the content area.
func WithPrinter(p *printer.Printer) Option {
	return func(c *config) {
		c.printer = p
	}
}

// WithContainerStyle is an [Option] that sets the [lipgloss.Style] the
// viewport renders around its content, as [printer.WithContainerStyle]
// does for a printer. See [Model.SetContainerStyle].
//
//nolint:gocritic // hugeParam: Copying.
func WithContainerStyle(s lipgloss.Style) Option {
	return func(c *config) {
		c.style = containerFrame(s)
	}
}

// containerFrame returns s without the properties that size, align, or
// rewrite the rows that it wraps, as [printer.WithContainerStyle] drops
// them. It drops the width, the height, the maximum width and height, the
// alignment, Inline, the transform, and the string that
// [lipgloss.Style.SetString] sets.
//
//nolint:gocritic // hugeParam: Copying.
func containerFrame(s lipgloss.Style) lipgloss.Style {
	return s.
		UnsetWidth().
		UnsetHeight().
		UnsetMaxWidth().
		UnsetMaxHeight().
		UnsetAlign().
		UnsetInline().
		UnsetTransform().
		UnsetString()
}

// WithSearcher is an [Option] that sets the [Searcher] that search terms
// run through. Without it, and without [WithFinder], the viewport creates
// a [finder.Finder] with [finder.New], which folds case and ignores
// diacritics. A nil s, or one holding a nil pointer, selects that same
// default. [Model.SetSearcher] swaps the searcher at runtime.
func WithSearcher(s Searcher) Option {
	return func(c *config) {
		c.searcher = s
	}
}

// WithFinder is an [Option] that sets the [finder.Finder] that builds the
// search index. It is [WithSearcher] with f adapted to [Searcher]:
//
//	yamlviewport.WithFinder(finder.New(finder.Exact()))
//
// A nil f selects the default searcher, as a nil [WithSearcher] does.
// [Model.SetFinder] swaps the finder at runtime.
func WithFinder(f *finder.Finder) Option {
	return WithSearcher(finderAdapter(f))
}

// finderAdapter adapts f to [Searcher]. It returns nil for a nil f, so the
// caller selects the default searcher.
func finderAdapter(f *finder.Finder) Searcher {
	if f == nil {
		return nil
	}

	return finderSearcher{finder: f}
}

// WithDiffer is an [Option] that sets the [*diff.Differ] that computes the
// diff between two revisions. Every view mode, [Model.DiffStats], and
// [Model.DiffResult] read that diff. Without it, the viewport diffs with
// [diff.Diff], which compares lines by their content and aligns them with
// [go.jacobcolvin.com/niceyaml/diff/lcs.Hirschberg]. A nil d selects that
// same default. A differ from [diff.New] can compare lines by another key,
// as [diff.WithLineKey] sets, or align them with another algorithm, as
// [diff.WithAlgorithm] sets. This differ ignores spaces and tabs at the
// end of each line, and it keeps the indentation that sets the nesting of
// YAML:
//
//	yamlviewport.WithDiffer(diff.New(diff.WithLineKey(func(l *line.Line) string {
//		return strings.TrimRight(l.Content(), " \t")
//	})))
//
// The viewport computes the diff of a pair of revisions once and keeps the
// result until the pair, the history, or the differ changes. The differ
// must therefore return the same diff each time it compares the same two
// revisions. [Model.SetDiffer] swaps the differ at runtime.
//
// The viewport calls [diff.Differ.Diff] with a context that never ends, on
// the goroutine that calls [Model.Update], [Model.View], or the method
// that reads the diff. It panics when the differ returns an error.
// [diff.Differ.Diff] panics when its algorithm returns ops that break the
// rule of [go.jacobcolvin.com/niceyaml/diff/lcs.Algorithm]. A custom
// algorithm must therefore return valid ops and a nil error for every pair
// of revisions.
func WithDiffer(d *diff.Differ) Option {
	return func(c *config) {
		c.differ = d
	}
}

// New creates a new [Model] with the given options.
func New(opts ...Option) Model {
	var m Model

	for _, opt := range opts {
		opt(&m.config)
	}

	m.setInitialValues()

	return m
}

// Model is the Bubble Tea model for the YAML viewport. Create instances
// with [New].
//
// A zero Model does not have a printer, keymap, or searcher. It does not
// have rows, so [Model.View] returns "" and both scroll offsets remain
// at 0. Searching needs a searcher, which [New] or [Model.SetSearcher]
// sets, so a zero Model does not match any term until one of them runs.
// Construct every Model with [New] and any [Option] values.
//
// # Rows
//
// The viewport scrolls by rendered row, not by source line. A line that
// wraps to the viewport width or carries an annotation takes several rows.
// The vertical offset that [Model.YOffset], [Model.SetYOffset], and the
// scroll methods use counts those rows, so every row of the view is
// reachable. [printer.WithContainerStyle] gives the printer a container
// style, and the frame of that style adds rows above the first line and
// below the last. The methods named after rows, such as
// [Model.TotalRowCount] and [Model.VisibleRowCount], count rows. The
// methods named after lines, such as [Model.TotalLineCount] and
// [Model.VisibleLineCount], count the lines of the view.
//
// A layout change, such as a new width, style, printer, or wrap setting,
// keeps the same line at the top of the view. The top row keeps its place
// in that line. When the line does not have a row at that place in the new
// layout, the last row of the line takes the top. A top row in the
// container frame keeps its place in that frame in the same way. A view at
// the top remains at the top, so a frame that appears or grows shows its
// outer row.
//
// A change of view mode without a diff is a layout change too, because
// every mode shows the same lines. [Model.ReplaceRevision] counts as a
// layout change as well, whatever the revision it swaps in holds.
//
// A change of content scrolls to the top, or to the first search match
// when the term has one. [Model.SetRevisions] changes the content, and so
// does a move to another revision. So does [Model.SetDiffer] with another
// differ while a diff shows. [Model.AppendRevision] changes the content
// only when the history is empty.
//
// A presentation change shows the current revision in other rows. A diff
// mode that changes [Model.DiffBaseIndex] is one. So are a view mode while
// a diff shows and a hunk context while hunks of a diff show.
//
// A presentation change repeats the last search scroll or [Model.Reveal]
// in the new rows while the line that the scroll left at the top remains
// there. A search step, a new search term, and a change of content each
// scroll to the selected match. After such a scroll, the change scrolls to
// the selected match of the new rows. After a Reveal, it reveals the same
// [Hit] in the new rows. A later scroll that brings another line to the
// top, such as one from [Model.GotoTop], ends the repeat. A layout change
// keeps the same line at the top, so it does not end the repeat.
//
// Without a scroll to repeat, a presentation change keeps the line of the
// current revision at the top of the view. It also keeps the horizontal
// offset. The change keeps the line and the offset too when the new rows
// do not hold a match to scroll to, or do not show the Hit to reveal. The
// view shows the line from the first row of its block. That block holds
// the rows above the content of the line, such as a hunk header. When the
// hunks do not cover the line, the first line of the hunks after it takes
// the top. The last line of the last hunk takes the top when no hunk
// follows. A view that ends before it can put the line at the top scrolls
// to its bottom.
//
// The line at the top is the line that owns the top row. Some rows show
// only a line of the revision that the diff compares with, such as a
// deleted line. Such a row stands for the first line of the current
// revision on a later row of the diff. When no later row shows one, it
// stands for the last one on an earlier row. A row of the bottom frame of
// the container stands for the last line of the view. A view at its first
// row or in the top frame starts the new view at its first row. So does a
// diff without lines of the current revision.
//
// A presentation change records the line that it means to put at the top.
// The next presentation change starts from the recorded line instead of
// the top row. It does so while the same line of the view remains at the
// top and the current revision holds the recorded line. For example, hunks
// that fit the screen show from their first row, and the hunks of a diff
// without changes do not show any line. The next view mode then starts
// from the line that the hunks did not show at the top.
//
// A change that keeps the line at the top in place of a scroll records
// that scroll with the line. The next change repeats the scroll in new
// rows that hold a match, or that show the Hit of the Reveal. For example,
// hunks that do not cover the revealed line keep the line at the top, and
// the next view mode reveals the line again.
//
// A change of content drops the recorded line, and its scroll to the first
// match starts a new repeat. [Model.GotoTop] at the first row leaves the
// same line at the top, so the viewport keeps the recorded line or scroll.
// A parent that wants the new view at its first row calls GotoTop after
// the presentation change.
//
// With a match in the new rows, a presentation change keeps the selected
// match when the new rows show it at the Hit that [Model.SearchMatch]
// reports. Otherwise it selects the first match at or after the place of
// the old match in the current revision. The change selects the first
// match when no match follows that place, or when the change does not have
// a place. [Model.SearchNext] wraps from the last match to the first in
// the same way. A change that repeats a search scroll then scrolls to the
// selected match. Any other change does not scroll to it, so the view
// might not show the selected match.
//
// The place of a match on a line that the current revision holds is the
// line and the column of the match. An unchanged line of a diff is such a
// line, whichever revision the Hit of the match names. A match on any
// other line, such as a deleted line, stands for the first line of the
// current revision on its row or on a later row of the diff. Its place is
// the start of that line, and a match without such a line does not have a
// place. Without a selected match, the place is the start of the line that
// the change starts from, the recorded line or the line at the top. A
// change that starts the new view at its first row does not have a place.
//
// A search or [Model.Reveal] waits to scroll while the content area does
// not have room for a row, such as before the parent sizes the viewport
// from the first [tea.WindowSizeMsg]. When the area has room, the viewport
// centers the current match or the revealed position in the layout that it
// has then. A search without a current match at that point leaves the view
// in place. The scroll sets the offsets, so a layout change before that
// point does not keep the top line. Reveal reports its result at the call,
// before the scroll runs.
//
// [Model.SetYOffset], [Model.SetXOffset], and the scroll methods drop a
// scroll that waits, and so does a change of content. A change of content
// waits again to scroll to its first match, when the term has one.
// [Model.ReplaceRevision] and presentation changes keep a scroll that
// waits. A presentation change replaces a search scroll that waits with a
// scroll to the match that it selects in the new rows. It drops the search
// scroll when the new rows do not hold a match.
//
// A Reveal that waits scrolls to the place that its [Hit] has in the views
// that the viewport shows when the scroll runs. A Reveal whose Hit those
// views do not show leaves the view in place. A Reveal that waits takes
// the place of the recorded line and the recorded scroll. A presentation
// change thus starts from the line at the top row, and it keeps the
// selected match without a scroll to it. The Reveal sets the offsets when
// it runs, so the view might not show the selected match.
type Model struct {
	config

	// Index over the lines on display. The Model loads it from the
	// searcher on the first search after the lines or the searcher change.
	// In side-by-side mode, index covers the left pane and indexRight
	// covers the right one.
	index      Index
	indexRight Index
	// Revision history. The revIndex field selects the revision on
	// display.
	revisions []Revision
	// Cached diff between the base and current revisions at the indexes
	// that diffKey holds.
	diffResult *diff.Result
	// Copies of the views of the base and current revisions, by
	// [diff.Side], that the Model took when it computed diffResult from
	// them. They hold every line that the diff shows and the marks that
	// each line carries into the views of the diff.
	diffViews [2]*line.View
	// The content on display before search highlights, for the left pane
	// or main content and for the right pane of a side-by-side diff. In
	// ViewModeFull: the unified diff, or the view of the revision. In
	// ViewModeHunks with diff: the hunks of the diff with their headers.
	// In ViewModeSideBySide with diff: the Before and After views. Without
	// a diff, every mode shows the view of the revision on the left and
	// nil on the right.
	//
	// A base is the model's own copy of the view that the Revision
	// returns, or the view of the diff. A base never carries search
	// highlights. A layout or a render slices the lines that it needs from
	// a base and adds the highlights of those lines to the slice. Each
	// term or selection therefore starts without the highlights of the one
	// before it.
	baseLeft, baseRight *line.View
	// The indexes in leftMatches and rightMatches of the matches that
	// cover each line, keyed by the index of the line in the content, in
	// ascending order. A slice of a pane finds the highlights of its lines
	// here.
	leftLines, rightLines map[int][]int
	// Rendered row counts of the view. Copies of the Model share one cache
	// until a layout change gives a copy its own. The counts that the
	// value-receiver View fills therefore remain in the cache of the Model
	// that View copied. The cache locks its fill, so copies can render on
	// separate goroutines.
	rows *rowCache
	// The scroll that scrollTo deferred because the content area did not
	// have room for a row, or nil. The first call to ensureRows with room
	// runs it. Every change that gives the area room calls ensureRows, so
	// a scroll waits only while the area does not have room.
	pending *scrollTarget
	// Current search query.
	searchTerm string
	// KeyMap contains the keybindings for viewport navigation.
	KeyMap        KeyMap
	searchMatches []searchMatch
	// The matches in each pane, or in the content of the unified view on
	// the left. The unified view sorts its matches into document order, so
	// the index of a match here is its index in searchMatches. Each
	// side-by-side pane keeps the order that its Index returned.
	leftMatches    position.Ranges
	rightMatches   position.Ranges
	horizontalStep int
	revIndex       int
	diffMode       DiffMode
	diffKey        [2]int
	// MouseWheelDelta is the number of rows to scroll per mouse wheel
	// tick. Default: 3.
	MouseWheelDelta int
	width           int
	searchIndex     int
	yOffset         int
	height          int
	xOffset         int
	viewMode        ViewMode
	hunkContext     int
	// The line at the top of the view and the row within it when a layout
	// change dropped the row counts. A presentation change sets them to
	// the first row of the line that it keeps. A line of -1 stands for the
	// top of the view or the container frame above the first line. A line
	// one past the last stands for the frame below the last line. For
	// either frame, the row counts from the first row of the frame.
	anchorLine int
	anchorRow  int
	// What the next presentation change repeats in the new views. That is
	// the last scroll to a search match or to the Hit of a Reveal, or the
	// line that the last presentation change put at the top. Each scroll
	// that scrollTo runs writes it. A presentation change reads it and
	// then writes it, and every rebuild of the views clears it.
	held heldPlace
	// Reports that the base views or the searcher changed since the
	// searcher last loaded them.
	searcherStale bool
	// MouseWheelEnabled enables mouse wheel scrolling. Default: true.
	MouseWheelEnabled bool
	// Wraps lines to the viewport width when true.
	wrapEnabled bool
	// Reports that anchorLine and anchorRow wait for ensureRows to restore
	// them.
	anchored bool
}

// heldPlace is what the next presentation change repeats in the new views.
// It applies while [Model.TopLine] returns the index that the scroll or
// the change that wrote it saw. A record of the kind heldTop also needs
// the current revision to hold its line.
type heldPlace struct {
	// The Hit of a Reveal, for the kind heldReveal.
	hit Hit
	// The line of the current revision that a presentation change put at
	// the top of the view, or meant to put there, when hasLine is set. A
	// scroll does not set it.
	line int
	// The index of the line at the top of the view after the scroll or the
	// change, as [Model.TopLine] returns it.
	top     int
	kind    heldKind
	hasLine bool
}

// heldKind names what a [heldPlace] repeats.
type heldKind int

const (
	// The kind of the zero heldPlace, which does not repeat anything.
	heldNone heldKind = iota
	// The record repeats the line at the top of the view.
	heldTop
	// The record repeats the scroll to the selected search match.
	heldMatch
	// The record repeats the Reveal of its Hit.
	heldReveal
)

// scrollTarget is a range for scrollTo to center: a search match or a
// revealed position.
type scrollTarget struct {
	// The range, in the content of the left pane, or of the right one when
	// right is true.
	rng position.Range
	// The Hit of a Reveal. ReplaceRevision and a presentation change can
	// change the views while the scroll waits. A deferred scroll without
	// match set therefore finds hit again in the views on display when
	// ensureRows runs the scroll.
	hit   Hit
	right bool
	// Reports that the range is the current search match. A deferred
	// scroll with match set scrolls to the match that is current when
	// ensureRows runs the scroll, not to this range.
	match bool
}

func (m *Model) setInitialValues() {
	m.KeyMap = DefaultKeyMap()
	m.MouseWheelEnabled = true
	m.MouseWheelDelta = 3
	m.horizontalStep = defaultHorizontalStep
	m.hunkContext = 3 // Default context lines around diff hunks.
	m.wrapEnabled = true
	m.searchIndex = -1

	if m.printer == nil {
		m.printer = defaultPrinter()
	}

	if isNil(m.searcher) {
		m.searcher = finderSearcher{finder: finder.New()}
	}

	m.relayout()
}

// defaultPrinter returns the printer that a [Model] renders with when the
// caller does not set one. It renders with the theme from [theme.Charm]
// inside the box of [printer.WithBox].
func defaultPrinter() *printer.Printer {
	return printer.New(printer.WithStyles(theme.Charm()), printer.WithBox(true))
}

// Init returns the command that starts the viewport. The viewport does not
// need one, so Init returns nil. Its signature matches [tea.Model.Init],
// so a parent model can call it from its own Init.
//
//nolint:gocritic // hugeParam: value receivers match the Bubble Tea update loop.
func (m Model) Init() tea.Cmd {
	return nil
}

// Height returns the height of the viewport.
func (m *Model) Height() int {
	return m.height
}

// SetHeight sets the height of the viewport and clamps the scroll offsets
// to the new bounds.
func (m *Model) SetHeight(h int) {
	m.height = h

	// Row counts do not depend on the height, so SetHeight keeps the
	// cache. It clamps the offsets now rather than on their next read.
	// Otherwise a read between two resizes decides where the second resize
	// leaves the view.
	m.ensureRows()
}

// Width returns the width of the viewport.
func (m *Model) Width() int {
	return m.width
}

// SetWidth sets the width of the viewport and clamps the scroll offsets to
// the new bounds. SetWidth does not move the view when the content width
// does not change, such as when w is the current width.
func (m *Model) SetWidth(w int) {
	old := m.paneWidth()

	m.width = w

	// Row counts depend on the width only through the pane width.
	if m.paneWidth() == old {
		return
	}

	m.relayout()

	// A width that gives the content area room runs a scroll that waits
	// for it, as SetHeight does.
	if m.pending != nil {
		m.ensureRows()
	}
}

// relayout responds to a layout change, such as a new printer, style, wrap
// setting, or width, without rebuilding the view. It gives the Model an
// empty row count cache and leaves any copy that shares the old cache
// untouched. The next read of the scroll bounds fills the new cache.
//
// Row offsets from the old cache point at other lines after the rows
// reflow. So relayout calls anchorTop to record the top line as the old
// layout shows it. The next call to ensureRows scrolls back to that line.
// A scroll that waits for room replaces the anchor, so anchorTop does not
// record the top line then.
func (m *Model) relayout() {
	m.anchorTop()

	m.rows = &rowCache{}
}

// remeasure responds to a change of decoration confined to the lines that
// ranges cover, such as a move of the selected search match. It lays out
// those lines again, because a highlight style can change the width of the
// text that it styles.
//
// When a row count or width differs from the cache, remeasure gives the
// Model a new cache that keeps the counts of every other line. Otherwise
// the Model keeps its cache, which already holds those counts. Like
// relayout, it leaves any copy that shares the old cache untouched and
// records the top line for ensureRows to restore. An empty cache does not
// hold any counts to keep, so remeasure drops it as relayout does. A call
// without ranges does not lay out any line, so remeasure keeps the cache.
func (m *Model) remeasure(ranges ...position.Range) {
	// A Model without a printer, such as a zero Model, fills its cache
	// without measuring any line, so it does not have counts to keep.
	if m.rows == nil || !m.rows.filled() || m.printer == nil {
		m.relayout()

		return
	}

	// Without ranges, a slice of a pane does not hold a line, so its
	// layout does not change any count.
	if len(ranges) == 0 {
		return
	}

	m.anchorTop()

	spans := make([]position.Span, 0, len(ranges))
	for _, r := range ranges {
		spans = append(spans, r.LineSpan())
	}

	p := m.renderPrinter(m.paneWidth())

	left := m.highlightedWithin(false, spans...)
	leftLayout := p.Layout(left)
	changed := m.rows.differs(leftLayout, left, m.rows.left, m.rows.leftWidths, m.rows.leftAbove)

	var (
		right       *line.View
		rightLayout printer.Layout
	)

	if m.rows.right != nil && m.baseRight != nil {
		right = m.highlightedWithin(true, spans...)
		rightLayout = p.Layout(right)
		changed = changed || m.rows.differs(rightLayout, right, m.rows.right, m.rows.rightWidths, m.rows.rightAbove)
	}

	// The cache already holds the counts of a decoration that keeps every
	// row count and width, such as a highlight that changes only color.
	if !changed {
		return
	}

	c := m.rows.clone()
	c.measure(leftLayout, left, c.left, c.leftWidths, c.leftAbove)

	if right != nil {
		c.measure(rightLayout, right, c.right, c.rightWidths, c.rightAbove)
	}

	c.sum()

	m.rows = c
}

// anchorTop records the line at the top of the view and the row within it
// for ensureRows to restore after the rows reflow. It reads the top line
// from the vertical offset clamped to the bounds of the current layout. It
// keeps an anchor that ensureRows has not restored yet, so several changes
// in sequence keep the original top line.
//
// A frame row does not belong to any line, so a top row in the container
// frame anchors to the frame instead. The first row of the view anchors to
// the top frame even when the layout does not have one. A view at the top
// therefore remains there when a frame appears.
//
// A deferred scroll replaces the anchor, so anchorTop does not record an
// anchor while one waits. The caller might have set the new size already.
// The rows have not reflowed yet, so a read of the top line here runs that
// scroll on the old row counts.
func (m *Model) anchorTop() {
	if m.anchored || m.pending != nil || m.rows == nil || !m.rows.filled() || len(m.rows.left) == 0 {
		return
	}

	first, _ := m.rowWindow()
	n := len(m.rows.left)

	switch {
	case m.yOffset < max(1, m.rows.sums[0]):
		m.anchorLine = -1
		m.anchorRow = m.yOffset

	case m.yOffset >= m.rows.sums[n]:
		m.anchorLine = n
		m.anchorRow = m.yOffset - m.rows.sums[n]

	default:
		m.anchorLine = first
		m.anchorRow = m.yOffset - m.rows.sums[first]
	}

	m.anchored = true
}

// renderPrinter returns the printer to render with. It specializes the
// configured printer to the viewport's word wrap setting and to the given
// content width. The printer counts the horizontal frame of its container
// style in that width, so a wrapped line and the frame around it together
// fit the content area.
//
// The printer's container takes the given width, so the box that it
// draws covers the same columns for every window. A container without
// that width shrinks to the widest row of the window. A window of short
// lines then draws its border inside the edge of the content area.
//
// A render prints a slice of the view, so renderPrinter sizes the gutter
// for the largest line number of the whole view rather than of the window.
// Every window then lines up with the layout. In side-by-side mode both
// panes get the gutter of the longer revision, so the one horizontal
// offset lands on the same content column in both. The row cache holds
// that number. The fillRows method computes it whenever the lines, the
// printer, or the panes change, so the caller fills the cache first.
func (m *Model) renderPrinter(width int) *printer.Printer {
	wrapWidth := 0
	if m.wrapEnabled {
		wrapWidth = width
	}

	return m.printer.With(
		printer.WithWrapWidth(wrapWidth),
		printer.WithMaxNumber(m.rows.maxNumber),
		printer.WithContainerWidth(width),
	)
}

// SetPrinter sets the [*printer.Printer] the viewport renders with. See
// [WithPrinter]. A nil p selects the default printer, as a nil
// [WithPrinter] does.
//
// SetPrinter keeps the view, its diff, and its search matches. A theme
// switch therefore costs one render and does not rebuild the diff or the
// search index.
func (m *Model) SetPrinter(p *printer.Printer) {
	if p == nil {
		p = defaultPrinter()
	}

	// A printer never changes after its construction, so a call with the
	// printer already set keeps the row counts.
	if p == m.printer {
		return
	}

	m.printer = p
	m.relayout()
}

// SetSearcher sets the [Searcher] that search terms run through. See
// [WithSearcher]. A nil s, or one holding a nil pointer, selects the
// default searcher, as a nil [WithSearcher] does.
//
// SetSearcher drops the indexes that the old searcher loaded, so the
// next search loads the content through s. With a search term set, it
// runs the term through s at once, as a new term does in
// [Model.SetSearchTerm]. The search then starts at the first match and
// scrolls to it. SetSearcher keeps the revisions, the diff, and the
// view settings. A key binding can thus switch between a search that
// folds case and one that does not:
//
//	if exact {
//		m.viewport.SetFinder(finder.New(finder.Exact()))
//	} else {
//		m.viewport.SetFinder(nil)
//	}
//
// SetSearcher refreshes the search on every call, even when s is the
// searcher already set.
func (m *Model) SetSearcher(s Searcher) {
	if isNil(s) {
		s = finderSearcher{finder: finder.New()}
	}

	m.searcher = s
	m.index = nil
	m.indexRight = nil
	m.searcherStale = true

	if m.searchTerm == "" {
		return
	}

	// Only the lines of the old matches and of the new ones change style,
	// so only they need new row counts.
	changed := m.matchRanges()

	// The match index of the old searcher points at an arbitrary match of
	// the new one.
	m.searchIndex = -1
	m.refreshSearch()
	m.remeasure(append(changed, m.matchRanges()...)...)
	m.scrollToCurrentMatch()
}

// SetFinder sets the [finder.Finder] that builds the search index. It is
// [Model.SetSearcher] with f adapted to [Searcher], as [WithFinder] adapts
// it. A nil f selects the default searcher, as a nil [WithFinder] does.
func (m *Model) SetFinder(f *finder.Finder) {
	m.SetSearcher(finderAdapter(f))
}

// SetDiffer sets the [*diff.Differ] that computes the diff between two
// revisions. See [WithDiffer], which states what the viewport requires of
// the differ. A nil d selects the default, as a nil [WithDiffer] does.
//
// SetDiffer does nothing when d is the differ already set. Otherwise it
// drops the cached diff, and while a diff shows it computes the diff again
// with d. The new diff is a change of content, as the [Model] doc defines
// one. A key binding can thus switch between two differs, such as the
// default and one that ignores spaces at the end of each line:
//
//	if ignoreTrailing {
//		m.viewport.SetDiffer(trailingDiffer)
//	} else {
//		m.viewport.SetDiffer(nil)
//	}
func (m *Model) SetDiffer(d *diff.Differ) {
	if d == m.differ {
		return
	}

	m.differ = d
	m.diffResult = nil

	if m.ShowingDiff() {
		m.rebuildViews()
	}
}

// SetRevisions replaces the revision history with rs and shows the last
// revision. The call is a change of content, as the [Model] doc defines
// one. The view therefore starts at the top, or at the first search match
// when the search term has one. SetRevisions builds only the view and diff
// of the last revision, so loading a history costs one diff. Without
// arguments it leaves the history empty, as [Model.ClearRevisions] does.
//
// The viewport displays the view that each revision returns, including its
// decoration. It adds its search highlights to a copy of the view, so it
// never changes the view itself. See [Revision].
//
// SetRevisions reports whether it set the history. It reports false and
// leaves the viewport as it is when rs holds a nil revision, or one that
// holds a nil pointer or nil func, such as a nil [*niceyaml.Source]. The
// index of a revision in the history is therefore its index in rs. A
// parent that keeps its documents in a slice of its own reads that slice
// at [Hit.Revision].
func (m *Model) SetRevisions(rs ...Revision) bool {
	if slices.ContainsFunc(rs, func(r Revision) bool { return isNil(r) }) {
		return false
	}

	// The caller keeps rs, so the history takes a copy.
	m.revisions = slices.Clone(rs)
	m.revIndex = max(0, len(rs)-1)
	// The cached diff names its revisions by index, and an index of the
	// new history can hold another revision.
	m.diffResult = nil
	m.rebuildViews()

	return true
}

// AppendRevision adds r to the end of the history and does not move the
// view. It keeps the revision on display, both scroll offsets, the
// selected search match, and a scroll that waits. On an empty history, the
// viewport shows r, as [Model.SetRevisions] does. A parent that follows
// the latest revision moves to it after the call:
//
//	following := m.AtLatestRevision()
//	m.AppendRevision(r)
//	if following {
//		m.GotoRevision(m.RevisionCount() - 1)
//	}
//
// AppendRevision reports whether it added r. It reports false and leaves
// the history as it is for a nil r, or an r that holds a nil pointer or
// nil func.
func (m *Model) AppendRevision(r Revision) bool {
	if isNil(r) {
		return false
	}

	// Copies of a Model share the backing array of revisions, so the
	// append must not write into spare capacity that another copy can
	// reach.
	m.revisions = append(slices.Clip(m.revisions), r)

	if len(m.revisions) == 1 {
		m.revIndex = 0
		m.rebuildViews()
	}

	return true
}

// ReplaceRevision swaps the revision at index i of the history for r and
// reports true. It reports false and leaves the viewport as it is for an
// index outside the history, a nil r, or an r that holds a nil pointer or
// nil func.
//
// When the viewport shows revision i, as the current revision or as the
// revision that a diff compares with, it reads the views again and
// computes the diff again. The marks that a caller added to a view after
// the viewport read it then show.
//
// The swap counts as a layout change, as the [Model] doc defines one. The
// line at the top of the view keeps its index, and the top row keeps its
// place in that line. The viewport also keeps the horizontal offset, the
// index of the selected search match, and a scroll that waits. A view
// without a line at the index of the top line scrolls to the bottom. A
// search without a match at the selected index selects the first match.
//
// The viewport keeps the index of the top line and not its text. For an r
// with the content of the revision that it replaces, such as a view with
// other marks, the index names the same line. For an r with other content
// it names whichever line has that index. A caller that swaps in other
// content calls [Model.GotoTop] or [Model.Reveal] after the swap.
//
// For any other index, ReplaceRevision only stores r and does not change
// the view.
func (m *Model) ReplaceRevision(i int, r Revision) bool {
	if i < 0 || i >= len(m.revisions) || isNil(r) {
		return false
	}

	shown := i == m.revIndex || i == m.DiffBaseIndex()

	// Copies of a Model share the backing array of revisions, so
	// ReplaceRevision swaps the revision in a new array.
	m.revisions = slices.Clone(m.revisions)
	m.revisions[i] = r

	// The cached diff can compare a pair that is not on display, such as
	// the pair that showed before SetDiffMode turned the diff off.
	if slices.Contains(m.diffKey[:], i) {
		m.diffResult = nil
	}

	if shown {
		m.reloadViews()
	}

	return true
}

// ClearRevisions removes all revisions from the history.
func (m *Model) ClearRevisions() {
	m.SetRevisions()
}

// Revision returns the revision at index i of the history, as
// [Model.RevisionIndex] counts, and true. It reports false for an index
// outside the history.
func (m *Model) Revision(i int) (Revision, bool) {
	r := m.revision(i)

	return r, r != nil
}

// RevisionIndex returns the current revision index. It returns 0 without
// revisions.
func (m *Model) RevisionIndex() int {
	return m.revIndex
}

// RevisionName returns the name of the current revision. It returns an
// empty string without revisions.
func (m *Model) RevisionName() string {
	if !m.hasRevision() {
		return ""
	}

	return m.currentRevision().Name()
}

// RevisionNames returns all revision names in order, or nil without
// revisions.
func (m *Model) RevisionNames() []string {
	if len(m.revisions) == 0 {
		return nil
	}

	names := make([]string, len(m.revisions))
	for i, s := range m.revisions {
		names[i] = s.Name()
	}

	return names
}

// GotoRevision navigates to the revision at index, clamped to the valid
// range. Index 0 always shows the first revision without diff markers.
// Indexes 1 through N-1, inclusive, show a diff based on the current
// [DiffMode].
func (m *Model) GotoRevision(index int) {
	if !m.hasRevision() {
		return
	}

	index = clamp(index, 0, len(m.revisions)-1)
	if index == m.revIndex {
		return
	}

	m.revIndex = index
	m.rebuildViews()
}

// RevisionCount returns the number of revisions in the history.
func (m *Model) RevisionCount() int {
	return len(m.revisions)
}

// AtFirstRevision reports whether the viewport is at revision index 0.
func (m *Model) AtFirstRevision() bool {
	return m.revIndex == 0
}

// AtLatestRevision reports whether the viewport is at the latest revision.
func (m *Model) AtLatestRevision() bool {
	return m.revIndex >= len(m.revisions)-1
}

// ShowingDiff reports whether the viewport is displaying a diff between
// revisions.
//
// It reports true when the viewport is past the first revision and the
// [DiffMode] is not [DiffModeNone].
func (m *Model) ShowingDiff() bool {
	return m.hasRevision() && m.revIndex > 0 && m.diffMode != DiffModeNone
}

// DiffStats returns the number of added and removed lines in the current
// diff, as [diff.Result.Stats] counts them.
//
// It returns the zero [diff.Stats] when the viewport does not show a diff:
// at the first revision, in [DiffModeNone], or without revisions.
func (m *Model) DiffStats() diff.Stats {
	if !m.ShowingDiff() {
		return diff.Stats{}
	}

	return m.getDiffResult().Stats()
}

// DiffResult returns the diff on display and true. It reports false when
// the viewport does not show a diff, as [Model.ShowingDiff] reports.
//
// The viewport renders every view of the diff from the returned
// [*diff.Result]. It keeps the Result until it compares another pair of
// revisions, or until a change of the history, such as
// [Model.ReplaceRevision], or a call to [Model.SetDiffer] drops it. A
// parent can walk the changes with the Result, such as to count them or to
// reveal the next one. Each [diff.Origin] of the Result names a line of
// one of the two revisions on display, and [Model.Reveal] takes that line
// as a [Hit]:
//
//	rev := m.viewport.RevisionIndex()
//	if origin.Side == diff.Before {
//		rev = m.viewport.DiffBaseIndex()
//	}
//
//	m.viewport.Reveal(yamlviewport.Hit{
//		Revision: rev,
//		Position: position.New(origin.Index, 0),
//	})
//
// The renderings of the Result do not carry the marks of the revisions.
// [diff.Result.Carry] copies them onto a rendering from the views of the
// two revisions.
func (m *Model) DiffResult() (*diff.Result, bool) {
	if !m.ShowingDiff() {
		return nil, false
	}

	return m.getDiffResult(), true
}

// DiffBaseIndex returns the index of the revision that the diff compares
// the current one with under the current [DiffMode], or -1 when the
// viewport does not show a diff. The diff shows that revision as the
// [diff.Before] side and the current revision as the [diff.After] side.
func (m *Model) DiffBaseIndex() int {
	return m.diffBase(m.diffMode)
}

// diffBase returns the index of the revision that a diff in mode compares
// the current one with, or -1 when the viewport does not show a diff in
// that mode.
func (m *Model) diffBase(mode DiffMode) int {
	switch {
	case !m.hasRevision() || m.revIndex == 0 || mode == DiffModeNone:
		return -1
	case mode == DiffModeOrigin:
		return 0
	default:
		return m.revIndex - 1
	}
}

// DiffMode returns the current diff display mode.
func (m *Model) DiffMode() DiffMode {
	return m.diffMode
}

// SetDiffMode sets the diff display mode and rebuilds the view when the
// change shows other content. It does not move the view when the mode is
// already set, or when the viewport shows a diff neither before nor after
// the change. It also does not move the view when both modes compare with
// the same revision, as [DiffModeAdjacent] and [DiffModeOrigin] do at
// revision index 1. An undefined mode counts as [DiffModeAdjacent], the
// default. A rebuild is a presentation change, as the [Model] doc defines
// one.
func (m *Model) SetDiffMode(mode DiffMode) {
	if mode < DiffModeAdjacent || mode > DiffModeNone {
		mode = DiffModeAdjacent
	}

	if mode == m.diffMode {
		return
	}

	if m.diffBase(mode) == m.DiffBaseIndex() {
		m.diffMode = mode

		return
	}

	// The line at the top comes from the diff on display, so the mode
	// changes after rebuildPresentation reads it.
	m.rebuildPresentation(func() { m.diffMode = mode })
}

// ToggleDiffMode cycles between diff modes, in the order
// [DiffModeAdjacent], [DiffModeOrigin], [DiffModeNone]. The view rebuilds
// as it does for [Model.SetDiffMode].
func (m *Model) ToggleDiffMode() {
	switch m.diffMode {
	case DiffModeAdjacent:
		m.SetDiffMode(DiffModeOrigin)
	case DiffModeOrigin:
		m.SetDiffMode(DiffModeNone)
	default:
		m.SetDiffMode(DiffModeAdjacent)
	}
}

// ViewMode returns the current view mode.
func (m *Model) ViewMode() ViewMode {
	return m.viewMode
}

// SetViewMode sets the view mode and rebuilds the view when the viewport
// shows a diff. Without a diff every mode renders the revision as
// [ViewModeFull] does, so the call only stores the mode and does not move
// the view. The mode takes effect when a diff shows. An undefined mode
// counts as [ViewModeFull], the default. A rebuild is a presentation
// change, as the [Model] doc defines one.
func (m *Model) SetViewMode(mode ViewMode) {
	if mode < ViewModeFull || mode > ViewModeSideBySide {
		mode = ViewModeFull
	}

	if mode == m.viewMode {
		return
	}

	// Without a diff every mode shows the same rows at the same width.
	if !m.ShowingDiff() {
		m.viewMode = mode

		return
	}

	m.rebuildPresentation(func() { m.viewMode = mode })
}

// ToggleViewMode cycles through the view modes in the order
// [ViewModeFull], [ViewModeHunks], [ViewModeSideBySide]. The view rebuilds
// as it does for [Model.SetViewMode].
func (m *Model) ToggleViewMode() {
	switch m.viewMode {
	case ViewModeFull:
		m.SetViewMode(ViewModeHunks)
	case ViewModeHunks:
		m.SetViewMode(ViewModeSideBySide)
	default:
		m.SetViewMode(ViewModeFull)
	}
}

// HunkContext returns the number of context lines shown around diff hunks.
func (m *Model) HunkContext() int {
	return m.hunkContext
}

// SetHunkContext sets the number of context lines shown around diff hunks
// in [ViewModeHunks]. The view rebuilds when that mode shows a diff.
// Otherwise the call does not move the view. A rebuild is a presentation
// change, as the [Model] doc defines one. The default is 3.
func (m *Model) SetHunkContext(n int) {
	n = max(0, n)
	if n == m.hunkContext {
		return
	}

	if m.viewMode != ViewModeHunks || !m.ShowingDiff() {
		m.hunkContext = n

		return
	}

	m.rebuildPresentation(func() { m.hunkContext = n })
}

// WordWrap reports whether lines wrap to the viewport width.
func (m *Model) WordWrap() bool {
	return m.wrapEnabled
}

// SetWordWrap turns word wrapping on or off. Enabling it returns the view
// to its first column. A call with the setting already in place does not
// move the view. The default is on.
func (m *Model) SetWordWrap(enabled bool) {
	if enabled == m.wrapEnabled {
		return
	}

	m.wrapEnabled = enabled

	if enabled {
		m.xOffset = 0
	}

	m.relayout()
}

// ToggleWordWrap toggles word wrapping on or off. See [Model.SetWordWrap].
func (m *Model) ToggleWordWrap() {
	m.SetWordWrap(!m.wrapEnabled)
}

// ContainerStyle returns the container style applied to the viewport
// frame, without the properties that [Model.SetContainerStyle] ignores.
func (m *Model) ContainerStyle() lipgloss.Style {
	return m.style
}

// SetContainerStyle sets the container style applied to the viewport
// frame.
//
// The viewport owns the size and the alignment of the container, as
// [printer.WithContainerStyle] does for a printer. It ignores the width,
// the height, the maximum width and height, the alignment, Inline, the
// transform, and the string that [lipgloss.Style.SetString] sets. It draws
// s with every other property, such as the margins, the border, the
// padding, the colors, and the text attributes. Each content row thus
// renders as one row of [Model.View]. Use [Model.SetWidth] and
// [Model.SetHeight] to size the view.
//
// The frame size changes the content area, so the scroll offsets clamp to
// it. A style that changes the content width keeps the same line at the
// top, as far as that clamp allows. Any other style, such as one that
// changes only a border color or the vertical padding, moves the view only
// as far as that clamp does.
//
//nolint:gocritic // hugeParam: Copying.
func (m *Model) SetContainerStyle(s lipgloss.Style) {
	s = containerFrame(s)
	prev := m.style
	old := m.paneWidth()

	m.style = s

	// Row counts depend on the style only through the pane width, so an
	// unchanged pane width keeps the cache. The vertical frame still sets
	// the content height, so the offsets clamp now, as SetHeight does.
	if m.paneWidth() == old {
		m.ensureRows()

		return
	}

	// The style sets the content height that bounds the offset, so
	// anchorTop reads the top line under the old style.
	m.style = prev
	m.anchorTop()

	m.style = s
	m.relayout()

	// Then ensureRows restores the top line in the new layout and clamps
	// the offsets to the new content area, as it does for an unchanged
	// pane width.
	m.ensureRows()
}

// NextRevision moves to the next revision in history. At the latest
// revision it leaves the viewport as it is.
func (m *Model) NextRevision() { m.GotoRevision(m.revIndex + 1) }

// PreviousRevision moves to the previous revision in history. At the first
// revision, index 0, it leaves the viewport as it is.
func (m *Model) PreviousRevision() { m.GotoRevision(m.revIndex - 1) }

// rebuildViews rebuilds the displayed views from the revision, diff mode,
// and view mode, as resetViews does. It then scrolls to the first search
// match in the new content when the search term has one. Rendering itself
// waits for View, which renders only the visible window.
//
// Every change of content calls rebuildViews. A match index or row offset
// from the old content points at an arbitrary line of the new content. The
// view therefore scrolls to the top, or to the first match in the new
// content. A presentation change calls rebuildPresentation instead. It
// selects a match from the place of the match that the old views selected,
// and it repeats the held place in the new views. ReplaceRevision calls
// reloadViews.
func (m *Model) rebuildViews() {
	m.resetViews()
	m.scrollToCurrentMatch()
}

// resetViews rebuilds the displayed views from the revision, diff mode,
// and view mode, then refreshes the search state at its first match. It
// drops both offsets, the cached row counts, and a deferred scroll,
// because they name rows of the old views. The held place describes the
// old views too, so resetViews drops it. The caller selects a match and
// scrolls, and that scroll writes the held place for the new views.
func (m *Model) resetViews() {
	m.searchIndex = -1
	m.held = heldPlace{}
	m.loadViews()

	// The old row counts describe other lines, so the cache starts empty.
	// Unlike relayout, resetViews does not anchor the view to a line of
	// the old content. The horizontal offset describes them too, and a
	// scroll to a search match in the new content sets it again.
	m.anchored = false
	m.yOffset = 0
	m.xOffset = 0
	m.rows = &rowCache{}

	// A deferred scroll targets a range of the old content, so resetViews
	// drops it with the offsets. A scroll to a match in the new content
	// defers again when the content area does not have room.
	m.pending = nil
}

// rebuildPresentation runs set, which changes how the views present the
// current revision. It then rebuilds the views, as the [Model] doc
// describes a presentation change. Only the old diff and modes map the
// rows of the views on display to lines of the revision. It therefore
// reads the held place that applies, the start line, and the place of the
// selected search match from those views before set runs.
//
// When the new views hold a search match, selectPlace selects one. A held
// search match then scrolls to the selected match, and a held Reveal
// reveals its Hit again. Either scroll writes the held place, as scrollTo
// does. In every other case, rebuildPresentation puts the start line at
// the top of the new views and keeps the horizontal offset.
//
// A change that restores the start line holds the kind of the place that
// applied, or heldTop when none applied. It holds the line that
// anchorRevisionLine returns, and the index that [Model.TopLine] returns
// after ensureRows clamps the offsets to the new views. A change without a
// start line holds the place that applied without a line. Without either,
// it leaves the next call to ensureRows to clamp the offsets.
//
// A Reveal that waits for room does not leave a held place that applies.
// The change thus restores the start line and does not scroll. It then
// keeps the Reveal waiting, and the Reveal finds its Hit in the views on
// display when it runs. The new views can give the content area room, such
// as the full width after a side-by-side diff. The change then calls
// ensureRows, which runs the Reveal.
func (m *Model) rebuildPresentation(set func()) {
	held := m.appliedPlace()
	start, ok := m.startLine(held)
	place := m.selectedPlace(start, ok)
	x := m.xOffset

	reveal := m.pending
	if reveal != nil && reveal.match {
		reveal = nil
	}

	set()
	m.resetViews()

	if len(m.searchMatches) > 0 {
		m.selectPlace(place)
	}

	switch {
	case held.kind == heldMatch && len(m.searchMatches) > 0:
		m.scrollToCurrentMatch()

		return

	case held.kind == heldReveal && m.Reveal(held.hit):
		return
	}

	m.xOffset = x

	switch {
	case ok:
		held.line, held.hasLine = m.anchorRevisionLine(start), true
		if held.kind == heldNone {
			held.kind = heldTop
		}

	case held.kind != heldNone:
		held.line, held.hasLine = 0, false
	}

	if held.kind != heldNone {
		held.top = m.TopLine()
		m.held = held
	}

	// The Reveal writes the held place when it runs, so it starts waiting
	// again after the change holds the start line.
	if reveal != nil {
		m.pending = reveal
		m.ensureRows()
	}
}

// appliedPlace returns the held place that applies to the views on
// display, or the zero heldPlace when none applies. A place applies while
// [Model.TopLine] returns the index that it holds. A place of the kind
// heldTop also needs the views to map its line, as revisionRow does.
//
// A search scroll that waits for room counts as a held search match that
// applies. The change thus scrolls to the match that it selects, and that
// scroll waits again. A Reveal that waits is the last scroll that the
// caller asked for, so no held place applies. The caller keeps the Reveal
// waiting.
func (m *Model) appliedPlace() heldPlace {
	h := m.held

	// The scroll or the change that held the place measured the rows
	// already, so the check of the place can measure them. A view without
	// a held place leaves the measure to topRevisionLine.
	applies := h.kind != heldNone && m.TopLine() == h.top
	if applies && h.kind == heldTop {
		_, applies = m.revisionRow(h.line)
	}

	if !applies {
		h = heldPlace{}
	}

	switch {
	case m.pending == nil:
	case m.pending.match:
		h.kind = heldMatch
	default:
		h = heldPlace{}
	}

	return h
}

// matchPlace is the selected search match of the views on display, as a
// presentation change reads it for selectPlace.
type matchPlace struct {
	// The Hit of the match, as [Model.SearchMatch] reports it, when hasHit
	// is set.
	hit Hit
	// The place in the current revision that the new views select the
	// first match at or after, when ok is set.
	pos    position.Position
	hasHit bool
	ok     bool
}

// selectedPlace returns the selected search match of the views on display.
// The place of the match is its place in the current revision, as
// currentPlace returns it. When the views do not have a selected match,
// the place is column 0 of line start, the line that the change starts
// from. It has a place only when startOK is set.
func (m *Model) selectedPlace(start int, startOK bool) matchPlace {
	i := m.searchIndex
	if i < 0 || i >= len(m.searchMatches) {
		return matchPlace{pos: position.New(start, 0), ok: startOK}
	}

	var p matchPlace

	if match, ok := m.SearchMatch(i); ok {
		p.hit, p.hasHit = match.Hit, true
	}

	match := m.searchMatches[i]
	p.pos, p.ok = m.currentPlace(m.baseRight != nil && !match.inLeft, match.rng.Start)

	return p
}

// currentPlace returns the place in the current revision of pos, and true.
// The position pos lies in the content of the left pane, or of the right
// one when right is true. A row that shows a line of the current revision
// in that pane gives the line and the column of pos. Rows of the unified
// diff and of the right pane show a line of the current revision unless
// they show a deleted line or a placeholder. Rows of the left pane show
// one when the line is unchanged, as equalLine reports. Any other row
// gives the start of the line that nextRevisionLine returns for it. When
// no such line follows, currentPlace reports false.
func (m *Model) currentPlace(right bool, pos position.Position) (position.Position, bool) {
	if !m.ShowingDiff() {
		return pos, true
	}

	var (
		origin diff.Origin
		ok     bool
	)

	result := m.getDiffResult()

	switch {
	case !m.sideBySide():
		origin, ok = result.UnifiedOrigin(pos.Line)
		ok = ok && origin.Side == diff.After

	case right || m.equalLine(pos.Line):
		origin, ok = result.PaneOrigin(diff.After, pos.Line)
	}

	if ok {
		return position.New(origin.Index, pos.Col), true
	}

	l, ok := m.nextRevisionLine(pos.Line)

	return position.New(l, 0), ok
}

// selectPlace selects the search match of the views on display that p
// names. That is the match with the Hit of p, or else the first match that
// starts at or after the place of p. The place maps to a row of the views
// as revisionRow maps a line. Without either match, selectPlace keeps the
// first match selected.
func (m *Model) selectPlace(p matchPlace) {
	if p.hasHit {
		for i := range m.searchMatches {
			if match, ok := m.SearchMatch(i); ok && match.Hit == p.hit {
				m.searchIndex = i

				return
			}
		}
	}

	if !p.ok {
		return
	}

	row, ok := m.revisionRow(p.pos.Line)
	if !ok {
		return
	}

	// The matches come in document order, and a side-by-side diff aligns
	// the rows of its panes.
	target := position.New(row, p.pos.Col)

	for i, match := range m.searchMatches {
		if match.rng.Start.Compare(target) >= 0 {
			m.searchIndex = i

			return
		}
	}
}

// startLine returns the line of the current revision that a presentation
// change puts at the top of the new views, and true. It returns the line
// of h, the held place that applies, when h has a line and the views on
// display map it, as revisionRow does. A presentation change writes that
// line. In every other case startLine reads the line at the top row, as
// topRevisionLine does.
func (m *Model) startLine(h heldPlace) (int, bool) {
	if h.hasLine {
		if _, ok := m.revisionRow(h.line); ok {
			return h.line, true
		}
	}

	return m.topRevisionLine()
}

// topRevisionLine returns the line of the current revision that a
// presentation change keeps at the top, and true. That is the line that
// revisionLine maps the top row of the views on display to. A top row in
// the bottom frame stands for the last line of the view, as
// [Model.TopLine] picks it. It reports false when the view stands at its
// first row or does not hold any lines. It also reports false when the top
// row lies in the top frame of the container.
func (m *Model) topRevisionLine() (int, bool) {
	// Parents set the modes before the first render, so a view at its
	// first row reports false without measuring any rows.
	if m.yOffset == 0 && !m.anchored {
		return 0, false
	}

	first, _ := m.rowWindow()
	if len(m.rows.left) == 0 || m.yOffset < max(1, m.rows.sums[0]) {
		return 0, false
	}

	return m.revisionLine(m.rows.indices[first])
}

// revisionLine returns the line of the current revision that row i of the
// content on display shows, and true. Without a diff, row i shows line i.
//
// A row of a diff can show only a line of the revision that the diff
// compares with. Such a row gives the first line of the current revision
// on a later row of the diff instead. When no later row shows one, it
// gives the last one on an earlier row. The rows of the diff are the rows
// of [diff.Result.Unified], or of the panes in side-by-side mode, whether
// or not a hunk holds them. It reports false when no row of the diff shows
// a line of the current revision.
func (m *Model) revisionLine(i int) (int, bool) {
	if !m.ShowingDiff() {
		return i, true
	}

	if l, ok := m.nextRevisionLine(i); ok {
		return l, true
	}

	for row := i - 1; row >= 0; row-- {
		if l, ok, _ := m.rowRevisionLine(row); ok {
			return l, true
		}
	}

	return 0, false
}

// nextRevisionLine returns the first line of the current revision on row i
// of the diff on display or on a later row, and true. It reports false
// when no such row shows one. The rows of the diff are the rows of
// [diff.Result.Unified], or of the panes in side-by-side mode, whether or
// not a hunk holds them. The caller checks [Model.ShowingDiff] first.
func (m *Model) nextRevisionLine(i int) (int, bool) {
	for row := i; ; row++ {
		l, ok, held := m.rowRevisionLine(row)
		if !held {
			return 0, false
		}

		if ok {
			return l, true
		}
	}
}

// rowRevisionLine returns three results for a row of the diff on display.
// They are the line of the current revision that the row shows, whether
// the row shows one, and whether the diff has the row. In side-by-side
// mode the row shows the line of the right pane. The caller checks
// [Model.ShowingDiff] first.
func (m *Model) rowRevisionLine(row int) (int, bool, bool) {
	result := m.getDiffResult()

	if !m.sideBySide() {
		o, ok := result.UnifiedOrigin(row)

		return o.Index, ok && o.Side == diff.After, ok
	}

	if o, ok := result.PaneOrigin(diff.After, row); ok {
		return o.Index, true, true
	}

	// The right pane shows a placeholder beside a line that only the left
	// one shows.
	_, ok := result.PaneOrigin(diff.Before, row)

	return 0, false, ok
}

// revisionRow returns the row of the content on display that shows line l
// of the current revision, and true. Without a diff, line l sits on row l.
// The hunks of a diff hold the row only when a hunk covers it. It reports
// false when the diff does not hold the line, or without a diff when the
// view does not hold it.
func (m *Model) revisionRow(l int) (int, bool) {
	if !m.ShowingDiff() {
		return l, m.baseLeft.Contains(l)
	}

	o := diff.Origin{Side: diff.After, Index: l}

	if m.sideBySide() {
		return m.getDiffResult().PaneRow(o)
	}

	return m.getDiffResult().UnifiedRow(o)
}

// anchorRevisionLine anchors the top of the views on display to line l of
// the current revision. It returns the line of the current revision that
// the anchor names. The next call to ensureRows measures the rows of the
// views and restores the anchor. The top row becomes the first row of the
// block of the line. That block holds the rows that the layout puts above
// the content of the line, such as a hunk header.
//
// When the hunks do not cover the line, the first line of the hunks after
// it takes the top. The last line of the last hunk takes the top when no
// hunk follows. The line that anchorRevisionLine returns is then the line
// of the current revision that revisionLine maps that line of the hunks
// to. A view without lines remains at its first row, and
// anchorRevisionLine returns l.
func (m *Model) anchorRevisionLine(l int) int {
	row, ok := m.revisionRow(l)
	if !ok {
		return l
	}

	// The anchor names a line by its rank among the lines that the view
	// holds. It names the first line at or after row, or the last line
	// when every line comes before row.
	k, at := -1, 0

	for i := range m.baseLeft.All() {
		k, at = k+1, i

		if i >= row {
			break
		}
	}

	if k < 0 {
		return l
	}

	m.anchorLine = k
	m.anchorRow = 0
	m.anchored = true

	if shown, ok := m.revisionLine(at); ok {
		return shown
	}

	return l
}

// reloadViews reads the views on display again after ReplaceRevision
// swapped one of their revisions. Unlike rebuildViews, it treats the swap
// as a layout change. It keeps the index of the top line as relayout does,
// and it keeps the horizontal offset and a deferred scroll. It keeps the
// index of the selected match when the new matches reach that index.
// Otherwise the search restarts at the first match.
func (m *Model) reloadViews() {
	// The old views set the rows that the offset counts, so anchorTop
	// reads the top line before they change.
	m.anchorTop()
	m.loadViews()

	m.rows = &rowCache{}
}

// loadViews builds the base views from the revision, diff mode, and view
// mode, and refreshes the search state for them. The caller decides where
// the view scrolls to and gives the Model an empty row count cache.
func (m *Model) loadViews() {
	m.baseLeft = nil
	m.baseRight = nil
	m.searcherStale = true

	switch {
	case m.sideBySide():
		result := m.getDiffResult()
		m.baseLeft = m.carryMarks(result.Before())
		m.baseRight = m.carryMarks(result.After())

	case m.viewMode == ViewModeHunks && m.ShowingDiff():
		// Hunks is empty when the diff does not hold any changes, and the
		// view is then empty too. The diff picks the hunks from its
		// changes alone, so the view leaves out a marked line outside
		// every hunk.
		m.baseLeft = m.carryMarks(m.getDiffResult().Hunks(m.hunkContext))

	default:
		m.baseLeft = m.getDisplayLines()
	}

	m.refreshSearch()
}

// refreshSearch recomputes the search matches of the current base views
// and the lines that each match covers, without rebuilding the views. A
// zero Model does not have a searcher until [Model.SetSearcher] sets one,
// so refreshSearch does not find a match for any term there.
//
// The caller updates the row counts for the new highlights. They change
// only on the lines of the old and the new matches, so a caller that
// changes the term measures only those lines again.
func (m *Model) refreshSearch() {
	switch {
	case m.baseLeft == nil, m.searcher == nil, m.searchTerm == "":
		m.clearMatches()

	case m.sideBySide():
		m.updateSideBySideSearchState()

	default:
		m.updateSearchState()
	}

	// Every caller but reloadViews resets searchIndex before a new term,
	// new content, or a new searcher, so the search restarts at the first
	// match. SetSearchTerm returns before this point for the term already
	// set, which keeps its match.
	switch {
	case len(m.searchMatches) == 0:
		m.searchIndex = -1
	case m.searchIndex >= len(m.searchMatches), m.searchIndex < 0:
		m.searchIndex = 0
	}

	m.leftLines = matchLines(m.baseLeft, m.leftMatches)
	m.rightLines = matchLines(m.baseRight, m.rightMatches)
}

// matchRanges returns the range of each search match.
func (m *Model) matchRanges() []position.Range {
	ranges := make([]position.Range, 0, len(m.searchMatches))
	for _, match := range m.searchMatches {
		ranges = append(ranges, match.rng)
	}

	return ranges
}

// clearMatches drops the matches of both panes and the selected match.
func (m *Model) clearMatches() {
	m.searchMatches = nil
	m.leftMatches = nil
	m.rightMatches = nil
	m.searchIndex = -1
}

// matchLines returns the indexes in matches of the matches that cover each
// line of the content of view, keyed by the index of the line, in
// ascending order. A match covers each line from its start line through
// [position.Range.LastLine], which are the lines that its highlight marks.
// A match that ends at column 0 of a later line therefore does not cover
// that line.
func matchLines(view *line.View, matches position.Ranges) map[int][]int {
	// The last line that the view holds bounds the walk, because a line
	// past it never renders. An Index of another package might report a
	// range past the content.
	last := -1
	for i := range view.All() {
		last = i
	}

	lines := make(map[int][]int, len(matches))

	for k, r := range matches {
		for l := max(0, r.Start.Line); l <= min(r.LastLine(), last); l++ {
			lines[l] = append(lines[l], k)
		}
	}

	return lines
}

// highlightedWithin returns a slice of the base view of the left pane, or
// of the right one when right is true. The slice holds the lines within
// spans with the search highlights of the matches that cover them. Without
// spans, the slice is empty. The base view does not keep highlights. A
// move of the selection therefore costs the lines that a caller lays out
// or renders, not every match of the document.
func (m *Model) highlightedWithin(right bool, spans ...position.Span) *line.View {
	base := m.baseLeft
	if right {
		base = m.baseRight
	}

	return m.highlight(right, base.Slice(spans...))
}

// highlight blends into view the search highlights of the matches that
// cover the lines that it holds, and returns view. View must be a clone or
// a slice of the base view of the left pane, or of the right one when
// right is true. The base view does not keep highlights.
//
// It blends the matches in the order of the match list, so each line gets
// its overlays in the same order however the caller slices the view.
func (m *Model) highlight(right bool, view *line.View) *line.View {
	matches, lines := m.leftMatches, m.leftLines
	if right {
		matches, lines = m.rightMatches, m.rightLines
	}

	// A match that runs across a line break covers several lines of the
	// slice, so its index repeats.
	var hits []int

	for i := range view.All() {
		hits = append(hits, lines[i]...)
	}

	slices.Sort(hits)

	selected := m.selectedMatch(right)

	for _, k := range slices.Compact(hits) {
		if selected(k) {
			view.BlendOverlay(kind.GenericHighlight, matches[k])
		} else {
			view.BlendOverlay(kind.GenericHighlightDim, matches[k])
		}
	}

	return view
}

// selectedMatch returns a function that reports whether the left pane, or
// the right one when right is true, shows its k-th match as the selected
// match. In side-by-side mode a match on an equal line shows as selected
// in both panes, because the search counts it once.
func (m *Model) selectedMatch(right bool) func(k int) bool {
	if m.searchIndex < 0 || m.searchIndex >= len(m.searchMatches) {
		return func(int) bool { return false }
	}

	if !m.sideBySide() {
		index := m.searchIndex

		return func(k int) bool { return k == index }
	}

	selected := m.searchMatches[m.searchIndex]
	pos := selected.rng.Start

	show := m.equalLine(pos.Line) || selected.inLeft != right

	matches := m.leftMatches
	if right {
		matches = m.rightMatches
	}

	return func(k int) bool { return show && matches[k].Start == pos }
}

// equalLine reports whether both side-by-side panes hold line l
// unchanged. The padding that a diff puts opposite an inserted or
// deleted line is empty and carries the default flag too. One pane
// alone therefore cannot distinguish the padding from an unchanged
// line.
func (m *Model) equalLine(l int) bool {
	return m.baseLeft.Contains(l) && m.baseRight.Contains(l) &&
		m.baseLeft.Flag(l) == line.FlagDefault && m.baseRight.Flag(l) == line.FlagDefault
}

// searchMatch pairs a match range with its source.
type searchMatch struct {
	rng    position.Range
	inLeft bool
}

// updateSideBySideSearchState gathers the matches of a non-empty search
// term in side-by-side mode. It needs a searcher, and it leaves the match
// index to refreshSearch.
//
// It combines the matches from both panes and deduplicates them. A match
// on an equal line counts once, but each match on a deleted or inserted
// line counts on its own.
func (m *Model) updateSideBySideSearchState() {
	// Load both panes once per change of content or of searcher, as the
	// unified path does. Typing a term then does not rebuild the indexes
	// on every keystroke. A nil Index counts as loaded.
	if m.searcherStale {
		m.index = m.searcher.Load(m.baseLeft)
		m.indexRight = m.searcher.Load(m.baseRight)

		m.searcherStale = false
	}

	// Search both panes and cache the results for overlay application.
	m.leftMatches = heldMatches(m.baseLeft, find(m.index, m.searchTerm))
	m.rightMatches = heldMatches(m.baseRight, find(m.indexRight, m.searchTerm))

	// Build the combined match list. For equal lines, a match appears in
	// both panes at the same position, so the combined list keeps one
	// match for each start position. For a deleted or inserted line, the
	// match appears in only one pane.
	//
	// Track equal-line match positions from the left pane for
	// deduplication.
	equalLinePositions := make(map[position.Position]bool)

	combined := make([]searchMatch, 0, len(m.leftMatches)+len(m.rightMatches))

	for _, match := range m.leftMatches {
		combined = append(combined, searchMatch{rng: match, inLeft: true})

		// Track equal-line matches for deduplication.
		if m.equalLine(match.Start.Line) {
			equalLinePositions[match.Start] = true
		}
	}

	// Add matches from the right pane and skip duplicates on equal lines.
	for _, match := range m.rightMatches {
		if equalLinePositions[match.Start] {
			continue
		}

		combined = append(combined, searchMatch{rng: match, inLeft: false})
	}

	// Sort by position for consistent navigation order. A deleted line and
	// the inserted line that replaced it share a position, and the left
	// pane's match comes first there.
	slices.SortFunc(combined, func(a, b searchMatch) int {
		if c := a.rng.Start.Compare(b.rng.Start); c != 0 {
			return c
		}

		switch {
		case a.inLeft && !b.inLeft:
			return -1
		case !a.inLeft && b.inLeft:
			return 1
		default:
			return 0
		}
	})

	m.searchMatches = combined
}

// updateSearchState gathers the matches of a non-empty search term in the
// unified view, which shows every match in the left base view. It needs a
// searcher, and it leaves the match index to refreshSearch.
//
// It reloads the searcher only when the content or the searcher changed
// since the last load. So typing a search term does not rebuild the index
// on every keystroke. A nil Index counts as loaded.
func (m *Model) updateSearchState() {
	if m.searcherStale {
		m.index = m.searcher.Load(m.baseLeft)

		m.searcherStale = false
	}

	// The unified view shows every match on the left, and its matches do
	// not use inLeft. An Index can return matches in any order, so sort
	// them into document order as the side-by-side path does.
	m.leftMatches = heldMatches(m.baseLeft, find(m.index, m.searchTerm))
	slices.SortStableFunc(m.leftMatches, func(a, b position.Range) int {
		return a.Start.Compare(b.Start)
	})

	m.rightMatches = nil
	m.searchMatches = make([]searchMatch, 0, len(m.leftMatches))

	for _, rng := range m.leftMatches {
		m.searchMatches = append(m.searchMatches, searchMatch{rng: rng})
	}
}

// find returns the matches of search in idx. A [Searcher] can return a nil
// idx or one holding a nil pointer, and find returns nil for either.
func find(idx Index, search string) position.Ranges {
	if isNil(idx) {
		return nil
	}

	return idx.Find(search)
}

// heldMatches returns the matches that start on a line that view holds.
// A [Searcher] loads only those lines. An Index of another package
// might still report a range on a line that the view skips, such as one
// between two hunks or outside the document of a [niceyaml.Node.View].
func heldMatches(view *line.View, matches position.Ranges) position.Ranges {
	held := make(position.Ranges, 0, len(matches))

	for _, match := range matches {
		if view.Contains(match.Start.Line) {
			held = append(held, match)
		}
	}

	return held
}

// currentRevision returns the revision on display, or nil without
// revisions.
func (m *Model) currentRevision() Revision {
	return m.revision(m.revIndex)
}

// revision returns the revision at index, or nil when index is outside the
// history.
func (m *Model) revision(index int) Revision {
	if index < 0 || index >= len(m.revisions) {
		return nil
	}

	return m.revisions[index]
}

// getDisplayLines returns the base view to display for the current
// revision and [DiffMode]. With a diff, that is a new unified diff with
// the marks of its revisions. Without one, it is a copy of the view that
// the revision returns. The copy holds the marks that the view carried
// when the content changed, so the display does not show marks that the
// caller adds later. It returns nil without a revision.
func (m *Model) getDisplayLines() *line.View {
	if m.ShowingDiff() {
		return m.carryMarks(m.getDiffResult().Unified())
	}

	if rev := m.currentRevision(); rev != nil {
		return rev.View().Clone()
	}

	return nil
}

// getDiffResult returns the [diff.Result] between the base revision for
// the current [DiffMode] and the current revision. It caches the result by
// the pair of revision indexes. It computes the diff again when the pair
// changes, or when a change of the history or [Model.SetDiffer] drops the
// cache.
//
// Callers must check [Model.ShowingDiff] first. Without a diff, the Model
// does not have a base revision.
func (m *Model) getDiffResult() *diff.Result {
	base := m.DiffBaseIndex()
	pair := [2]int{base, m.revIndex}
	if m.diffResult == nil || m.diffKey != pair {
		// A diff compares the lines that each view holds, as the other
		// view modes render them, rather than every line of the content
		// that the view selects from. The copies keep the marks that the
		// views carry now, so every view of the cached diff shows the same
		// marks.
		m.diffViews = [2]*line.View{m.revision(base).View().Clone(), m.currentRevision().View().Clone()}
		result, err := m.computeDiff(m.diffViews[diff.Before], m.diffViews[diff.After])
		if err != nil {
			// The default algorithm returns only the error of its context,
			// and a background context never ends. WithDiffer documents
			// the panic for the error of another algorithm.
			panic("yamlviewport: diff: " + err.Error())
		}

		m.diffResult = result
		m.diffKey = pair
	}

	return m.diffResult
}

// computeDiff compares before with after using the differ that
// [WithDiffer] or [Model.SetDiffer] set, or with [diff.Diff] when neither
// set one.
func (m *Model) computeDiff(before, after *line.View) (*diff.Result, error) {
	if m.differ == nil {
		return diff.Diff(context.Background(), before, after) //nolint:wrapcheck // Passed to panic as it is.
	}

	return m.differ.Diff(context.Background(), before, after) //nolint:wrapcheck // Passed to panic as it is.
}

// carryMarks copies the marks of the two revisions of the diff on display
// onto view with [diff.Result.Carry], and returns view.
func (m *Model) carryMarks(view *line.View) *line.View {
	m.getDiffResult().Carry(view, m.diffViews[diff.Before], m.diffViews[diff.After])

	return view
}

// sideBySide reports whether the viewport shows a side-by-side diff, the
// only view that splits the content area into two panes.
func (m *Model) sideBySide() bool {
	return m.viewMode == ViewModeSideBySide && m.ShowingDiff()
}

// paneWidth returns the width that lines wrap to: the content width, or
// for a side-by-side diff the width of one pane.
func (m *Model) paneWidth() int {
	if m.sideBySide() {
		return max(0, (m.maxWidth()-ansi.StringWidth(sideBySideSeparator))/2)
	}

	return m.maxWidth()
}

// rowCache holds the layout of a view. It holds the row count and width
// that the printer reports for each line of each pane, and the prefix sums
// that place every line.
//
// The Models that share a cache can fill it from separate goroutines, so
// fillRows and filled hold the lock while they write or test the counts. A
// filled cache never changes, so a read after either call does not need
// the lock.
type rowCache struct {
	// Row counts of each line that the view renders, in content order, for
	// the left and right panes. The right counts are nil outside
	// side-by-side diffs.
	left, right []int
	// Widths in cells of the widest row of each line that the view
	// renders, in the order of the row counts, for the left and right
	// panes. The right widths are nil outside side-by-side diffs.
	leftWidths, rightWidths []int
	// Rows above the first content row of each line that the view renders,
	// in the order of the row counts, for the left and right panes. The
	// rows of the annotations above a line are such rows. The right counts
	// are nil outside side-by-side diffs.
	leftAbove, rightAbove []int
	// The index in the content of the k-th rendered line, ascending.
	indices []int
	// Prefix sums of the rows of each line after the top frame. In
	// side-by-side mode a line takes the larger block of rows above its
	// first content row and the larger rest of the two panes, as
	// printer.Printer.PrintSideBySide aligns them. The entry sums[k] is
	// the first row of the k-th rendered line, and the last entry is the
	// first row of the bottom frame. The slice is nil until fillRows fills
	// the cache.
	sums []int
	// Width in cells of the widest row of either pane.
	width int
	// Largest line number of either pane, which sizes the gutter.
	maxNumber int
	// Rows of the printer's container frame above the first line and below
	// the last. A view without lines does not have frame rows.
	top, bottom int
	// Guards the fill of an empty cache.
	mu sync.Mutex
}

// total returns the number of rows in a filled cache.
func (c *rowCache) total() int {
	return c.sums[len(c.sums)-1] + c.bottom
}

// filled reports whether the cache holds the counts of a view.
func (c *rowCache) filled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.sums != nil
}

// clone returns a copy of a filled cache with row counts and widths of its
// own. A change to the copy therefore leaves every Model that shares c as
// it was. It copies each field rather than the whole struct, so the copy
// starts with a lock of its own.
func (c *rowCache) clone() *rowCache {
	return &rowCache{
		left:        slices.Clone(c.left),
		right:       slices.Clone(c.right),
		leftWidths:  slices.Clone(c.leftWidths),
		rightWidths: slices.Clone(c.rightWidths),
		leftAbove:   slices.Clone(c.leftAbove),
		rightAbove:  slices.Clone(c.rightAbove),
		indices:     c.indices,
		sums:        c.sums,
		width:       c.width,
		maxNumber:   c.maxNumber,
		top:         c.top,
		bottom:      c.bottom,
	}
}

// sum computes the prefix sums and the widest row from the row counts and
// widths of the lines.
func (c *rowCache) sum() {
	sums := make([]int, len(c.left)+1)
	sums[0] = c.top
	c.width = 0

	for k, rows := range c.left {
		c.width = max(c.width, c.leftWidths[k])

		if c.right != nil {
			above := max(c.leftAbove[k], c.rightAbove[k])
			rows = above + max(rows-c.leftAbove[k], c.right[k]-c.rightAbove[k])
			c.width = max(c.width, c.rightWidths[k])
		}

		sums[k+1] = sums[k] + rows
	}

	c.sums = sums
}

// padTop returns the blank rows that the left pane, or the right one when
// right is true, shows above the rows of the k-th rendered line. The pane
// with fewer rows above the first content row of the line gets the
// difference. So the first content rows of the two panes sit on one row.
// Outside side-by-side diffs it returns 0.
func (c *rowCache) padTop(k int, right bool) int {
	if c.right == nil {
		return 0
	}

	above := max(c.leftAbove[k], c.rightAbove[k])
	if right {
		return above - c.rightAbove[k]
	}

	return above - c.leftAbove[k]
}

// measure copies the counts of each line of view from layout, the layout
// of view. It writes the row count of the line to rows and its width to
// widths. It writes the number of rows above its first content row to
// above. The slices hold an entry for each rendered line of the cache.
func (c *rowCache) measure(layout printer.Layout, view *line.View, rows, widths, above []int) {
	for i := range view.All() {
		if k, ok := slices.BinarySearch(c.indices, i); ok {
			rows[k] = layout.LineRows(i)
			widths[k] = layout.LineWidth(i)
			above[k] = layout.LineLead(i)
		}
	}
}

// differs reports whether layout, the layout of view, gives any line of
// view another row count, width, or count of rows above its first content
// row. It compares them with the entries in rows, widths, and above. The
// slices hold an entry for each rendered line of the cache.
func (c *rowCache) differs(layout printer.Layout, view *line.View, rows, widths, above []int) bool {
	for i := range view.All() {
		k, ok := slices.BinarySearch(c.indices, i)
		if !ok {
			continue
		}

		if rows[k] != layout.LineRows(i) || widths[k] != layout.LineWidth(i) || above[k] != layout.LineLead(i) {
			return true
		}
	}

	return false
}

// ensureRows fills the row count cache when it is empty and scrolls back
// to the row that anchorTop or a presentation change recorded. It clamps
// both scroll offsets to the cache's bounds. When the content area has
// room for a row, it then runs the scroll that scrollTo deferred, which
// replaces the restored row. It checks on every call, because a copy of
// the Model can fill a shared cache without restoring or clamping this
// Model's offsets.
func (m *Model) ensureRows() {
	m.fillRows()

	if m.anchored {
		m.anchored = false

		// The anchored row keeps its place in the line or frame, up to the
		// new last row of that line or frame. When the new layout does not
		// have the frame, the row moves to the edge of the lines beside
		// it.
		if n := len(m.rows.left); n > 0 {
			switch k := m.anchorLine; {
			case k < 0:
				m.yOffset = min(m.anchorRow, max(0, m.rows.sums[0]-1))
			case k >= n:
				m.yOffset = m.rows.sums[n] + min(m.anchorRow, max(0, m.rows.bottom-1))
			default:
				m.yOffset = m.rows.sums[k] + min(m.anchorRow, max(0, m.lineRows(k)-1))
			}
		}
	}

	m.yOffset = clamp(m.yOffset, 0, m.rowOffsetLimit())
	m.xOffset = clamp(m.xOffset, 0, m.maxXOffset())

	// The anchor keeps the top line of an earlier layout. A deferred
	// scroll waited for the first layout with room, so it wins. Clearing
	// it first keeps the ensureRows calls inside scrollTo from running it
	// again.
	if p := m.pending; p != nil && m.canRender() {
		m.pending = nil

		if p.match {
			m.scrollToCurrentMatch()
		} else {
			m.Reveal(p.hit)
		}
	}
}

// fillRows computes the row counts of the view into the cache when it is
// empty. A Model without a printer, such as a zero Model, does not have
// rows.
//
// Copies of the Model that share the cache can fill it at the same time,
// so fillRows holds the lock of the cache. It leaves a filled cache as it
// is. A layout change gives a Model a cache of its own, so every Model
// that shares a cache has the same layout. The first fill therefore holds
// the counts of them all.
func (m *Model) fillRows() {
	if m.rows == nil {
		m.rows = &rowCache{}
	}

	c := m.rows

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sums != nil {
		return
	}

	c.left, c.right = nil, nil
	c.leftWidths, c.rightWidths = nil, nil
	c.leftAbove, c.rightAbove = nil, nil
	c.top, c.bottom = 0, 0
	c.maxNumber = 0

	if m.baseLeft != nil && m.printer != nil {
		c.maxNumber = m.printer.MaxNumber(m.baseLeft)
		if m.sideBySide() {
			c.maxNumber = max(c.maxNumber, m.printer.MaxNumber(m.baseRight))
		}

		p := m.renderPrinter(m.paneWidth())

		left := m.highlight(false, m.baseLeft.Clone())
		c.indices, c.left, c.leftWidths, c.leftAbove = layoutRows(p.Layout(left), left)

		if m.sideBySide() {
			right := m.highlight(true, m.baseRight.Clone())
			_, c.right, c.rightWidths, c.rightAbove = layoutRows(p.Layout(right), right)
		}

		// A layout counts the rows before the container style applies.
		// Print adds the container's frame above and below the lines
		// that it renders.
		if len(c.left) > 0 {
			frame := p.ContainerStyle()
			c.top = frame.GetMarginTop() + frame.GetBorderTopSize() + frame.GetPaddingTop()
			c.bottom = frame.GetPaddingBottom() + frame.GetBorderBottomSize() + frame.GetMarginBottom()
		}
	}

	c.sum()
}

// lineRows returns the number of rows that the k-th rendered line takes.
// In side-by-side mode, the count is the larger block of rows above the
// first content row in either pane, plus the larger number of rows from
// that row on.
func (m *Model) lineRows(k int) int {
	return m.rows.sums[k+1] - m.rows.sums[k]
}

// rowWindow returns the rendered lines [first, last) that own the rows of
// the visible window. The window starts at the vertical offset and is one
// content height tall.
//
// The range holds at least one line whenever the view has lines. A frame
// row does not belong to any line. A window that lies entirely inside the
// top or the bottom frame therefore still needs a line to render the frame
// around.
func (m *Model) rowWindow() (int, int) {
	m.ensureRows()

	n := len(m.rows.sums) - 1
	if n == 0 {
		return 0, 0
	}

	top := m.yOffset
	bottom := top + m.maxHeight()

	// The last line starting at or above the top row, and the first line
	// starting at or below the bottom row.
	first := clamp(sort.SearchInts(m.rows.sums, top+1)-1, 0, n-1)
	last := clamp(sort.SearchInts(m.rows.sums, bottom), first+1, n)

	return first, last
}

// window returns the span of content indices that selects the rendered
// lines [first, last) from the view. The view holds its lines in ascending
// order, so a slice of the view by the span renders only those lines.
func (m *Model) window(first, last int) position.Span {
	if first >= last {
		return position.Span{}
	}

	indices := m.rows.indices

	return position.NewSpan(indices[first], indices[last-1]+1)
}

// trimWindow drops the rows above and below the visible window from rows,
// which hold the rendered lines starting at the first line of the window.
// For the first line of the view, rows start with the top frame.
func (m *Model) trimWindow(rows []string, first int) []string {
	start := m.rows.sums[first]
	if first == 0 {
		start = 0
	}

	skip := min(m.yOffset-start, len(rows))
	rows = rows[skip:]

	return rows[:min(len(rows), m.maxHeight())]
}

// trimFrame drops from rows the container frame rows that Print adds
// around the lines [first, last). It keeps the top frame above the first
// line of the view and the bottom frame below its last line.
func (m *Model) trimFrame(rows []string, first, last int) []string {
	if first > 0 {
		rows = rows[min(m.rows.top, len(rows)):]
	}

	if last < len(m.rows.left) {
		rows = rows[:max(0, len(rows)-m.rows.bottom)]
	}

	return rows
}

// AtTop reports whether the viewport is scrolled to the top.
func (m *Model) AtTop() bool {
	return !m.hasContent() || m.YOffset() <= 0
}

// AtBottom reports whether the viewport is scrolled to or past the bottom.
func (m *Model) AtBottom() bool {
	return !m.hasContent() || m.YOffset() >= m.maxYOffset()
}

// ScrollPercent returns the vertical scroll position as a float between 0
// and 1, inclusive. It is 1 at the bottom, where [Model.AtBottom] reports
// true.
func (m *Model) ScrollPercent() float64 {
	if m.baseLeft == nil {
		return 1.0
	}

	return scrollPercent(m.YOffset(), m.maxYOffset())
}

// HorizontalScrollPercent returns the horizontal scroll position as a
// float between 0 and 1, inclusive. It is 1 when every row fits the
// content width. Wrapped rows fit unless an annotation column past the end
// of its line lies past the wrap width, or a style transform widens a row.
func (m *Model) HorizontalScrollPercent() float64 {
	if m.baseLeft == nil || m.printer == nil {
		return 1.0
	}

	return scrollPercent(m.XOffset(), m.maxXOffset())
}

// scrollPercent returns offset as a fraction of limit, the largest offset
// that the view can reach, clamped between 0 and 1, inclusive. It is 1
// when limit is 0 or less.
func scrollPercent(offset, limit int) float64 {
	if limit <= 0 {
		return 1.0
	}

	return clamp(float64(offset)/float64(limit), 0, 1)
}

// maxYOffset returns the maximum Y offset, in rows.
func (m *Model) maxYOffset() int {
	m.ensureRows()

	return m.rowOffsetLimit()
}

// rowOffsetLimit returns the last row that the view can start at, from a
// filled cache. That row brings the last row of the view to the bottom of
// the content area. The content area has a height of 0 when the height is
// 0 or the container frame is as tall as the height. For such an area,
// that row lies one row past the end of the view, so rowOffsetLimit
// returns the last row of the view instead.
func (m *Model) rowOffsetLimit() int {
	total := m.rows.total()

	return max(0, min(total-m.maxHeight(), total-1))
}

// lineCount returns the number of lines that the view renders.
func (m *Model) lineCount() int {
	return m.baseLeft.Count()
}

// maxXOffset returns the maximum X offset, which brings the last column of
// the widest rendered row into view. It is 0 when every row fits the
// content width. Wrapped rows fit unless an annotation column past the end
// of its line lies past the wrap width, or a style transform widens a row.
func (m *Model) maxXOffset() int {
	if m.baseLeft == nil || m.printer == nil {
		return 0
	}

	return max(0, m.rowWidth()-m.scrollWidth())
}

// rowWidth returns the width in cells of the widest row that the
// printer renders for the view before the container frame applies,
// across both panes in side-by-side mode. It reads the line widths that
// the layouts report, so annotation rows and wide characters count
// toward the horizontal scroll bound.
func (m *Model) rowWidth() int {
	// Fill the cache without ensureRows, which clamps the horizontal
	// offset through this method.
	m.fillRows()

	return m.rows.width
}

// layoutRows returns four slices in content order, with one entry for
// each line that view holds:
//
//   - The index of the line in the content.
//   - The number of rows that the line takes in layout.
//   - The width of its widest row.
//   - The rows above its first content row.
func layoutRows(layout printer.Layout, view *line.View) ([]int, []int, []int, []int) {
	indices := make([]int, 0, view.Count())
	rows := make([]int, 0, view.Count())
	widths := make([]int, 0, view.Count())
	above := make([]int, 0, view.Count())

	for i := range view.All() {
		indices = append(indices, i)
		rows = append(rows, layout.LineRows(i))
		widths = append(widths, layout.LineWidth(i))
		above = append(above, layout.LineLead(i))
	}

	return indices, rows, widths, above
}

// scrollWidth returns the number of row columns that a pane shows at a
// time: the pane width minus the horizontal frame of the printer's
// container. The cutRow method keeps that frame in place.
func (m *Model) scrollWidth() int {
	return max(0, m.paneWidth()-m.printer.ContainerStyle().GetHorizontalFrameSize())
}

// maxWidth returns the content width accounting for frame size.
func (m *Model) maxWidth() int {
	return max(0, m.width-m.style.GetHorizontalFrameSize())
}

// maxHeight returns the content height accounting for frame size.
func (m *Model) maxHeight() int {
	return max(0, m.height-m.style.GetVerticalFrameSize())
}

// hasContent reports whether the view has lines to display.
func (m *Model) hasContent() bool {
	return m.lineCount() > 0
}

// hasRevision reports whether the history holds a revision.
func (m *Model) hasRevision() bool {
	return len(m.revisions) > 0
}

// canRender reports whether the content area has room for any rows. In
// side-by-side mode each pane needs a column beside the separator.
func (m *Model) canRender() bool {
	return m.maxHeight() > 0 && m.paneWidth() > 0
}

// visibleRows renders the rows of the visible window, trimmed to the
// content height and without the padding renderContent adds.
func (m *Model) visibleRows() []string {
	if !m.canRender() || !m.hasContent() {
		return nil
	}

	first, last := m.rowWindow()
	if first >= last {
		return nil
	}

	p := m.renderPrinter(m.maxWidth())
	rows := splitLines(p.Print(m.highlightedWithin(false, m.window(first, last))))
	rows = m.trimWindow(m.trimFrame(rows, first, last), first)

	// Rows might run past the content width, with wrap off or when the
	// printer renders a row wider than the wrap width (see
	// [printer.WithContainerWidth]). Cutting every row to the horizontal
	// window keeps the container frame in its columns.
	maxWidth := m.maxWidth()

	for i := range rows {
		rows[i] = m.cutRow(rows[i], m.rowOffset(m.yOffset+i), maxWidth)
	}

	return rows
}

// rowOffset returns the horizontal offset of the rendered row r. A row of
// the container frame above the first line or below the last does not hold
// content, so its offset is 0. A row of a line takes the horizontal scroll
// offset.
func (m *Model) rowOffset(r int) int {
	if r < m.rows.top || r >= m.rows.total()-m.rows.bottom {
		return 0
	}

	return m.xOffset
}

// cutRow fits a rendered row to width by cutting its content columns to
// the horizontal window that starts at offset. It keeps the columns of the
// printer's container frame on either side in place, so only the content
// between them scrolls. A wide character that an edge of the window cuts
// shows as spaces in its style.
func (m *Model) cutRow(row string, offset, width int) string {
	left, right := m.printerFrame()

	inner := ansi.StringWidth(row) - left - right
	if inner < 0 {
		return printer.Cut(row, 0, width)
	}

	visible := max(0, width-left-right)
	body := printer.Cut(row, left, left+inner)

	// The side-by-side view pads a pane to its own widest row. The offset
	// runs to the widest row of either pane, so the window can reach past
	// the content of this row. Filling the window keeps the right frame in
	// its column.
	content := m.printer.Pad(printer.Cut(body, offset, offset+visible), visible)

	return printer.Cut(row, 0, left) + content + printer.Cut(row, left+inner, left+inner+right)
}

// printerFrame returns the cells that the frame of the printer's container
// style takes on the left and on the right of every row.
func (m *Model) printerFrame() (int, int) {
	frame := m.printer.ContainerStyle()
	left := frame.GetMarginLeft() + frame.GetBorderLeftSize() + frame.GetPaddingLeft()

	return left, frame.GetHorizontalFrameSize() - left
}

// SetYOffset sets the vertical offset, in rows, clamped to the scrollable
// range. It drops a search or [Model.Reveal] scroll that waits for the
// content area to have room for a row, as the [Model] doc describes.
func (m *Model) SetYOffset(n int) {
	m.pending = nil
	m.yOffset = clamp(n, 0, m.maxYOffset())
}

// YOffset returns the vertical offset, the index of the rendered row at
// the top of the viewport.
func (m *Model) YOffset() int {
	m.ensureRows()

	return m.yOffset
}

// SetXOffset sets the X offset. Like [Model.SetYOffset], it drops a scroll
// that waits for the content area to have room for a row.
func (m *Model) SetXOffset(n int) {
	m.pending = nil
	m.xOffset = clamp(n, 0, m.maxXOffset())
}

// XOffset returns the current X offset.
func (m *Model) XOffset() int {
	m.ensureRows()

	return m.xOffset
}

// ScrollDown moves the view down by n rows. A negative n moves it up.
func (m *Model) ScrollDown(n int) {
	// Clamping the step to the rows on either side keeps y+n from
	// overflowing for a huge n.
	y := m.YOffset()
	m.SetYOffset(y + clamp(n, -y, m.maxYOffset()-y))
}

// ScrollUp moves the view up by n rows. A negative n moves it down.
func (m *Model) ScrollUp(n int) {
	y := m.YOffset()
	m.SetYOffset(y - clamp(n, y-m.maxYOffset(), y))
}

// PageDown moves the view down by one page.
func (m *Model) PageDown() {
	m.ScrollDown(m.maxHeight())
}

// PageUp moves the view up by one page.
func (m *Model) PageUp() {
	m.ScrollUp(m.maxHeight())
}

// HalfPageDown moves the view down by half a page, and by one row when
// half a page rounds down to 0 rows.
func (m *Model) HalfPageDown() {
	if h := m.maxHeight(); h > 0 {
		m.ScrollDown(max(1, h/2))
	}
}

// HalfPageUp moves the view up by half a page, and by one row when half a
// page rounds down to 0 rows.
func (m *Model) HalfPageUp() {
	if h := m.maxHeight(); h > 0 {
		m.ScrollUp(max(1, h/2))
	}
}

// ScrollLeft moves the viewport left by n columns.
func (m *Model) ScrollLeft(n int) {
	x := m.XOffset()
	m.SetXOffset(x - clamp(n, x-m.maxXOffset(), x))
}

// ScrollRight moves the viewport right by n columns.
func (m *Model) ScrollRight(n int) {
	x := m.XOffset()
	m.SetXOffset(x + clamp(n, -x, m.maxXOffset()-x))
}

// SetHorizontalStep sets the horizontal scroll step size.
func (m *Model) SetHorizontalStep(n int) {
	m.horizontalStep = max(0, n)
}

// GotoTop scrolls to the top.
func (m *Model) GotoTop() {
	m.SetYOffset(0)
}

// GotoBottom scrolls to the bottom.
func (m *Model) GotoBottom() {
	m.SetYOffset(m.maxYOffset())
}

// TotalLineCount returns the number of lines in the view. When
// [ViewModeHunks] shows a diff, it counts only the lines inside the hunks,
// not the whole diff.
func (m *Model) TotalLineCount() int {
	return m.lineCount()
}

// TopLine returns the index of the line that owns the top row of the view.
// It counts lines as [Model.TotalLineCount] does, not rows, so a line that
// wraps to several rows counts once. When the top row belongs to the frame
// of the container style, TopLine returns the nearest line. The nearest
// line is the first line for a row in the top frame, and the last line for
// a row in the bottom frame. It returns 0 for a view without lines.
func (m *Model) TopLine() int {
	first, _ := m.rowWindow()

	return first
}

// TopHit returns the [Hit] of the first column of the line that owns the
// top row of the view, and true. It names the line as [Model.TopLine]
// picks it, so a row in the frame of the container style gives the nearest
// line. [Model.Reveal] takes the Hit, so a parent that keeps it can scroll
// back to the line. [niceyaml.Node.PathAt] takes it too, so a status bar
// can show the path at the top of the screen.
//
// A diff names the revision of the line as [Model.HitAt] does. In
// [ViewModeSideBySide] the Hit names the line of the left pane, or the
// line of the right pane when the left one shows a placeholder beside it.
// TopHit reports false for a view without lines, such as that of a zero
// Model.
func (m *Model) TopHit() (Hit, bool) {
	if m.printer == nil || !m.hasContent() {
		return Hit{}, false
	}

	first, _ := m.rowWindow()
	pos := position.New(m.rows.indices[first], 0)

	if hit, ok := m.revisionHit(false, pos); ok {
		return hit, true
	}

	if m.baseRight == nil {
		return Hit{}, false
	}

	return m.revisionHit(true, pos)
}

// VisibleLineCount returns the number of lines with at least one row on
// screen. It returns 0 when the content area does not have room for a row,
// such as at a height of 0 or when the container frame fills the width.
// Otherwise it reports at least 1 whenever the view has lines, because a
// window that lies wholly inside the container frame still renders around
// a line.
func (m *Model) VisibleLineCount() int {
	if !m.canRender() || !m.hasContent() {
		return 0
	}

	first, last := m.rowWindow()

	return last - first
}

// TotalRowCount returns the number of rendered rows in the view. It counts
// the rows of every line, wrapped to the viewport width, plus their
// annotations and the frame of the printer's container style.
func (m *Model) TotalRowCount() int {
	m.ensureRows()

	return m.rows.total()
}

// VisibleRowCount returns the number of rendered rows on screen, without
// the padding that fills the rest of the viewport height.
func (m *Model) VisibleRowCount() int {
	if !m.canRender() {
		return 0
	}

	return clamp(m.TotalRowCount()-m.YOffset(), 0, m.maxHeight())
}

// HitAt returns the place in a revision that the cell at column x of row y
// of the viewport shows, and true. HitAt counts cells from the top left
// corner of what [Model.View] renders, including the frame of the
// container style. A parent that draws that corner at another cell of the
// screen subtracts that cell from the cell of a mouse message:
//
//	case tea.MouseClickMsg:
//		hit, ok := m.viewport.HitAt(msg.X-m.left, msg.Y-m.top)
//		if !ok {
//			break
//		}
//
//		if path, ok := m.docs[hit.Revision].PathAt(hit.Position); ok {
//			m.status = path.String()
//		}
//
// A diff shows lines of two revisions, so the [Hit] names the revision
// that holds the line under the cell. For a deleted line, and for every
// line of the left pane of [ViewModeSideBySide], that is the revision that
// the diff compares with, at [Model.DiffBaseIndex]. For any other line it
// is the current revision. The position is a place in the content of that
// revision, whatever the diff shows around the line.
//
// HitAt reports false for a cell that does not show content of a revision.
// Such a cell lies in the frame of either container style, in the gutter,
// in the separator between two panes, or on an annotation row such as a
// hunk header. The filler past the end of a row, beside a shorter pane,
// and below the last row does not show content either. A wide character
// that an edge of the window cuts shows as spaces in its style, and HitAt
// reports that character for each of them. It reports false for every cell
// of a zero Model.
//
// [line.View.Clip] returns a view that clips its lines. A revision with
// such a view shows part of each long line, with "..." for the columns
// that the clip leaves out. A cell of such a line gives the column of the
// line that it shows, and HitAt reports false for a cell of a "...".
func (m *Model) HitAt(x, y int) (Hit, bool) {
	if m.printer == nil || !m.canRender() || !m.hasContent() {
		return Hit{}, false
	}

	// The content area lies inside the frame of the viewport's container
	// style.
	x -= m.style.GetMarginLeft() + m.style.GetBorderLeftSize() + m.style.GetPaddingLeft()
	y -= m.style.GetMarginTop() + m.style.GetBorderTopSize() + m.style.GetPaddingTop()

	if x < 0 || x >= m.maxWidth() || y < 0 || y >= m.maxHeight() {
		return Hit{}, false
	}

	m.ensureRows()

	// No line owns a row of the printer's frame, above the first line or
	// below the last, or a row that fills the height below the view.
	row := m.yOffset + y
	if row < m.rows.top || row >= m.rows.total()-m.rows.bottom {
		return Hit{}, false
	}

	// The last line that starts at or above the row.
	k := sort.SearchInts(m.rows.sums, row+1) - 1
	row -= m.rows.sums[k]

	width, right := m.paneWidth(), false

	if m.sideBySide() {
		// The right pane ends at the edge of the content area, and the
		// separator fills the cells between the panes.
		switch second := m.maxWidth() - width; {
		case x >= second:
			x -= second
			right = true

		case x >= width:
			return Hit{}, false
		}
	}

	// A line that takes more rows in the other pane, above its first
	// content row or below it, leaves blank rows above or below its own
	// rows in this one.
	count := m.rows.left[k]
	if right {
		count = m.rows.right[k]
	}

	row -= m.rows.padTop(k, right)
	if row < 0 || row >= count {
		return Hit{}, false
	}

	pos, ok := m.paneHit(right, k, row, x, width)
	if !ok {
		return Hit{}, false
	}

	return m.revisionHit(right, pos)
}

// paneHit returns the position in the content of a pane that a cell of the
// pane shows, and true. The pane is the right one when right is true, and
// the left one otherwise. The cell counts from the left edge of the pane,
// which is width cells wide, on the given row of the k-th rendered line.
// It reports false for a cell that does not show content, as [Model.HitAt]
// lists them.
func (m *Model) paneHit(right bool, k, row, cell, width int) (position.Position, bool) {
	left, rightFrame := m.printerFrame()
	visible := max(0, width-left-rightFrame)

	// The frame of the printer's container does not scroll, but the
	// content between its sides does.
	cell -= left
	if cell < 0 || cell >= visible {
		return position.Position{}, false
	}

	// The cut keeps every cell of the row in place, so the cell of the
	// window plus the offset is the cell of the rendered row. When an edge
	// of the window cuts a cluster, a space shows in its place. The cell
	// of that space gives the column of the cluster.
	i := m.rows.indices[k]
	layout := m.renderPrinter(width).Layout(m.highlightedWithin(right, position.NewSpan(i, i+1)))

	return layout.PositionAt(row, m.xOffset+cell-layout.GutterWidth())
}

// revisionHit returns the [Hit] of pos, and true. The position pos lies in
// the content of the left pane, or of the right one when right is true. A
// diff holds the lines of the two revisions that it compares. The hit
// names the revision of the line that the row shows and the index of the
// line there, as [diff.Result.UnifiedOrigin] and [diff.Result.PaneOrigin]
// report them. It reports false for a filler row.
func (m *Model) revisionHit(right bool, pos position.Position) (Hit, bool) {
	if !m.ShowingDiff() {
		return Hit{Revision: m.revIndex, Position: pos}, true
	}

	var (
		origin diff.Origin
		ok     bool
	)

	result := m.getDiffResult()

	switch {
	case m.viewMode != ViewModeSideBySide:
		origin, ok = result.UnifiedOrigin(pos.Line)
	case right:
		origin, ok = result.PaneOrigin(diff.After, pos.Line)
	default:
		origin, ok = result.PaneOrigin(diff.Before, pos.Line)
	}

	if !ok {
		return Hit{}, false
	}

	index := m.revIndex
	if origin.Side == diff.Before {
		index = m.DiffBaseIndex()
	}

	return Hit{Revision: index, Position: position.New(origin.Index, pos.Col)}, true
}

// Reveal scrolls the viewport to bring hit on screen and reports true. It
// takes a [Hit] that [Model.HitAt] returned, or one that the parent builds
// from a position in a revision, such as the start of a line to go to:
//
//	m.viewport.Reveal(yamlviewport.Hit{
//		Revision: m.viewport.RevisionIndex(),
//		Position: position.New(line, 0),
//	})
//
// Reveal scrolls as a search does for its current match. It centers the
// row that shows the position. With wrapping off it scrolls sideways only
// when the position lies past the right edge of the first screen. It then
// centers the position.
//
// Before the content area has room for a row, Reveal reports its result at
// the call and scrolls when the area has room, as the [Model] doc
// describes. A [Model.ReplaceRevision] or a presentation change before
// that point keeps the Reveal waiting. The Reveal then scrolls to hit in
// the views on display when the area has room. Either change can take the
// position out of the view, and the Reveal then does not scroll. A
// presentation change before that point keeps the selected search match
// without a scroll to it, so the Reveal wins over the match.
//
// A presentation change, such as a new [ViewMode], reveals hit again in
// its new views while the line that the scroll left at the top remains
// there. New views that do not show hit keep the line at the top instead.
// A later presentation change to views that show hit then reveals it
// again. The next search scroll or Reveal takes the place of this one, as
// the [Model] doc describes.
//
// Reveal does not change the revision on display, the [ViewMode], or the
// [DiffMode]. It reports false and leaves the viewport as it is when the
// view on display does not show the position. The viewport shows the
// current revision and, with a diff, the revision that the diff compares
// with, at [Model.DiffBaseIndex]. Reveal reports false for a Hit of any
// other revision. It also reports false for a line outside every hunk of
// [ViewModeHunks] and for a line that the view of the revision does not
// hold. It reports false for a column past the end of its line and for
// every Hit on a zero Model.
//
// A diff shows an unchanged line of the revision that it compares with in
// the left pane of [ViewModeSideBySide]. Every other view of the diff
// shows that line once, as a line of the current revision. Reveal scrolls
// to it there, and [Model.HitAt] names the current revision for its cells.
func (m *Model) Reveal(hit Hit) bool {
	right, pos, ok := m.locate(hit)
	if !ok {
		return false
	}

	// The range covers the column of the position, so a sideways scroll
	// brings the whole of its cell on screen.
	return m.scrollTo(scrollTarget{
		rng:   position.NewRange(pos, position.New(pos.Line, pos.Col+1)),
		hit:   hit,
		right: right,
	})
}

// Shows reports whether the viewport shows hit on screen. It takes a [Hit]
// as [Model.Reveal] does. It finds the row that holds the position as
// Reveal finds the row that it centers. So Shows reports true for a Hit
// that Reveal returned true for, until the viewport scrolls. The row must
// lie in the window of the view, and with wrapping off the cell of the
// column must lie in the window too. Shows reports false for a Hit that
// Reveal reports false for, and for every Hit before the content area has
// room for a row.
//
// Shows finds the column at the end of a line on the row of the last
// column of the line, as Reveal does. With wrapping off, the column at the
// end of a line takes the cell past its last rune. On a line as wide as
// the content, that cell lies past the right edge of the content, and no
// scroll brings it on screen. Shows counts a cell past that edge as on
// screen when the window reaches the edge. [Model.HitAt] never reports the
// column at the end of a line, because no cell shows it.
func (m *Model) Shows(hit Hit) bool {
	right, pos, ok := m.locate(hit)
	if !ok || !m.canRender() {
		return false
	}

	row, layout, ok := m.paneRow(right, pos)
	if !ok || row < m.yOffset || row >= m.yOffset+m.maxHeight() {
		return false
	}

	if m.wrapEnabled {
		return true
	}

	// The end of a line as wide as the content takes the cell past the
	// right edge of the content. A zero-width rune at the end of that line
	// takes the same cell. No X offset brings that cell on screen, so the
	// last cell of the content stands in for it. The cell of every other
	// column lies inside the content, so the clamp keeps it.
	cell, _ := layout.CellOf(pos) // The layout holds the line, as paneRow reports.
	x := min(layout.GutterWidth()+cell, max(0, m.rowWidth()-1))

	return x >= m.xOffset && x < m.xOffset+m.scrollWidth()
}

// locate finds hit in the views on display. It returns whether the right
// pane shows hit rather than the left, the position that shows it in the
// content of that pane, and true. The last result is false when the lines
// on display do not show hit, as [Model.Reveal] lists the cases.
func (m *Model) locate(hit Hit) (bool, position.Position, bool) {
	pos := hit.Position

	if !m.ShowingDiff() {
		// Without a diff the view shows the current revision once, and the
		// left base view holds it.
		return false, pos, hit.Revision == m.revIndex && holds(m.baseLeft, pos)
	}

	var side diff.Side

	switch hit.Revision {
	case m.DiffBaseIndex():
		side = diff.Before
	case m.revIndex:
		side = diff.After
	default:
		return false, position.Position{}, false
	}

	if !holds(m.diffViews[side], pos) {
		return false, position.Position{}, false
	}

	origin := diff.Origin{Side: side, Index: pos.Line}
	result := m.getDiffResult()

	// A side-by-side diff holds every line of the revision that it
	// compares with in its left pane and every line of the current one in
	// its right one.
	if m.viewMode == ViewModeSideBySide {
		row, ok := result.PaneRow(origin)

		return side == diff.After, position.New(row, pos.Col), ok
	}

	// Any other view of the diff shows each unchanged line of the revision
	// that it compares with as a line of the current one. The hunks hold
	// only the rows that a hunk covers.
	row, ok := result.UnifiedRow(origin)

	return false, position.New(row, pos.Col), ok && m.baseLeft.Contains(row)
}

// holds reports whether view holds the line of pos and the line reaches
// the column of pos. That column can be the end of the line.
func holds(view *line.View, pos position.Position) bool {
	return pos.Col >= 0 && view.Contains(pos.Line) && pos.Col <= view.Line(pos.Line).Width()
}

// SetSearchTerm sets the search term and updates highlights. An empty term
// clears all search highlights, as [Model.ClearSearch] does.
//
// The viewport keeps the term across changes of content and presentation
// changes, as the [Model] doc defines them. A change of content restarts
// the search at the first match in the new content and scrolls to it. A
// presentation change keeps the current match, or selects the first match
// at or after its place. It selects the first match when no match follows.
//
// A presentation change scrolls to the selected match when the last scroll
// of the view was a scroll to that match. A search step, a new term, and a
// change of content each make such a scroll. The change repeats it while
// the line that the scroll left at the top remains there. After a scroll
// to another line, the change keeps that line at the top. After a
// [Model.Reveal], it reveals the same [Hit]. The view then might not show
// the selected match.
//
// A new term starts at its first match, but setting the same term again
// keeps the current match. To restart the search at its first match, call
// [Model.SetSearchIndex] with 0 after SetSearchTerm. Before the content
// area has room for a row, the scroll to the match waits until the area
// has room, as the [Model] doc describes.
//
// [Model.ReplaceRevision] searches the views that it reads again, keeps
// the index of the current match, and does not scroll.
func (m *Model) SetSearchTerm(term string) {
	if term == "" {
		m.ClearSearch()

		return
	}

	// The same term keeps the current match, its highlights, and the
	// scroll position. So a parent can push the term on each update, and
	// the view neither returns to the match nor lays out the content
	// again. Every change of content refreshes the search, and so does
	// SetSearcher, so the matches of the same term still hold.
	if term == m.searchTerm {
		return
	}

	// Only the lines of the old matches and of the new ones change style,
	// so only they need new row counts.
	changed := m.matchRanges()

	// The match index of another term points at an arbitrary match of this
	// one.
	m.searchIndex = -1
	m.searchTerm = term
	m.refreshSearch()
	m.remeasure(append(changed, m.matchRanges()...)...)
	m.scrollToCurrentMatch()
}

// SearchTerm returns the current search term.
func (m *Model) SearchTerm() string {
	return m.searchTerm
}

// ClearSearch removes all search highlights and clears the search term.
// Without a term, ClearSearch leaves the view and its layout as they are.
func (m *Model) ClearSearch() {
	if m.searchTerm == "" {
		return
	}

	// Only the lines of the old matches lose their highlights.
	changed := m.matchRanges()

	m.searchTerm = ""
	m.refreshSearch()
	m.remeasure(changed...)
}

// SearchNext navigates to the next search match.
func (m *Model) SearchNext() {
	m.navigateSearch(1)
}

// SearchPrevious navigates to the previous search match.
func (m *Model) SearchPrevious() {
	m.navigateSearch(-1)
}

// SetSearchIndex makes match i the current search match, scrolls to it as
// [Model.SearchNext] does, and reports true. It reports false and changes
// nothing for an i outside [0, [Model.SearchCount]).
//
// The index counts the matches in the order SearchNext steps through them,
// as [Model.SearchIndex] does. The count includes each match that
// [Model.SearchMatch] reports false for.
//
// SetSearchIndex scrolls to the match even when i is the current index. A
// parent therefore restarts a search at its first match with
// [Model.SetSearchTerm] followed by SetSearchIndex(0), whether or not the
// term is already set.
func (m *Model) SetSearchIndex(i int) bool {
	if i < 0 || i >= len(m.searchMatches) {
		return false
	}

	m.selectMatch(i)

	return true
}

// navigateSearch moves the search index by delta and wraps around at
// either end of the matches.
func (m *Model) navigateSearch(delta int) {
	if len(m.searchMatches) == 0 {
		return
	}

	m.selectMatch((m.searchIndex + delta + len(m.searchMatches)) % len(m.searchMatches))
}

// selectMatch makes match i the current search match and scrolls to it.
// The caller checks that i indexes a match.
func (m *Model) selectMatch(i int) {
	prev := m.searchMatches[m.searchIndex]
	m.searchIndex = i

	// Only the match that lost the selection and the one that gained it
	// change style, so only their lines need new row counts. Rendering
	// happens lazily in View.
	m.remeasure(prev.rng, m.searchMatches[m.searchIndex].rng)

	m.scrollToCurrentMatch()
}

// SearchIndex returns the index of the current search match, counting from
// 0, or -1 without matches.
func (m *Model) SearchIndex() int {
	// The stored index of a zero Model is 0 until a search runs, so the
	// match count decides whether a current match exists.
	if len(m.searchMatches) == 0 {
		return -1
	}

	return m.searchIndex
}

// SearchCount returns the total number of search matches.
func (m *Model) SearchCount() int {
	return len(m.searchMatches)
}

// SearchMatch returns the search match at index i, counting from 0 in the
// order [Model.SearchNext] steps through the matches, and true. The
// [Match] of [Model.SearchIndex] is the current match, so a status bar
// shows its line:
//
//	if match, ok := m.viewport.SearchMatch(m.viewport.SearchIndex()); ok {
//		status = fmt.Sprintf("match %d/%d at line %d",
//			m.viewport.SearchIndex()+1, m.viewport.SearchCount(), match.Position.Line+1)
//	}
//
// A diff shows lines of two revisions. The Match then names the revision
// that holds the line that the match starts on, as [Model.HitAt] names the
// revision of a cell. For a match on a deleted line, and for a match in
// the left pane of [ViewModeSideBySide], that is the revision that the
// diff compares with, at [Model.DiffBaseIndex]. For any other match it is
// the current revision. SearchMatch reports false for an index outside the
// matches. It also reports false for a match that starts on a placeholder
// of ViewModeSideBySide, because the placeholder does not show a line of a
// revision.
func (m *Model) SearchMatch(i int) (Match, bool) {
	if i < 0 || i >= len(m.searchMatches) {
		return Match{}, false
	}

	match := m.searchMatches[i]
	right := m.baseRight != nil && !match.inLeft

	hit, ok := m.revisionHit(right, match.rng.Start)
	if !ok {
		return Match{}, false
	}

	return Match{Hit: hit, End: m.matchEnd(right, hit, match.rng)}, true
}

// matchEnd returns the end of rng in the revision of hit, which holds the
// start of rng. The range lies in the content of the left pane, or of the
// right one when right is true. A match that crosses a line break
// continues on the next line of the pane. The match also continues in the
// revision when the diff shows that line from the same revision, directly
// after the line before it. Otherwise the match ends in the revision with
// the line break of its last line there. The returned position names that
// break as the start of the next line.
func (m *Model) matchEnd(right bool, hit Hit, rng position.Range) position.Position {
	last := hit.Position.Line

	for i := rng.Start.Line + 1; i <= rng.End.Line; i++ {
		next, ok := m.revisionHit(right, position.New(i, 0))
		if !ok || next.Revision != hit.Revision || next.Position.Line != last+1 {
			return position.New(last+1, 0)
		}

		last = next.Position.Line
	}

	return position.New(last, rng.End.Col)
}

// SearchMatches returns the search matches in the order [Model.SearchNext]
// steps through them. Each is the [Match] that [Model.SearchMatch] returns
// for its index, and the sequence leaves out a match that SearchMatch
// reports false for.
func (m *Model) SearchMatches() iter.Seq[Match] {
	return func(yield func(Match) bool) {
		for i := range len(m.searchMatches) {
			match, ok := m.SearchMatch(i)
			if ok && !yield(match) {
				return
			}
		}
	}
}

// scrollToCurrentMatch scrolls to the current search match, as scrollTo
// does for its range.
func (m *Model) scrollToCurrentMatch() {
	if m.searchIndex < 0 || m.searchIndex >= len(m.searchMatches) {
		return
	}

	match := m.searchMatches[m.searchIndex]

	m.scrollTo(scrollTarget{
		rng:   match.rng,
		right: m.baseRight != nil && !match.inLeft,
		match: true,
	})
}

// paneRow returns the row of the view that shows pos in the content of the
// left pane, or of the right one when right is true. It also returns the
// layout of the line of pos alone in that pane, and true. It reports false
// when the pane does not render the line, or the line does not hold the
// column.
func (m *Model) paneRow(right bool, pos position.Position) (int, printer.Layout, bool) {
	m.ensureRows()

	i := pos.Line

	k, ok := slices.BinarySearch(m.rows.indices, i)
	if !ok {
		return 0, printer.Layout{}, false
	}

	// The row of the position within its line comes from a layout of the
	// line alone in the pane that it is in. The line's first row comes
	// from the sums. The padTop method adds the blank rows that the pane
	// shows above its own when the other pane has more rows above its
	// first content row.
	layout := m.renderPrinter(m.paneWidth()).Layout(m.highlightedWithin(right, position.NewSpan(i, i+1)))

	lineRow, ok := layout.RowOf(pos)
	if !ok {
		return 0, printer.Layout{}, false
	}

	return m.rows.sums[k] + m.rows.padTop(k, right) + lineRow, layout, true
}

// scrollTo scrolls to center the row that holds the start of the range of
// target. Sideways, it returns to the first screen. When wrap is off and
// the range ends past that screen, it centers the start of the range
// instead. It reports whether the pane renders the line that the range
// starts on, and leaves both offsets as they are when it does not.
//
// A content area without room for a row does not have a center row or a
// first screen, so scrollTo defers both offsets. The first call to
// ensureRows with room runs the scroll, and a search target scrolls to the
// match that is current then. The row counts fill at any size, so scrollTo
// reports its result at the call.
//
// After it sets the offsets, scrollTo holds the scroll for the next
// presentation change to repeat, as the [Model] doc describes. A search
// target holds the selected match, and any other target holds its Hit. A
// scroll that waits does not hold anything until ensureRows runs it.
func (m *Model) scrollTo(target scrollTarget) bool {
	rng, right := target.rng, target.right

	view := m.baseLeft
	if right {
		view = m.baseRight
	}

	row, layout, ok := m.paneRow(right, rng.Start)
	if !ok || view == nil {
		return false
	}

	if !m.canRender() {
		m.pending = &target

		return true
	}

	m.center(rng, view, row, layout)

	h := heldPlace{kind: heldReveal, hit: target.hit, top: m.TopLine()}
	if target.match {
		h = heldPlace{kind: heldMatch, top: h.top}
	}

	m.held = h

	return true
}

// center sets both offsets for scrollTo. It centers row, the row that
// holds the start of rng. The range lies in the content of view, and
// layout is the layout of its first line alone in the pane of view.
func (m *Model) center(rng position.Range, view *line.View, row int, layout printer.Layout) {
	i := rng.Start.Line

	// (maxHeight-1)/2 puts the range on the visual center row. A height of
	// 22 gives (22-1)/2 = 10, and a height of 21 gives (21-1)/2 = 10, so
	// the range lands on row 10 in both cases.
	m.SetYOffset(row - (m.maxHeight()-1)/2)

	// Wrapped content fits the width, so the range sits in the first
	// screen. A scroll along a wide annotation row can leave an offset
	// that hides the range.
	if m.wrapEnabled {
		m.SetXOffset(0)

		return
	}

	// With wrap off every line is one row that starts at the gutter. So
	// the cells of the range are the gutter plus the cells that the layout
	// gives each of its columns. The layout counts what a style's
	// transform adds before them, as the rendered row shows it. A range
	// that ends on a later line runs to the end of this one.
	end := rng.End
	if end.Line != i {
		end = position.New(i, view.Line(i).Width())
	}

	// The layout holds line i, as paneRow reports.
	startCell, _ := layout.CellOf(rng.Start)
	endCell, _ := layout.CellOf(end)
	x := layout.GutterWidth() + startCell
	xEnd := layout.GutterWidth() + endCell

	// A range that fits the first screen shows without scrolling, so the
	// view keeps the gutter and the start of the line in sight.
	if xEnd <= m.scrollWidth() {
		m.SetXOffset(0)

		return
	}

	// Any other range takes the offset that centers its first cell, the
	// way the Y offset centers its row.
	m.SetXOffset(x - (m.scrollWidth()-1)/2)
}

// Update processes Bubble Tea messages and returns the updated model.
//
//nolint:gocritic // hugeParam: value receivers match the Bubble Tea update loop.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.KeyMap.PageDown):
			m.PageDown()

		case key.Matches(msg, m.KeyMap.PageUp):
			m.PageUp()

		case key.Matches(msg, m.KeyMap.HalfPageDown):
			m.HalfPageDown()

		case key.Matches(msg, m.KeyMap.HalfPageUp):
			m.HalfPageUp()

		case key.Matches(msg, m.KeyMap.Down):
			m.ScrollDown(1)

		case key.Matches(msg, m.KeyMap.Up):
			m.ScrollUp(1)

		case key.Matches(msg, m.KeyMap.Left):
			m.ScrollLeft(m.horizontalStep)

		case key.Matches(msg, m.KeyMap.Right):
			m.ScrollRight(m.horizontalStep)

		case key.Matches(msg, m.KeyMap.GotoTop):
			m.GotoTop()

		case key.Matches(msg, m.KeyMap.GotoBottom):
			m.GotoBottom()

		case key.Matches(msg, m.KeyMap.SearchNext):
			m.SearchNext()

		case key.Matches(msg, m.KeyMap.SearchPrevious):
			m.SearchPrevious()

		case key.Matches(msg, m.KeyMap.NextRevision):
			m.NextRevision()

		case key.Matches(msg, m.KeyMap.PreviousRevision):
			m.PreviousRevision()

		case key.Matches(msg, m.KeyMap.ToggleDiffMode):
			m.ToggleDiffMode()

		case key.Matches(msg, m.KeyMap.ToggleViewMode):
			m.ToggleViewMode()

		case key.Matches(msg, m.KeyMap.ToggleWordWrap):
			m.ToggleWordWrap()
		}

	case tea.MouseWheelMsg:
		if !m.MouseWheelEnabled {
			break
		}

		// Shift turns the vertical wheel into horizontal scrolling. A
		// horizontal wheel scrolls sideways with or without Shift, because
		// some platforms send Shift with it.
		shift := msg.Mod.Contains(tea.ModShift)

		switch msg.Button {
		case tea.MouseWheelDown:
			if shift {
				m.ScrollRight(m.horizontalStep)
			} else {
				m.ScrollDown(m.MouseWheelDelta)
			}

		case tea.MouseWheelUp:
			if shift {
				m.ScrollLeft(m.horizontalStep)
			} else {
				m.ScrollUp(m.MouseWheelDelta)
			}

		case tea.MouseWheelLeft:
			m.ScrollLeft(m.horizontalStep)
		case tea.MouseWheelRight:
			m.ScrollRight(m.horizontalStep)

		default:
			// A MouseWheelMsg carries only wheel buttons.
		}
	}

	return m, nil
}

// renderContent applies styling and renders lines into final output. It
// cuts each row to contentW and pads it to contentW, so the style fills
// only the rows below them. On a viewport of only a few columns, the
// printer's gutter can force a row past contentW.
func (m *Model) renderContent(lines []string, contentW, contentH int) string {
	textStyle := m.printer.Style(kind.Text)

	// The style pads the rows that it adds to the width of the widest row,
	// so an empty window renders one empty row to carry the width.
	if len(lines) == 0 {
		lines = []string{""}
	}

	for i, row := range lines {
		lines[i] = m.printer.Pad(printer.Cut(row, 0, contentW), contentW)
	}

	contents := textStyle.
		Height(contentH).
		MaxHeight(contentH).
		Render(strings.Join(lines, "\n"))

	return m.style.Render(contents)
}

// View renders the viewport.
//
// When [Model.Height] is positive, View returns exactly that many rows,
// each as wide as [Model.Width]. A parent can therefore stack its own rows
// above or below the view. View returns "" for a zero Model, which [New]
// did not create, and when the height is 0 or less.
//
// The content area lacks room for rows in these cases:
//   - The width is 0 or less.
//   - The frame of the container style takes all of a dimension.
//   - The separator of a side-by-side diff leaves its panes without a
//     column.
//
// In each of them, View renders blank rows without the frame of the
// container style, and [Model.VisibleLineCount] and
// [Model.VisibleRowCount] return 0.
//
// The rendering behavior depends on the current [ViewMode]:
//   - [ViewModeFull]: Renders all lines (default behavior).
//   - [ViewModeHunks]: Renders only changed lines, with
//     [Model.HunkContext] lines of context around each change.
//   - [ViewModeSideBySide]: Renders before and after content in separate
//     panes.
//
// Without a diff every mode renders the revision as ViewModeFull does.
//
//nolint:gocritic // hugeParam: value receivers match the Bubble Tea update loop.
func (m Model) View() string {
	if m.printer == nil {
		return ""
	}

	if m.height <= 0 {
		return ""
	}

	if !m.canRender() {
		return strings.Join(slices.Repeat([]string{m.printer.Pad("", m.width)}, m.height), "\n")
	}

	w, h := m.maxWidth(), m.maxHeight()

	if m.sideBySide() {
		return m.renderSideBySide(w, h)
	}

	return m.renderContent(m.visibleRows(), w, h)
}

// sideBySideSeparator is the divider between the panes, the one that
// [printer.Printer.PrintSideBySide] draws.
const sideBySideSeparator = " │ "

// renderSideBySide renders the side-by-side view with two panes.
func (m *Model) renderSideBySide(contentW, contentH int) string {
	// A model without content renders an empty viewport.
	if !m.hasContent() {
		return m.renderContent(nil, contentW, contentH)
	}

	paneWidth := m.paneWidth()

	first, last := m.rowWindow()
	if first >= last {
		return m.renderContent(nil, contentW, contentH)
	}

	// Render the lines of the window in both panes.
	window := m.window(first, last)
	p := m.renderPrinter(paneWidth)

	leftRows := m.trimFrame(splitLines(p.Print(m.highlightedWithin(false, window))), first, last)
	rightRows := m.trimFrame(splitLines(p.Print(m.highlightedWithin(true, window))), first, last)

	blank := m.blankPaneRow(p)

	// The separator draws in kind.UISeparator, as the divider of
	// printer.Printer.PrintSideBySide does. When the panes leave one more
	// cell of the width, it renders as a space in kind.Text.
	separatorWidth := ansi.StringWidth(sideBySideSeparator)
	extraPadding := (contentW - separatorWidth) % 2
	separator := m.printer.Style(kind.UISeparator).Render(sideBySideSeparator) + m.printer.Pad("", extraPadding)

	combined := make([]string, 0, m.rows.sums[last]-m.rows.sums[first])

	var li, ri int

	// Join the next count rows of the panes. Show blank rows for the first
	// leftTop rows of the left pane, then take at most leftCount rows from
	// it. Do the same for the right pane. Scroll the content columns of
	// each row to offset.
	appendRows := func(count, leftTop, leftCount, rightTop, rightCount, offset int) {
		for i := range count {
			// A pane out of rows shows the blank row, which carries the
			// container's frame. Horizontal scrolling cuts the content
			// columns of a rendered row. The blank row has none, and its
			// frame already sits where it belongs.
			left, right := blank, blank

			if i >= leftTop && i < leftTop+leftCount && li < len(leftRows) {
				left = m.cutRow(leftRows[li], offset, paneWidth)
				li++
			}

			if i >= rightTop && i < rightTop+rightCount && ri < len(rightRows) {
				right = m.cutRow(rightRows[ri], offset, paneWidth)
				ri++
			}

			// Pad the left pane to a consistent width for alignment. The
			// view cuts both panes to the pane width, which the gutter of
			// a pane row can exceed on its own. So the joined row fits the
			// content width.
			leftPadded := m.printer.Pad(printer.Cut(left, 0, paneWidth), paneWidth)

			combined = append(combined, leftPadded+separator+printer.Cut(right, 0, paneWidth))
		}
	}

	if first == 0 {
		appendRows(m.rows.top, 0, m.rows.top, 0, m.rows.top, 0)
	}

	// Zip the panes line by line, as printer.Printer.PrintSideBySide does.
	// The pane with fewer rows above the first content row of a line gets
	// blank rows at the top. So the content rows of the line start side by
	// side. The pane with fewer rows after that gets blank rows at the
	// bottom.
	for k := first; k < last; k++ {
		appendRows(
			m.lineRows(k),
			m.rows.padTop(k, false), m.rows.left[k],
			m.rows.padTop(k, true), m.rows.right[k],
			m.xOffset,
		)
	}

	if last == len(m.rows.left) {
		appendRows(m.rows.bottom, 0, m.rows.bottom, 0, m.rows.bottom, 0)
	}

	combined = m.trimWindow(combined, first)

	return m.renderContent(combined, contentW, contentH)
}

// blankPaneRow renders the row that a side-by-side pane shows above or
// below its own rows when the other pane takes more rows there. It is one
// empty content row with the frame of p's container style around it, so
// the pane keeps its border down the whole window. Print pads the row to
// p's container width, and the side-by-side view pins that width to the
// pane width. A container without a horizontal frame therefore gives a row
// of [kind.Text] spaces as wide as the pane.
func (m *Model) blankPaneRow(p *printer.Printer) string {
	// The row does not hold content, so an empty view prints it without
	// copying the decoration of a view as long as the document.
	rows := splitLines(p.Print(&line.View{}))

	// Print renders an empty view as one content row below the top frame,
	// so this guard is defensive.
	if m.rows.top >= len(rows) {
		return ""
	}

	return rows[m.rows.top]
}

func clamp[T cmp.Ordered](v, low, high T) T {
	return min(high, max(low, v))
}

// isNil reports whether v is a nil interface or holds a nil pointer or nil
// func. An interface that holds either compares unequal to nil, and a call
// through it panics.
//
// The packages of niceyaml make the same check on their own options. The
// viewport builds on the public API of niceyaml alone, so it keeps its own
// copy.
func isNil(v any) bool {
	if v == nil {
		return true
	}

	rv := reflect.ValueOf(v)

	switch rv.Kind() {
	case reflect.Pointer, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// splitLines splits content by newlines. Unlike [strings.Split], it does
// not produce an empty trailing element when the content ends with a
// newline.
func splitLines(content string) []string {
	if content == "" {
		return nil
	}

	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}
