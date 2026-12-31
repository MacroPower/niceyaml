package yamlmigrate

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"

	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

const (
	// The width of the rail in cells, with its border.
	railWidth = 32
	// The width of the narrowest walkthrough that shows the rail.
	railMinWidth = 72
	// The largest number of places that the card lists at a time.
	maxPlaces = 6
	// The number of rows that each list of the summary shows before it
	// counts the rest.
	maxRows = 4
	// The number of rows that the title row and the help row take.
	frameRows = 2
)

// badgeKind returns the style of the badge of a step whose places share k.
func badgeKind(k edit.OpKind) kind.Kind {
	switch k {
	case edit.OpAdd:
		return kind.GenericHeadingOK
	case edit.OpSet, edit.OpComment:
		return kind.GenericHeadingWarn
	case edit.OpRemove:
		return kind.GenericHeadingError
	default:
		return kind.GenericHeadingAccent
	}
}

// badgeText returns the text of the badge of a step whose places share k.
// Places of different kinds give "EDIT".
func badgeText(k edit.OpKind) string {
	if k == 0 {
		return "EDIT"
	}

	return strings.ToUpper(k.String())
}

// View renders the walkthrough in the width and the height that
// [Model.SetWidth] and [Model.SetHeight] set. It draws a title row, then
// the list of steps beside the card and the diff of the current step, then
// a help row. A walkthrough narrower than 72 cells leaves the list of
// steps out. View returns "" for a walkthrough without a width or of fewer
// than 3 rows.
//
//nolint:gocritic // hugeParam: value receivers match the Bubbles convention.
func (m Model) View() string {
	if m.width <= 0 || m.height <= frameRows {
		return ""
	}

	body := m.height - frameRows
	width := m.width - m.rail()

	// The card and the viewport each fill their rows of the column. A
	// column without a viewport holds the card alone, so the base style
	// fills the rest of it.
	right := m.card(width)
	if m.viewport.Height() > 0 && m.viewport.RevisionCount() > 0 {
		right += "\n" + m.viewport.View()
	} else {
		right = m.style(kind.Text).Width(width).Height(body).MaxHeight(body).Render(right)
	}

	if m.rail() > 0 {
		right = lipgloss.JoinHorizontal(lipgloss.Top, m.renderRail(body), right)
	}

	return m.title() + "\n" + right + "\n" + m.help()
}

// style returns the style of k in the theme of the printer, so the frame
// takes the colors of the YAML inside it.
func (m *Model) style(k kind.Kind) lipgloss.Style {
	return m.cfg.printer.Style(k)
}

// rail returns the width of the rail, which is 0 in a walkthrough too
// narrow for it.
func (m *Model) rail() int {
	if m.width < railMinWidth {
		return 0
	}

	return railWidth
}

// layout sizes the viewport to the room that the title, the rail, the card,
// and the help leave.
func (m *Model) layout() {
	width := max(0, m.width-m.rail())
	m.viewport.SetWidth(width)
	m.viewport.SetHeight(max(0, m.height-frameRows-lipgloss.Height(m.card(width))))
}

// clamp cuts row to the width of the walkthrough.
func (m *Model) clamp(row string) string {
	return lipgloss.NewStyle().MaxWidth(m.width).Render(row)
}

// title draws the title of the walkthrough, the name of the file on
// display, the stats of the diff, and the progress.
func (m *Model) title() string {
	fill := m.style(kind.GenericHeadingSubtle)

	var left, name string

	if m.cfg.title != "" {
		left = m.style(kind.GenericHeading).Render(" " + m.cfg.title + " ")
	}

	progress := ""

	switch {
	case m.plan == nil:

	case m.AtSummary():
		progress = "summary"
		if len(m.plan.Files) > 0 {
			name = escape.Line(m.plan.Files[m.file].Before.Name())
		}

	default:
		progress = fmt.Sprintf("step %d of %d", m.cur+1, len(m.plan.Steps))
		name = escape.Line(m.step().Before.Name())
	}

	if name != "" {
		left += m.style(kind.GenericHeadingAccent).Render(" " + name + " ")
	}

	stats := m.viewport.DiffStats()
	right := m.style(kind.GenericHeadingOK).Render(fmt.Sprintf(" +%d ", stats.Added)) +
		m.style(kind.GenericHeadingError).Render(fmt.Sprintf(" -%d ", stats.Removed))

	if progress != "" {
		right += fill.Render(" " + progress + " ")
	}

	gap := max(0, m.width-lipgloss.Width(left)-lipgloss.Width(right))

	return m.clamp(left + fill.Render(strings.Repeat(" ", gap)) + right)
}

