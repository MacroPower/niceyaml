package yamlmigrate

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"charm.land/bubbles/v2/key"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml/bubbles/yamlviewport"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

// skippedText names a skipped step and a place that the user turned off.
const skippedText = "skipped"

// Option configures a [Model].
//
// Available options:
//   - [WithContext]
//   - [WithHelpKeys]
//   - [WithPrinter]
//   - [WithTitle]
type Option func(*config)

// config holds the settings of a [Model].
type config struct {
	//nolint:containedctx // Bubble Tea calls Update without a context.
	ctx      context.Context
	printer  *printer.Printer
	title    string
	helpKeys []key.Binding
}

// WithContext is an [Option] that sets the context of each call of
// [Planner.Plan]. The default is [context.Background].
func WithContext(ctx context.Context) Option {
	return func(c *config) {
		c.ctx = ctx
	}
}

// WithHelpKeys is an [Option] that lists keys in the help row after the
// keys of the walkthrough. The parent handles these keys itself, such as
// the key that quits the program.
func WithHelpKeys(keys ...key.Binding) Option {
	return func(c *config) {
		c.helpKeys = append(c.helpKeys, keys...)
	}
}

// WithPrinter is an [Option] that sets the printer of the diff. The frame
// around the diff takes its styles from the same printer. The default
// printer renders with the theme from
// [go.jacobcolvin.com/niceyaml/style/theme.Charm] inside the box of
// [printer.WithBox].
func WithPrinter(p *printer.Printer) Option {
	return func(c *config) {
		c.printer = p
	}
}

// WithTitle is an [Option] that sets the text at the start of the title
// row, before the name of the file on display, such as "v1 to v2".
func WithTitle(title string) Option {
	return func(c *config) {
		c.title = title
	}
}

// Status is what the user decided for a step, as an [Outcome] reports it.
type Status int

const (
	// StatusAccepted is a step that the user accepted with every place
	// on.
	StatusAccepted Status = iota
	// StatusPartial is a step that the user accepted with some places off
	// and at least one place on.
	StatusPartial
	// StatusSkipped is a step that the plan leaves out. The user skipped
	// it, or accepted it when it did not change a place.
	StatusSkipped
)

// String returns "accepted" for [StatusAccepted], "partial" for
// [StatusPartial], "skipped" for [StatusSkipped], and "Status(n)" for any
// other value n.
func (s Status) String() string {
	switch s {
	case StatusAccepted:
		return "accepted"
	case StatusPartial:
		return "partial"
	case StatusSkipped:
		return skippedText
	default:
		return fmt.Sprintf("Status(%d)", int(s))
	}
}

// Outcome is what the user decided for one step, as [Model.Outcomes]
// returns it.
type Outcome struct {
	// Step is the [PlanStep.ID] of the step.
	Step string
	// Title is the title of the step, or its path when it does not have a
	// title.
	Title string
	// Status is what the user decided.
	Status Status
	// Places counts the places that the step changes when every place is
	// on.
	Places int
	// Changed counts the places that the plan changes. It is 0 for a
	// skipped step.
	Changed int
}

// saying is the title and the reason that the calls of a step gave it.
type saying struct {
	title, reason string
}

// decision is one step that the user decided, with the places that the
// user turned off.
type decision struct {
	off []int
	out Outcome
}

// Model is the Bubble Tea model of the migration walkthrough. Create
// instances with [New].
//
// A zero Model does not have a planner or a printer, so construct every
// Model with New. [Model.Update] returns a changed copy. Methods such as
// [Model.Accept] and [Model.SetWidth] change the Model that they run on.
type Model struct {
	planner Planner
	// The error of the last call of the planner, or nil.
	planErr error
	// The plan of the decisions of the user, with every step that the
	// user did not decide yet and every place of the current step that is
	// on.
	plan *Plan
	// The marks of the current step.
	marks *marks
	// The index of each place of the current step that the user turned
	// off.
	off map[int]bool
	// The last title and reason that a plan gave each step, by the ID of
	// the step.
	said map[string]saying
	// The skips that the last call of the planner took. The walkthrough
	// keeps the plan of that call until the skips change.
	planned []Skip
	cfg     config
	// KeyMap contains the keybindings of the walkthrough.
	KeyMap KeyMap
	// The ID of the current step, or "" at the summary and without a plan.
	curID string
	// Each step that the user decided, in the order of the decisions.
	decided []decision
	// The places of the current step, as the plan with every place on
	// reports them.
	places   []place
	viewport yamlviewport.Model
	// The index of the current step in the steps of the plan, which is
	// their number at the summary.
	cur int
	// The place that the list of places selects, and the file that the
	// summary shows.
	sel, file     int
	width, height int
	// Whether the card lists the places of the step.
	listing bool
	// Whether the user accepted the summary.
	confirmed bool
}

