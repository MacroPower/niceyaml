package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/bubbles/yamlviewport"
	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style"
	"go.jacobcolvin.com/niceyaml/style/kind"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

// statusBarHeight is the number of terminal rows that the status bar takes
// below the viewport.
const statusBarHeight = 2

type modelOptions struct {
	search      string
	sources     []*niceyaml.Source
	lineNumbers bool
	// Opens the viewer on the diff of the last two sources, as the diff
	// command does. Without it, the viewer opens on the first source and
	// does not show a diff, as the view command does.
	diff bool
}

type model struct {
	searchInput string
	// The themes that the picker lists, in the order it lists them.
	themeList []theme.Theme
	// The styles of the current theme. The model builds them once per
	// theme switch, and the printer, the status bar, and the theme picker
	// share them.
	styles   style.Styles
	viewport yamlviewport.Model
	width    int
	height   int
	// The index into themeList of the current theme.
	themeIndex int
	// The themeIndex that the picker opened with, which esc restores.
	previousIndex int
	lineNumbers   bool
	searching     bool
	themePicking  bool
}

func newModel(opts *modelOptions) model {
	themes := theme.Builtin().Mode(theme.Dark).All()

	m := model{
		viewport:    yamlviewport.New(),
		themeList:   themes,
		lineNumbers: opts.lineNumbers,
	}

	m.selectTheme(slices.IndexFunc(themes, func(t theme.Theme) bool {
		return t.Name == theme.Charm().Name
	}))

	revisions := make([]yamlviewport.Revision, len(opts.sources))
	for i, source := range opts.sources {
		revisions[i] = source
	}

	// The viewport opens on the last revision, so the view command turns
	// the diff off and moves to the first file.
	if !opts.diff {
		m.viewport.SetDiffMode(yamlviewport.DiffModeNone)
	}

	m.viewport.SetRevisions(revisions...)

	if !opts.diff {
		m.viewport.GotoRevision(0)
	}

	m.viewport.SetSearchTerm(opts.search)

	return m
}

// revisionLabels names each file for the status bar. Each label is the
// base name of its file, so the bar does not show the full path. Files
// that share a base name, such as a/config.yaml and b/config.yaml, each
// take their path from paths instead. The bar then distinguishes the
// revisions.
func revisionLabels(paths []string) []string {
	labels := make([]string, len(paths))
	counts := make(map[string]int, len(paths))

	for i, path := range paths {
		labels[i] = filepath.Base(path)
		counts[labels[i]]++
	}

	for i, path := range paths {
		if counts[labels[i]] > 1 {
			labels[i] = path
		}
	}

	return labels
}

// Init implements [tea.Model].
//
//nolint:gocritic // hugeParam: required for tea.Model interface.
func (m model) Init() tea.Cmd {
	return nil
}

// Update implements [tea.Model].
//
//nolint:gocritic // hugeParam: required for tea.Model interface.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.viewport.SetWidth(msg.Width)
		// Reserve rows for the status bar. On a terminal shorter than the
		// status bar, the height of the viewport is 0 rather than
		// negative.
		m.viewport.SetHeight(max(0, msg.Height-statusBarHeight))

	case tea.PasteMsg:
		// The terminal hands pasted text over as one message rather than
		// as key presses, so the search prompt reads it here. The theme
		// picker and the viewport ignore it.
		if m.searching {
			m.searchInput += pastedSearchText(msg.Content)
		}

		return m, nil

	case tea.MouseWheelMsg:
		// While the theme picker is open, the wheel moves its selection
		// instead of the document under it.
		if m.themePicking {
			m.updateThemeWheel(msg)

			return m, nil
		}

	case tea.KeyPressMsg:
		// Quit on ctrl+c from every state, including the theme picker and
		// the search prompt, which otherwise consume every key.
		if key.Matches(msg, key.NewBinding(key.WithKeys("ctrl+c"))) {
			return m, tea.Quit
		}

		// Handle theme picker input.
		if m.themePicking {
			m.updateThemeInput(msg)

			return m, nil
		}

		if m.searching {
			m.updateSearchInput(msg)

			return m, nil
		}

		switch {
		case key.Matches(msg, key.NewBinding(key.WithKeys("q"))):
			return m, tea.Quit

		case key.Matches(msg, key.NewBinding(key.WithKeys("t"))):
			m.themePicking = true
			m.previousIndex = m.themeIndex

		case key.Matches(msg, key.NewBinding(key.WithKeys("/"))):
			m.searching = true
			m.searchInput = ""

		// The viewport steps through matches, but the model owns the
		// search prompt, so it also owns the key that clears the term.
		case key.Matches(msg, key.NewBinding(key.WithKeys("esc"))):
			m.viewport.ClearSearch()
		}
	}

	var cmd tea.Cmd

	m.viewport, cmd = m.viewport.Update(msg)

	return m, cmd
}