// renderRail draws the steps of the group of the current step with the
// outcome of each. At the summary it draws the files of the plan.
func (m *Model) renderRail(height int) string {
	inner := railWidth - 3 // The border and one cell of padding at each side.
	base, subtle := m.style(kind.Text), m.style(kind.TextSubtle)

	var rows []string

	switch {
	case m.plan == nil:

	case m.AtSummary():
		rows = m.fileRows(inner)

	default:
		rows = m.stepRailRows(inner)
	}

	return base.
		Width(railWidth).
		Height(height).
		MaxHeight(height).
		Padding(0, 1).
		Border(lipgloss.NormalBorder(), false, true, false, false).
		BorderForeground(subtle.GetForeground()).
		BorderBackground(base.GetBackground()).
		Render(strings.Join(rows, "\n"))
}

// stepRailRows returns the rows of the rail at a step: the group of the
// step and each step of that group.
func (m *Model) stepRailRows(width int) []string {
	base, subtle := m.style(kind.Text), m.style(kind.TextSubtle)
	current := base.Bold(true)
	steps := m.plan.Steps
	group := m.step().Group

	outcomes := make(map[string]Outcome, len(m.decided))
	for _, d := range m.decided {
		outcomes[d.out.Step] = d.out
	}

	rows := []string{m.style(kind.TextAccent).Bold(true).Render("STEPS")}

	// In a plan of several groups, the rail names the group of the current
	// step and its number among the groups.
	if groups := m.groups(); len(groups) > 1 {
		at := 0
		for i, g := range groups {
			if g == group {
				at = i
			}
		}

		rows = append(rows,
			subtle.Width(width).Render(fmt.Sprintf("%d of %d", at+1, len(groups))),
			base.Width(width).Render(escape.Line(group)),
		)
	}

	rows = append(rows, "")

	for i := range steps {
		if steps[i].Group != group {
			continue
		}

		glyph, style, count := "○", subtle, ""

		// A step before the current one that the user did not decide is
		// a step that does not change its text.
		if i < m.cur {
			glyph, count = "·", "none"
		}

		if out, ok := outcomes[steps[i].ID]; ok {
			count = fmt.Sprintf("%d/%d", out.Changed, out.Places)

			switch out.Status {
			case StatusAccepted:
				glyph, style = "✓", m.style(kind.TextOK)
			case StatusPartial:
				glyph, style = "◐", m.style(kind.TextWarn)
			case StatusSkipped:
				glyph, count = "–", "skip"
			}
		}

		if i == m.cur {
			glyph, style = "▸", current
		}

		rows = append(rows, m.railRow(width, style, glyph+" "+escape.Line(steps[i].title()), count))
	}

	return append(rows, "", m.railRow(width, subtle, "○ Summary", ""))
}

// groups returns the group of each step of the plan, in the order of the
// steps, without repeats.
func (m *Model) groups() []string {
	var groups []string

	seen := map[string]bool{}

	for i := range m.plan.Steps {
		if g := m.plan.Steps[i].Group; !seen[g] {
			seen[g] = true
			groups = append(groups, g)
		}
	}

	return groups
}

// fileRows returns the rows of the rail at the summary: each file of the
// plan, with the file that the diff shows marked.
func (m *Model) fileRows(width int) []string {
	base, subtle := m.style(kind.Text), m.style(kind.TextSubtle)
	rows := []string{m.style(kind.TextAccent).Bold(true).Render("FILES"), ""}

	for i := range m.plan.Files {
		f := &m.plan.Files[i]
		glyph, style, note := "✓", m.style(kind.TextOK), ""

		switch {
		case f.Blocked:
			glyph, style, note = "✗", m.style(kind.TextError), "blocked"
		case f.Before.Text() == f.After.Text():
			glyph, style, note = "–", subtle, "same"
		}

		if i == m.file {
			style = style.Bold(true)
		}

		rows = append(rows, m.railRow(width, style, glyph+" "+escape.Line(f.Before.Name()), note))
	}

	return append(rows, "", m.railRow(width, base.Bold(true), "▸ Summary", ""))
}

// railRow draws one row of the rail: text at the left in style, and count
// at the right.
//
//nolint:gocritic // hugeParam: value semantics match lipgloss.
func (m *Model) railRow(width int, style lipgloss.Style, text, count string) string {
	room := width - lipgloss.Width(count)
	if count != "" {
		room--
	}

	text = style.MaxWidth(room).Render(text)
	gap := max(0, width-lipgloss.Width(text)-lipgloss.Width(count))

	return text + m.style(kind.Text).Render(strings.Repeat(" ", gap)) + m.style(kind.TextSubtleDim).Render(count)
}

