// Package yamlviewport provides a Bubble Tea component for viewing YAML
// with syntax highlighting, revision history, and diff visualization.
//
// # Usage
//
// Create a viewport, set dimensions, and load content:
//
//	m := yamlviewport.New()
//	m.SetWidth(80)
//	m.SetHeight(24)
//	m.SetRevisions(niceyaml.NewSourceFromString(yamlContent))
//
// The viewport follows the component convention of Bubbles, so it is not a
// [tea.Model]. Hold the [Model] as a field of your own model, forward
// messages to [Model.Update], and store the updated Model that Update
// returns.
//
// A [Revision] is a name and a view of the content. A [*niceyaml.Source]
// is a Revision. [NewRevision] makes one from a view that carries marks,
// so a viewer can show a document with its error marks in place:
//
//	view := source.View()
//	niceyaml.Annotate(err, view)
//	m.SetRevisions(yamlviewport.NewRevision(source.Name(), view))
//
// The viewport adds its search highlights to a copy of the view. It keeps
// the marks and never changes the view itself.
//
// # Revision History
//
// The viewport tracks the versions of a document as a history of
// revisions. [Model.SetRevisions] loads a history and shows its last
// revision.
//
// Users can navigate between revisions with Tab and Shift+Tab, and
// [KeyMap] sets those keys.
//
// By default, the viewport computes and displays a diff at each revision
// index greater than 0:
//
//	m.SetRevisions(
//		niceyaml.NewSourceFromString(v1, niceyaml.WithName("v1")),
//		niceyaml.NewSourceFromString(v2, niceyaml.WithName("v2")),
//	)
//	// Now showing diff between v1 and v2.
//
// The history can change while the user reads it. [Model.AppendRevision]
// adds a revision to the end, such as the next version from a watch, and
// keeps the revision on display. A parent that follows the latest revision
// calls [Model.GotoRevision] after AppendRevision. [Model.ReplaceRevision]
// replaces one revision in place. For example, a validation result might
// arrive after the first render, and the view of the revision then carries
// its marks:
//
//	view := sources[i].View()
//	niceyaml.Annotate(err, view)
//	m.ReplaceRevision(i, yamlviewport.NewRevision(sources[i].Name(), view))
//
// Both methods keep the line at the top of the view and the selected
// search match.
//
// A [DiffMode] picks the revision that the viewport compares with. By
// default, the viewport compares each revision with the one before it.
// [Model.SetDiffMode] can select the first revision instead, or turn the
// diff off. [Model.DiffBaseIndex] returns the index of the revision that
// the diff compares with, and [Model.DiffResult] returns the diff on
// display. A parent can read the changes from that diff without computing
// it again, such as to jump to the next change or to list the changes.
//
// Pass [ViewModeHunks] to [Model.SetViewMode] to render a condensed diff
// that shows only the changed lines and the lines around them. Pass
// [ViewModeSideBySide] to render the before and after content in two
// panes. [Model.ToggleViewMode] cycles through the view modes. A view mode
// is a presentation of a diff. Without a diff every mode renders the
// revision as [ViewModeFull] does, and the mode takes effect when a diff
// shows.
//
// A change of view mode, diff mode, or hunk context keeps the selected
// search match. When the new view does not show that match, the change
// selects the first match at or after its place in the current revision.
// When hunks leave out the line of the match, the change thus selects the
// next match after it. The change selects the first match when no match
// follows.
//
// The change repeats the last search scroll or [Model.Reveal] while the
// line that the scroll left at the top remains there. It scrolls to the
// selected match, or it reveals the same [Hit]. Otherwise it keeps the
// line at the top of the view, and the view might not show the selected
// match. A reader who steps to a match and then scrolls on thus keeps
// their place. The change also keeps the line at the top when the new view
// does not hold a match, or does not show the Hit.
//
// Hunks that fit the screen show from their first row, so they might not
// put the line at the top. The viewport then records the line. The next
// change starts from the recorded line while the same line of the hunks
// remains at the top of the view.
//
// [ViewMode] and [DiffMode] values read and write their names as text,
// such as "hunks" or "origin". A program can thus take either mode from a
// flag through [flag.TextVar], or from a field of a config file that it
// decodes.
//
// A line of a diff keeps the overlays and annotations that it has in its
// revision. A diff therefore shows the error marks of the lines that it
// holds. [Revision] says which revision each line comes from.
//
// # Search
//
// Call [Model.SetSearchTerm] to highlight matches. Navigate between
// matches with [Model.SearchNext] and [Model.SearchPrevious], or select
// one by its index with [Model.SetSearchIndex]. The viewport automatically
// scrolls to center the row of the current match. With wrapping off, it
// scrolls sideways only when the match ends past the right edge of the
// first screen. It then centers the start of the match. When the match
// fits the first screen, the view returns to its first column. The parent
// can set a term before the content area has room for a row, such as
// before the first [tea.WindowSizeMsg]. The viewport then scrolls to the
// current match when the area has room.
//
// The default [KeyMap] steps through the matches with n and N. It does not
// bind a key that sets or clears the term, because the parent owns the
// search prompt and the key that cancels it. The parent calls
// [Model.SetSearchTerm] when the user submits a term and
// [Model.ClearSearch] on its own cancel key, such as esc.
//
// Search highlighting uses [kind.GenericHighlightDim] for regular matches
// and [kind.GenericHighlight] for the current match.
//
// Configure these styles in your theme (see the
// [go.jacobcolvin.com/niceyaml/style/theme] package).
//
// # Mouse
//
// The viewport scrolls with the mouse wheel and ignores clicks.
// [Model.HitAt] maps a cell of the viewport to a position in a revision.
// The parent model then decides what a click or a hover does there:
//
//	case tea.MouseClickMsg:
//		if hit, ok := m.viewport.HitAt(msg.X, msg.Y); ok {
//			m.selected = hit
//		}
//
// A diff shows lines of two revisions, so the [Hit] names the revision
// that holds the line under the cell. Its position is a place in that
// revision.
//
// [Model.Reveal] scrolls the viewport to a Hit, whether HitAt returned it
// or the parent built it from a position in a revision, such as the place
// of an error. While the content area does not have room for a row, a
// Reveal waits, as a search does. It scrolls when the area has room. A
// parent can therefore reveal the first error before the first
// [tea.WindowSizeMsg] arrives. A call to [Model.SetViewMode] before that
// message keeps the Reveal waiting, as the doc of Reveal describes.
//
// # Customization
//
// Provide a custom [printer.Printer] via [WithPrinter] to control syntax
// highlighting, line numbers, and annotations. Without one, the viewport
// renders with the theme from
// [go.jacobcolvin.com/niceyaml/style/theme.Charm] inside the box of
// [printer.WithBox].
//
// Provide a [finder.Finder] via [WithFinder] to change how search terms
// match, such as the normalization that it applies, or a custom
// [Searcher] via [WithSearcher] for another search implementation.
// [Model.SetFinder] and [Model.SetSearcher] swap them at runtime, such
// as from a key binding that toggles case-sensitive search.
//
// Provide a [diff.Differ] via [WithDiffer] to change how the viewport
// compares two revisions, such as with a line key that ignores spaces at
// the end of each line or with another
// [go.jacobcolvin.com/niceyaml/diff/lcs.Algorithm]. Every view mode,
// [Model.DiffStats], and [Model.DiffResult] use that differ.
// [Model.SetDiffer] swaps it at runtime, such as from a key binding that
// toggles whitespace changes.
//
// Configure keybindings through the [KeyMap] field on [Model]. A parent
// that forwards every key press to [Model.Update] and wants a default key
// for its own action replaces that binding or disables it:
//
//	m.KeyMap.SearchNext = key.NewBinding(
//		key.WithKeys("ctrl+n"),
//		key.WithHelp("ctrl+n", "next match"),
//	)
//	m.KeyMap.GotoTop.SetEnabled(false)
//
// The viewport supports both keyboard navigation (vim-style by default)
// and mouse wheel scrolling.
package yamlviewport