// New creates a new [Model] that walks the user through the steps of the
// plans of planner. It plans the whole migration and opens on the first
// step that needs a decision, or on the summary when no step needs one.
func New(planner Planner, opts ...Option) Model {
	cfg := config{ctx: context.Background()}
	for _, opt := range opts {
		opt(&cfg)
	}

	if cfg.printer == nil {
		cfg.printer = printer.New(printer.WithStyles(theme.Charm()), printer.WithBox(true))
	}

	m := Model{
		KeyMap:   DefaultKeyMap(),
		cfg:      cfg,
		planner:  planner,
		said:     map[string]saying{},
		viewport: yamlviewport.New(yamlviewport.WithPrinter(cfg.printer)),
	}

	// The walkthrough takes "space" and "u" for its own actions. The
	// viewport also ignores "d", so both of its keys for half a page take
	// ctrl. The viewport shows one pair of revisions and does not have a
	// search term, so it does not need the keys that step through either.
	km := &m.viewport.KeyMap
	km.PageDown.SetKeys("pgdown", "f")
	km.HalfPageUp.SetKeys("ctrl+u")
	km.HalfPageDown.SetKeys("ctrl+d")

	for _, b := range []*key.Binding{
		&km.SearchNext, &km.SearchPrevious, &km.NextRevision, &km.PreviousRevision,
		&km.ToggleDiffMode, &km.ToggleViewMode,
	} {
		b.SetEnabled(false)
	}

	m.open()

	return m
}

// Plan returns the plan of the decisions of the user, or nil when the
// planner failed. The plan runs each step that the user did not decide
// yet. After [Model.Confirmed] reports true, it is the plan that the user
// confirmed, and the parent writes the After of each of its files that is
// not Blocked. A caller must not change the plan.
func (m *Model) Plan() *Plan {
	return m.plan
}

// Err returns the error of the last call of [Planner.Plan], or nil. The
// walkthrough shows it in place of the steps.
func (m *Model) Err() error {
	return m.planErr
}

// Skips returns what the user turned down, as the walkthrough passes it to
// [Planner.Plan]. The Skips hold each step that the user skipped. They
// also hold the places that the user turned off in each accepted step and
// in the current step.
func (m *Model) Skips() []Skip {
	var skips []Skip

	for _, d := range m.decided {
		switch {
		case d.out.Status == StatusSkipped:
			skips = append(skips, Skip{Step: d.out.Step})
		case len(d.off) > 0:
			skips = append(skips, Skip{Step: d.out.Step, Places: slices.Clone(d.off)})
		}
	}

	if len(m.off) > 0 {
		skips = append(skips, Skip{Step: m.curID, Places: slices.Sorted(maps.Keys(m.off))})
	}

	return skips
}

// Outcomes returns the outcome of each step that the user decided, in the
// order of the decisions.
func (m *Model) Outcomes() []Outcome {
	outs := make([]Outcome, len(m.decided))
	for i, d := range m.decided {
		outs[i] = d.out
	}

	return outs
}

// StepIndex returns the index of the current step among the steps of the
// plan, which is [Model.StepCount] at the summary.
func (m *Model) StepIndex() int {
	return m.cur
}

// StepCount returns the number of steps of the plan. The plan of a
// [RegistryPlanner] does not hold the steps of a document after one that
// fails, so the number can grow when the user skips that step.
func (m *Model) StepCount() int {
	if m.plan == nil {
		return 0
	}

	return len(m.plan.Steps)
}

// AtSummary reports whether the walkthrough shows the summary of the
// migration. It does so after the user decided each step of the plan that
// needs a decision.
func (m *Model) AtSummary() bool {
	return m.plan != nil && m.cur == len(m.plan.Steps)
}

// Confirmed reports whether the user accepted the summary. A parent tests
// it after each [Model.Update], then writes the plan and quits.
func (m *Model) Confirmed() bool {
	return m.confirmed
}

// DiffStats returns the number of added and removed lines in the diff on
// display: the diff of the current step, or the diff of one file at the
// summary.
func (m *Model) DiffStats() diff.Stats {
	return m.viewport.DiffStats()
}

// Width returns the width of the walkthrough in cells.
func (m *Model) Width() int {
	return m.width
}

// Height returns the height of the walkthrough in rows.
func (m *Model) Height() int {
	return m.height
}

// SetWidth sets the width of the walkthrough in cells.
func (m *Model) SetWidth(w int) {
	m.width = max(0, w)
	m.layout()
}

// SetHeight sets the height of the walkthrough in rows.
func (m *Model) SetHeight(h int) {
	m.height = max(0, h)
	m.layout()
}