// pastedSearchText returns the part of pasted text that the search prompt
// takes: the first line, without control characters. The first line ends
// at the first carriage return or line feed, because terminals deliver
// pasted line breaks as either. The prompt shows the term on one line. So
// with a line break or a tab in the term, the viewport searches for a term
// that differs from the one that the prompt shows.
func pastedSearchText(s string) string {
	first := s
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		first = s[:i]
	}

	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}

		return r
	}, first)
}

func (m *model) updateSearchInput(msg tea.KeyPressMsg) {
	switch {
	case key.Matches(msg, key.NewBinding(key.WithKeys("enter"))):
		m.searching = false
		m.applySearch(m.searchInput)

	case key.Matches(msg, key.NewBinding(key.WithKeys("esc"))):
		m.searching = false
		m.searchInput = ""

	case key.Matches(msg, key.NewBinding(key.WithKeys("backspace", "shift+backspace"))):
		// The key decoder delivers a character built from several runes,
		// such as an emoji with a skin tone modifier, as one key press. So
		// backspace removes the whole character rather than its last rune.
		m.searchInput = trimLastCluster(m.searchInput)

	default:
		if s := msg.Text; s != "" {
			m.searchInput += s
		}
	}
}

// trimLastCluster returns s without its last grapheme cluster, the
// character a user sees.
func trimLastCluster(s string) string {
	var cluster string

	for rest := s; rest != ""; rest = rest[len(cluster):] {
		cluster, _ = ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
	}

	return s[:len(s)-len(cluster)]
}

func (m *model) updateThemeInput(msg tea.KeyPressMsg) {
	switch {
	case key.Matches(msg, key.NewBinding(key.WithKeys("enter"))):
		// Keep the selected theme and close the picker.
		m.themePicking = false

	case key.Matches(msg, key.NewBinding(key.WithKeys("esc"))):
		// Restore the theme that the picker opened with and close the
		// picker.
		m.themePicking = false
		m.selectTheme(m.previousIndex)

	case key.Matches(msg, key.NewBinding(key.WithKeys("j", "down"))):
		m.moveThemeSelection(1)

	case key.Matches(msg, key.NewBinding(key.WithKeys("k", "up"))):
		m.moveThemeSelection(-1)
	}
}

func (m *model) updateThemeWheel(msg tea.MouseWheelMsg) {
	switch msg.Button {
	case tea.MouseWheelDown:
		m.moveThemeSelection(1)

	case tea.MouseWheelUp:
		m.moveThemeSelection(-1)

	default:
		// The picker lists themes in one column, so it ignores horizontal
		// scrolling.
	}
}

// moveThemeSelection moves the picker's selection by delta entries and
// previews the theme at the new selection. The selection stops at either
// end of the list.
func (m *model) moveThemeSelection(delta int) {
	i := min(max(m.themeIndex+delta, 0), len(m.themeList)-1)
	if i < 0 || i == m.themeIndex {
		return
	}

	m.selectTheme(i)
}

// applySearch searches for term and scrolls to its first match. Submitting
// the active term again also scrolls to its first match.
func (m *model) applySearch(term string) {
	m.viewport.SetSearchTerm(term)
	m.viewport.SetSearchIndex(0)
}