// card draws what the current step does and why, above the diff of the
// step. At the summary it draws the outcome of the migration.
func (m *Model) card(width int) string {
	inner := max(0, width-2)

	var rows []string

	switch {
	case m.plan == nil:
		rows = m.errorRows()
	case m.AtSummary():
		rows = m.summaryRows()
	default:
		rows = m.stepRows(inner)
	}

	base := m.style(kind.Text)
	for i, row := range rows {
		rows[i] = base.Width(inner).Render(row)
	}

	return base.
		Width(width).
		Padding(0, 1).
		Border(lipgloss.NormalBorder(), false, false, true, false).
		BorderForeground(m.style(kind.TextSubtle).GetForeground()).
		BorderBackground(base.GetBackground()).
		Render(strings.Join(rows, "\n"))
}

// errorRows returns the rows of the card of a walkthrough without a plan.
func (m *Model) errorRows() []string {
	text := "The migration does not have a plan."
	if m.planErr != nil {
		text = "The migration cannot plan: " + escape.Message(m.planErr.Error())
	}

	return []string{m.style(kind.TextError).Render(text)}
}

// stepRows returns the rows of the card of the current step.
func (m *Model) stepRows(width int) []string {
	s := m.step()
	base, subtle, accent := m.style(kind.Text), m.style(kind.TextSubtle), m.style(kind.TextAccent)

	// The badge names what the step does to its places, and the trail
	// names the places and what the step makes of them.
	var head string

	shared, target := trail(m.places)
	if len(m.places) > 0 {
		head = m.style(badgeKind(shared)).Bold(true).Render(" "+badgeText(shared)+" ") + base.Render(" ")
	}

	head += accent.Render(s.Path.String())
	if target != "" {
		head += subtle.Render(" → ") + accent.Render(target)
	}

	changed := len(m.places) - len(m.off)
	count := fmt.Sprintf("%d of %d places", changed, len(m.places))

	switch {
	case s.Err != nil || len(m.places) == 0:
		count = ""
	case len(m.places) == 1 && changed == 1:
		count = "1 place"
	}

	gap := max(1, width-lipgloss.Width(head)-lipgloss.Width(count))
	head += base.Render(strings.Repeat(" ", gap)) + subtle.Render(count)

	rows := []string{head}
	if s.Reason != "" {
		rows = append(rows, base.Render(escape.Line(s.Reason)))
	}

	switch {
	case s.Err != nil:
		rows = append(rows, m.style(kind.TextError).Render("This step cannot run: "+escape.Message(s.Err.Error())))

	case len(m.places) == 0:
		rows = append(rows, m.style(kind.TextWarn).Render("The step does not change this text."))

	case m.listing:
		rows = append(rows, "")
		rows = append(rows, m.placeRows(width)...)
	}

	return rows
}

// placeRows returns one row for each place of the current step that the
// list shows. The list keeps the selected place inside its rows.
func (m *Model) placeRows(width int) []string {
	top := max(0, min(m.sel-maxPlaces/2, len(m.places)-maxPlaces))
	rows := make([]string, 0, maxPlaces)

	for i := top; i < min(top+maxPlaces, len(m.places)); i++ {
		pl := &m.places[i]
		cursor, box, text := "  ", "[x] ", pl.label
		path, label := m.style(kind.Text), m.style(kind.TextOK)

		switch {
		case m.off[pl.index]:
			box, text = "[ ] ", skippedText
			path, label = m.style(kind.TextSubtle), m.style(kind.TextSubtle)

		case pl.kind == edit.OpRemove:
			label = m.style(kind.TextError)
		}

		if i == m.sel {
			cursor = "› "
			path = path.Bold(true)
		}

		row := m.style(kind.TextAccent).Render(cursor) + path.Render(box+pl.from.String()) +
			m.style(kind.Text).Render("  ") + label.Render(escape.Line(text))
		rows = append(rows, lipgloss.NewStyle().MaxWidth(width).Render(row))
	}

	return rows
}