// Accept keeps the current step in the plan, without the places that are
// off, and moves to the next step that needs a decision. For a step that
// has a problem, Accept does nothing. At the summary, it confirms the
// migration, as [Model.Confirmed] then reports.
func (m *Model) Accept() {
	switch {
	case m.plan == nil:
	case m.AtSummary():
		m.confirmed = true
	case m.step().Err == nil:
		m.decide(true)
	}
}

// Skip leaves the current step out of the plan and moves to the next step
// that needs a decision. At the summary, Skip does nothing.
func (m *Model) Skip() {
	if m.plan != nil && !m.AtSummary() {
		m.decide(false)
	}
}

// Undo returns to the step that the user decided last and drops its
// outcome, so the user decides that step again. Every place of the step is
// then on. Before the first decision, Undo does nothing.
func (m *Model) Undo() {
	if len(m.decided) == 0 {
		return
	}

	m.decided = m.decided[:len(m.decided)-1]
	m.confirmed = false
	m.open()
}

// step returns the current step. The caller checks that the walkthrough
// has a plan and is not at the summary.
func (m *Model) step() *PlanStep {
	return &m.plan.Steps[m.cur]
}

// open plans the migration with every place of the next step on, and shows
// that step or the summary.
func (m *Model) open() {
	m.off, m.sel, m.file, m.listing = nil, 0, 0, false
	m.curID = ""
	m.replan()

	m.places = nil
	if m.plan != nil && !m.AtSummary() {
		m.places = placesOf(m.step())
	}

	m.show()
}

// replan plans the migration without what the user turned down, and finds
// the current step. When curID names a step, that step remains the current
// one. Otherwise, replan takes the first step that the user did not decide
// and that needs a decision.
func (m *Model) replan() {
	was := m.curID

	// A planner plans the same migration for the same skips, so an accept
	// of a whole step does not need another plan.
	if skips := m.Skips(); m.plan == nil || !slices.EqualFunc(skips, m.planned, Skip.equal) {
		m.plan, m.planErr = m.planner.Plan(m.cfg.ctx, skips)
		m.planned = skips
		m.remember()
	}

	m.cur, m.curID = 0, ""

	if m.plan == nil {
		return
	}

	decided := make(map[string]bool, len(m.decided))
	for _, d := range m.decided {
		decided[d.out.Step] = true
	}

	m.cur = len(m.plan.Steps)

	for i := range m.plan.Steps {
		s := &m.plan.Steps[i]

		// A step that does not change its text does not need a decision,
		// so the walkthrough passes over it. The step that the walkthrough
		// shows remains the current one, even with each of its places off.
		if decided[s.ID] || (s.ID != was && len(s.Ops) == 0 && s.Err == nil) {
			continue
		}

		if was == "" || s.ID == was {
			m.cur, m.curID = i, s.ID

			break
		}
	}
}

// remember gives each step of the plan that did not name itself the title
// and the reason of an earlier plan. The calls of a step name it, so a
// step that the plan leaves out comes without them. So does a step whose
// path does not select a place because the plan leaves out an earlier
// step.
func (m *Model) remember() {
	if m.plan == nil {
		return
	}

	for i := range m.plan.Steps {
		s := &m.plan.Steps[i]

		if s.Title != "" || s.Reason != "" {
			m.said[s.ID] = saying{title: s.Title, reason: s.Reason}

			continue
		}

		s.Title, s.Reason = m.said[s.ID].title, m.said[s.ID].reason
	}
}

// show puts the diff of the current step in the viewport, with the marks
// of the step. At the summary it shows the diff of one file of the plan.
func (m *Model) show() {
	m.marks = nil

	switch {
	case m.plan == nil:
		m.viewport.ClearRevisions()

	case m.AtSummary():
		m.file = max(0, min(m.file, len(m.plan.Files)-1))

		if len(m.plan.Files) == 0 {
			m.viewport.ClearRevisions()

			break
		}

		// A Source is a revision, so the viewport takes the two Sources of
		// a file as they are.
		f := &m.plan.Files[m.file]
		m.viewport.SetRevisions(f.Before, f.After)

	default:
		// The viewport takes a view that carries marks through
		// NewRevision. At the second revision, the viewport shows the diff
		// of the two. Each line of the diff keeps the marks that it has in
		// its revision.
		m.marks = mark(m.cfg.ctx, m.step(), m.places, m.off)
		m.viewport.SetRevisions(
			yamlviewport.NewRevision("before", m.marks.beforeView),
			yamlviewport.NewRevision("after", m.marks.afterView),
		)
	}

	m.layout()
	m.reveal()
}

// reveal scrolls the diff to the selected place.
func (m *Model) reveal() {
	if m.marks == nil || len(m.places) == 0 {
		return
	}

	rev, ln, ok := m.marks.reveal(&m.places[m.sel], m.off[m.places[m.sel].index])
	if !ok {
		return
	}

	// The Reveal of the start of a line keeps the view at the first
	// column.
	m.viewport.Reveal(yamlviewport.Hit{Revision: rev, Position: position.New(ln, 0)})
}