// View implements [tea.Model].
//
//nolint:gocritic // hugeParam: required for tea.Model interface.
func (m model) View() tea.View {
	base := m.baseView()

	// Overlay the theme picker when it is open.
	if m.themePicking {
		overlay := m.renderThemeOverlay()
		overlayWidth := lipgloss.Width(overlay)
		overlayHeight := lipgloss.Height(overlay)

		// Center the overlay.
		overlayX := overlayOffset(m.width, overlayWidth)
		overlayY := overlayOffset(m.height, overlayHeight)

		baseLayer := lipgloss.NewLayer(base)
		overlayLayer := lipgloss.NewLayer(overlay).X(overlayX).Y(overlayY).Z(1)

		compositor := lipgloss.NewCompositor(baseLayer, overlayLayer)
		base = compositor.Render()
	}

	v := tea.NewView(base)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion

	return v
}

// baseView renders the viewport above the status bar, in the rows the
// terminal has. The viewport and the status bar each render rows as wide
// as the terminal, so a newline between them stacks them without padding.
//
// A terminal of two rows does not leave the viewport any rows. A viewport
// of zero rows renders an empty string, and the newline after it still
// adds a row, so baseView leaves the viewport out instead.
//
// A terminal of one row shows the title line alone. A terminal of zero
// rows, as before the first window size arrives, renders an empty string.
func (m *model) baseView() string {
	switch {
	case m.height <= 0:
		return ""

	case m.height == 1:
		return m.titleLine()

	case m.height == statusBarHeight:
		return m.statusBar()

	default:
		return m.viewport.View() + "\n" + m.statusBar()
	}
}

// overlayOffset returns the offset that centers an overlay of size inner
// in a terminal of size outer. An overlay larger than the terminal sits at
// the origin, so the terminal shows its top left corner instead of
// clipping that corner.
func overlayOffset(outer, inner int) int {
	return max(0, (outer-inner)/2)
}

func (m *model) statusBar() string {
	return m.titleLine() + "\n" + m.textLine()
}

// powerlineSep renders a powerline separator between two segments. Its
// foreground is the background of from, the previous segment, and its
// background is the background of to, the next segment.
//
//nolint:gocritic // hugeParam: value semantics match lipgloss.
func powerlineSep(from, to lipgloss.Style) string {
	return lipgloss.NewStyle().
		Foreground(from.GetBackground()).
		Background(to.GetBackground()).
		Render("\ue0b0")
}

type titleSegment struct {
	text     string
	styleKey kind.Kind
}

func (m *model) titleLine() string {
	// The diff stats fill the OK and Error segments.
	stats := m.viewport.DiffStats()

	revisionInfo := m.revisionLabel()

	// Show the top line rather than the top row, so the position counts
	// lines as the line count beside it does. A view without lines does
	// not have a top line, so the position is 0.
	topLine := 0
	if m.viewport.TotalLineCount() > 0 {
		topLine = m.viewport.TopLine() + 1
	}

	var titleText string

	if revisionInfo != "" {
		titleText = fmt.Sprintf(" %s [%d] ", revisionInfo, topLine)
	} else {
		titleText = fmt.Sprintf(" [%d] ", topLine)
	}

	linesText := fmt.Sprintf(" %d lines ", m.viewport.TotalLineCount())

	segments := make([]titleSegment, 0, 6)
	segments = append(segments,
		titleSegment{" nyaml ", kind.GenericHeading},
		titleSegment{fmt.Sprintf(" +%d ", stats.Added), kind.GenericHeadingOK},
		titleSegment{fmt.Sprintf(" -%d ", stats.Removed), kind.GenericHeadingError},
		titleSegment{linesText, kind.GenericHeadingWarn},
		titleSegment{titleText, kind.GenericHeadingAccent},
	)

	// The width that the fixed segments take, each with a separator after
	// it, plus the trailing separator after the subtitle.
	usedWidth := 1
	for _, seg := range segments {
		usedWidth += lipgloss.Width(seg.text) + 1 // +1 for separator.
	}

	subtitleLeft := fmt.Sprintf(" %s ", m.themeList[m.themeIndex].Name)

	var subtitleRight string

	// The match line counts the lines of the revision that holds the
	// match, and the top line counts the lines of the view. Both count
	// from 1. A view of a diff holds lines of two revisions. The hunks
	// view also holds only the lines inside its hunks. In those views the
	// two numbers thus count different lines.
	match, matched := m.viewport.SearchMatch(m.viewport.SearchIndex())

	switch {
	case matched:
		subtitleRight = fmt.Sprintf("match %d/%d at line %d ",
			m.viewport.SearchIndex()+1,
			m.viewport.SearchCount(),
			match.Position.Line+1,
		)

	case m.viewport.SearchCount() > 0:
		subtitleRight = fmt.Sprintf("%d/%d matches ",
			m.viewport.SearchIndex()+1,
			m.viewport.SearchCount(),
		)

	default:
		subtitleRight = fmt.Sprintf("%d%% ", int(m.viewport.ScrollPercent()*100))
	}

	subtitleContent := subtitleLeft + lipgloss.PlaceHorizontal(
		max(0, m.width-usedWidth-lipgloss.Width(subtitleLeft)),
		lipgloss.Right,
		subtitleRight,
	)

	segments = append(segments, titleSegment{subtitleContent, kind.GenericHeadingSubtle})

	// Render the segments with a powerline separator between each two.
	var sb strings.Builder

	for i, seg := range segments {
		s := m.styles.Style(seg.styleKey)
		sb.WriteString(s.Inline(true).Render(seg.text))

		if i < len(segments)-1 {
			next := m.styles.Style(segments[i+1].styleKey)
			sb.WriteString(powerlineSep(s, next))
		}
	}

	// The trailing separator leads from the background of the last segment
	// to the background of the text line.
	lastStyle := m.styles.Style(segments[len(segments)-1].styleKey)
	textStyle := m.styles.Style(kind.Text)
	sb.WriteString(powerlineSep(lastStyle, textStyle))

	return m.clampWidth(sb.String())
}