// summaryRows returns the rows of the card of the summary.
func (m *Model) summaryRows() []string {
	counts := map[Status]int{}
	for _, d := range m.decided {
		counts[d.out.Status]++
	}

	subtle := m.style(kind.TextSubtle)
	head := m.style(kind.GenericHeading).Bold(true).Render(" SUMMARY ") + m.style(kind.Text).Render(" ") +
		m.style(kind.TextOK).Render(fmt.Sprintf("%d accepted", counts[StatusAccepted]))

	if n := counts[StatusPartial]; n > 0 {
		head += subtle.Render(" · ") + m.style(kind.TextWarn).Render(fmt.Sprintf("%d in part", n))
	}

	if n := counts[StatusSkipped]; n > 0 {
		head += subtle.Render(" · ") + subtle.Render(fmt.Sprintf("%d skipped", n))
	}

	rows := []string{head}

	// A skipped step leaves a file short of what the migration writes, so
	// the summary names the skipped steps before the user confirms.
	var skipped, removed []string

	for _, d := range m.decided {
		if d.out.Status == StatusSkipped {
			skipped = append(skipped, "– Skipped: "+escape.Line(d.out.Title))
		}
	}

	// The Removals hold each value that the plan removes, including one
	// that a Set of its mapping drops.
	for i := range m.plan.Removals {
		rm := &m.plan.Removals[i]

		text := "✗ Removes " + rm.Path.Value().String()
		if rm.Reason != "" {
			text += ": " + rm.Reason
		}

		removed = append(removed, escape.Line(text))
	}

	rows = append(rows, m.capped(skipped, kind.TextWarn)...)
	rows = append(rows, m.capped(removed, kind.TextError)...)

	// A plan can check the documents that it migrates, so a step that the
	// user skipped can block a file.
	if m.plan.Err != nil {
		problem := strings.Split(strings.TrimSpace(escape.Message(m.plan.Err.Error())), "\n")
		rows = append(rows, m.style(kind.TextError).Render("The plan has problems, so it does not write every file:"))
		rows = append(rows, m.capped(problem, kind.TextError)...)
	}

	text := "The diff shows what the plan writes."
	if len(m.plan.Files) == 0 {
		text = "The plan does not change a file."
	}

	return append(rows, m.style(kind.Text).Render(text))
}

// capped renders the first [maxRows] of rows in the style of k, and counts
// the rest in one more row.
func (m *Model) capped(rows []string, k kind.Kind) []string {
	style := m.style(k)
	out := make([]string, 0, min(len(rows), maxRows)+1)

	for i, row := range rows {
		if i == maxRows {
			out = append(out, style.Render(fmt.Sprintf("  and %d more", len(rows)-maxRows)))

			break
		}

		out = append(out, style.Render(row))
	}

	return out
}

// ShortHelp returns the keys that act on what the walkthrough shows. Those
// are the keys of the list of places while it is open, the keys of the
// summary at the summary, and the keys of a step otherwise. The keys of
// [WithHelpKeys] come last. With [Model.FullHelp], ShortHelp implements
// the [charm.land/bubbles/v2/help.KeyMap] interface of the help bubble.
func (m *Model) ShortHelp() []key.Binding {
	var keys []key.Binding

	km := &m.KeyMap

	// One entry stands for the two keys that move a selection.
	move := km.Up

	switch {
	case m.plan == nil:

	case m.AtSummary():
		confirm := km.Accept
		confirm.SetHelp(confirm.Help().Key, "confirm")

		keys = []key.Binding{confirm, km.Undo, km.ToggleViewMode}

		if m.picksFile() {
			move.SetHelp("↑/↓", "file")

			keys = append(keys, move)
		}

	case m.listing:
		move.SetHelp("↑/↓", "select")

		keys = []key.Binding{move, km.Toggle, km.AllOn, km.Accept, km.Skip, km.Close}

	// Skip is the only decision for a step with a problem, and a step
	// without places does not have a list to open.
	case m.step().Err != nil:
		keys = []key.Binding{km.Skip, km.Undo, km.ToggleViewMode}

	case !m.canList():
		keys = []key.Binding{km.Accept, km.Skip, km.Undo, km.ToggleViewMode}

	default:
		keys = []key.Binding{km.Accept, km.Skip, km.Undo, km.Places, km.ToggleViewMode}
	}

	return append(keys, m.cfg.helpKeys...)
}

// FullHelp returns the keys of [Model.ShortHelp] as one group.
func (m *Model) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

// help draws the keys of [Model.ShortHelp].
func (m *Model) help() string {
	base := m.style(kind.TextSubtle)

	var parts []string

	for _, k := range m.ShortHelp() {
		if k.Enabled() {
			parts = append(parts, m.style(kind.TextAccent).Render(k.Help().Key)+base.Render(" "+k.Help().Desc))
		}
	}

	// The row keeps the keys that fit the width, so a narrow walkthrough
	// still has one help row.
	row := base.Render(" ") + strings.Join(parts, base.Render(" · "))

	return base.Width(m.width).MaxHeight(1).Render(row)
}