// decide records the current step as accepted or skipped and opens the
// next one.
func (m *Model) decide(accept bool) {
	s := m.step()
	changed := len(m.places) - len(m.off)
	d := decision{out: Outcome{Step: s.ID, Title: s.title(), Status: StatusSkipped, Places: len(m.places)}}

	// An accepted step that does not change a place leaves the text as a
	// skipped step does, so its status is StatusSkipped.
	if accept && changed > 0 {
		d.out.Status, d.out.Changed = StatusAccepted, changed

		if len(m.off) > 0 {
			d.out.Status = StatusPartial
			d.off = slices.Sorted(maps.Keys(m.off))
		}
	}

	// A copy of the Model shares the array of the slice, so the append
	// writes to a new array.
	m.decided = append(slices.Clip(m.decided), d)
	m.open()
}

// toggle turns the selected place off or on and plans again.
func (m *Model) toggle() {
	i := m.places[m.sel].index

	// A copy of the Model shares the map, so toggle changes a clone.
	off := maps.Clone(m.off)
	if off == nil {
		off = map[int]bool{}
	}

	if off[i] {
		delete(off, i)
	} else {
		off[i] = true
	}

	m.off = off
	m.replan()
	m.show()
}

// Init implements the Init method of a Bubble Tea component. It returns
// nil, because the walkthrough does not start a command.
//
//nolint:gocritic // hugeParam: value receivers match the Bubbles convention.
func (m Model) Init() tea.Cmd {
	return nil
}

// Update handles a message and returns the updated [Model]. It runs the
// action of a key of [KeyMap] and sends every other message to the viewport
// of the diff. The viewport scrolls on its own keys and on the mouse wheel.
//
// The walkthrough is a component in the Bubbles convention. The parent
// sizes it with [Model.SetWidth] and [Model.SetHeight], forwards its
// messages to Update, and stores the Model that Update returns.
//
//nolint:gocritic // hugeParam: value receivers match the Bubbles convention.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if msg, ok := msg.(tea.KeyPressMsg); ok && m.updateKey(msg) {
		m.layout()

		return m, nil
	}

	var cmd tea.Cmd

	m.viewport, cmd = m.viewport.Update(msg)

	return m, cmd
}

// updateKey runs the action of a key of the walkthrough. It reports false
// for any other key, and Update then sends that key to the viewport.
func (m *Model) updateKey(msg tea.KeyPressMsg) bool {
	if m.listing && m.updateListKey(msg) {
		return true
	}

	if m.picksFile() && m.updateFileKey(msg) {
		return true
	}

	switch {
	case key.Matches(msg, m.KeyMap.Accept):
		m.Accept()
	case key.Matches(msg, m.KeyMap.Skip):
		m.Skip()
	case key.Matches(msg, m.KeyMap.Undo):
		m.Undo()
	case key.Matches(msg, m.KeyMap.ToggleViewMode):
		m.viewport.ToggleViewMode()
	case key.Matches(msg, m.KeyMap.Places) && m.canList():
		m.listing = true
		m.layout()
		m.reveal()

	default:
		return false
	}

	return true
}

// canList reports whether the current step has places to list.
func (m *Model) canList() bool {
	return m.marks != nil && len(m.places) > 0
}

// picksFile reports whether the summary has more than one file, so the
// user picks the file whose diff it shows.
func (m *Model) picksFile() bool {
	return m.AtSummary() && len(m.plan.Files) > 1
}

// updateListKey runs the action of a key of the list of places. It reports
// false for any other key.
func (m *Model) updateListKey(msg tea.KeyPressMsg) bool {
	switch {
	case key.Matches(msg, m.KeyMap.Close):
		m.listing = false
	case key.Matches(msg, m.KeyMap.Up):
		m.sel = max(0, m.sel-1)
		m.reveal()

	case key.Matches(msg, m.KeyMap.Down):
		m.sel = min(len(m.places)-1, m.sel+1)
		m.reveal()

	case key.Matches(msg, m.KeyMap.Toggle):
		m.toggle()
	case key.Matches(msg, m.KeyMap.AllOn):
		m.off = nil
		m.replan()
		m.show()

	default:
		return false
	}

	return true
}

// updateFileKey runs the action of a key that picks the file of the
// summary. It reports false for any other key.
func (m *Model) updateFileKey(msg tea.KeyPressMsg) bool {
	switch {
	case key.Matches(msg, m.KeyMap.Up):
		m.file = max(0, m.file-1)
	case key.Matches(msg, m.KeyMap.Down):
		m.file = min(len(m.plan.Files)-1, m.file+1)
	default:
		return false
	}

	m.show()

	return true
}