// clampWidth truncates a status bar row to the terminal width. A row whose
// fixed segments are wider than the terminal then ends at that width. A
// row without the clamp wraps onto a second row and pushes the rows below
// it off the screen.
func (m *model) clampWidth(row string) string {
	return lipgloss.NewStyle().MaxWidth(m.width).Render(row)
}

// revisionLabel returns the revision position for the title line, counted
// from 1, or an empty string when the viewport holds at most one revision.
func (m *model) revisionLabel() string {
	count := m.viewport.RevisionCount()
	if count <= 1 {
		return ""
	}

	rev := m.viewport.RevisionIndex() + 1

	switch {
	case m.viewport.ShowingDiff():
		modeIndicator := ""
		if m.viewport.DiffMode() == yamlviewport.DiffModeOrigin {
			modeIndicator = " origin"
		}

		return fmt.Sprintf("diff %d/%d%s", rev, count, modeIndicator)

	case m.viewport.DiffMode() == yamlviewport.DiffModeNone && rev > 1:
		return fmt.Sprintf("rev %d/%d none", rev, count)

	default:
		return fmt.Sprintf("rev %d/%d", rev, count)
	}
}

func (m *model) diffModeLabel() string {
	switch m.viewport.DiffMode() {
	case yamlviewport.DiffModeAdjacent:
		return "adjacent"
	case yamlviewport.DiffModeOrigin:
		return "origin"
	default:
		return "no diff"
	}
}

func (m *model) textLine() string {
	textStyle := m.styles.Style(kind.Text).Inline(true)

	if m.searching {
		searchContent := m.styles.Style(kind.TextAccentDim).Inline(true).
			Render("/" + m.searchInput)

		remaining := max(0, m.width-lipgloss.Width(searchContent))

		return m.clampWidth(searchContent + textStyle.Render(strings.Repeat(" ", remaining)))
	}

	// Build the search label.
	var searchLabel string

	switch {
	case m.viewport.SearchCount() > 0:
		searchLabel = fmt.Sprintf("%d/%d",
			m.viewport.SearchIndex()+1,
			m.viewport.SearchCount(),
		)

	case m.viewport.SearchTerm() != "":
		searchLabel = "0/0"
	default:
		searchLabel = "/"
	}

	// Build the wrap label.
	wrapLabel := "no wrap"
	if m.viewport.WordWrap() {
		wrapLabel = "wrap"
	}

	type swatch struct {
		label    string
		styleKey kind.Kind
	}

	// A file name comes from the file system, so draw it as the library
	// draws the name of a source.
	swatches := []swatch{
		{escape.Line(m.viewport.RevisionName()), kind.TextAccentDim},
		{searchLabel, kind.TextAccent},
		{m.diffModeLabel(), kind.TextOK},
		{m.viewport.ViewMode().String(), kind.TextWarn},
		{wrapLabel, kind.TextError},
		{fmt.Sprintf("%d/%d", m.viewport.VisibleLineCount(), m.viewport.TotalLineCount()), kind.TextSubtleDim},
		{fmt.Sprintf("col %d", m.viewport.XOffset()), kind.TextSubtle},
	}

	sep := m.styles.Style(kind.TextSubtleDim).Inline(true).Render(" · ")

	var sb strings.Builder

	for i, sw := range swatches {
		if i > 0 {
			sb.WriteString(sep)
		}

		sb.WriteString(m.styles.Style(sw.styleKey).Inline(true).Render(" " + sw.label + " "))
	}

	result := sb.String()

	// Pad the right end with the text style to fill the width.
	contentWidth := lipgloss.Width(result)
	remaining := max(0, m.width-contentWidth)

	return m.clampWidth(result + textStyle.Render(strings.Repeat(" ", remaining)))
}

func buildPrinterOpts(lineNumbers bool, styles style.Styles) []printer.Option {
	opts := []printer.Option{printer.WithStyles(styles), printer.WithBox(true)}

	if !lineNumbers {
		opts = append(opts, printer.WithGutter(printer.DiffGutter()))
	}

	return opts
}

// selectTheme switches the model to the theme at index i of themeList.
// Only selectTheme moves the picker's selection and builds the styles and
// the printer of a theme. It runs for the first frame and for each change
// of theme in the picker. The selection and the styles therefore always
// name the same theme.
func (m *model) selectTheme(i int) {
	m.themeIndex = i
	m.styles = m.themeList[i].Styles()
	p := printer.New(buildPrinterOpts(m.lineNumbers, m.styles)...)
	m.viewport.SetPrinter(p)
}

func (m *model) renderThemeOverlay() string {
	// The overlay takes a quarter of the terminal in each dimension, with
	// a minimum size for small terminals.
	overlayWidth := max(30, m.width/4)
	overlayHeight := max(10, m.height/4)

	// The header, the footer, and the borders take four rows of the
	// overlay. With an odd number of visible items, the selection can sit
	// exactly in the middle.
	visibleItems := overlayHeight - 4
	if visibleItems%2 == 0 {
		visibleItems++
		overlayHeight++
	}

	// Scroll to center the selection, except near either end of the list.
	maxScroll := max(0, len(m.themeList)-visibleItems)
	scrollOffset := min(maxScroll, max(0, m.themeIndex-visibleItems/2))

	// The overlay takes the styles of the current theme.
	baseStyle := m.styles.Style(kind.Text)
	titleStyle := m.styles.Style(kind.GenericHeading)
	dimStyle := m.styles.Style(kind.TextSubtleDim)

	// Build the rows of the theme list.
	var items []string

	for i := scrollOffset; i < len(m.themeList) && len(items) < visibleItems; i++ {
		name := m.themeList[i].Name
		prefix := "  "
		if i == m.themeIndex {
			prefix = "> "
		}

		// Truncate a name that does not fit in the overlay.
		maxNameLen := overlayWidth - 6
		if len(name) > maxNameLen {
			name = name[:maxNameLen-1] + "~"
		}

		items = append(items, prefix+name)
	}

	content := strings.Join(items, "\n")

	// Color the overlay with the current theme.
	overlayStyle := baseStyle.
		Width(overlayWidth).
		Height(overlayHeight).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(titleStyle.GetForeground()).
		BorderBackground(baseStyle.GetBackground()).
		Padding(0, 1)

	// The width of the content inside the border and the padding.
	contentWidth := overlayWidth - 4

	headerStyle := titleStyle.Width(contentWidth)
	footerStyle := dimStyle.Width(contentWidth)

	header := headerStyle.Render("Select Theme")
	footer := footerStyle.Render("enter select · esc cancel")

	return overlayStyle.Render(
		lipgloss.JoinVertical(
			lipgloss.Left,
			header,
			content,
			footer,
		),
	)
}
