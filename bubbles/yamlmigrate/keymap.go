package yamlmigrate

import "charm.land/bubbles/v2/key"

// KeyMap defines the keybindings of the walkthrough.
//
// Keybindings are optional. [Model.Accept], [Model.Skip], and [Model.Undo]
// control the walkthrough from code.
//
// Use [DefaultKeyMap] to get a set of default keybindings. The walkthrough
// tests its own keys first and sends every other key to the viewport of the
// diff. The viewport scrolls on the keys of
// [go.jacobcolvin.com/niceyaml/bubbles/yamlviewport.DefaultKeyMap], except
// "space", "u", and "d".
type KeyMap struct {
	// Accept applies the current step and moves to the next. At the
	// summary it confirms the migration.
	Accept key.Binding
	// Skip leaves the current step out and moves to the next.
	Skip key.Binding
	// Undo returns to the step that the user decided last.
	Undo key.Binding
	// Places opens the list of the places of the current step.
	Places key.Binding
	// Close closes the list of places.
	Close key.Binding
	// Up selects the place before the selected one in the list. At the
	// summary of a plan of several files, it shows the file before the
	// one on display.
	Up key.Binding
	// Down selects the place after the selected one in the list. At the
	// summary of a plan of several files, it shows the file after the
	// one on display.
	Down key.Binding
	// Toggle turns the selected place of the list off or on.
	Toggle key.Binding
	// AllOn turns every place of the current step on while the list is
	// open.
	AllOn key.Binding
	// ToggleViewMode cycles through the view modes of the diff.
	ToggleViewMode key.Binding
}

// DefaultKeyMap returns a new [KeyMap] with the default keybindings.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		Accept: key.NewBinding(
			key.WithKeys("y"),
			key.WithHelp("y", "accept"),
		),
		Skip: key.NewBinding(
			key.WithKeys("n"),
			key.WithHelp("n", "skip"),
		),
		Undo: key.NewBinding(
			key.WithKeys("u"),
			key.WithHelp("u", "undo"),
		),
		Places: key.NewBinding(
			key.WithKeys("enter"),
			key.WithHelp("enter", "places"),
		),
		Close: key.NewBinding(
			key.WithKeys("esc", "enter"),
			key.WithHelp("esc", "close"),
		),
		Up: key.NewBinding(
			key.WithKeys("up", "k"),
			key.WithHelp("↑/k", "up"),
		),
		Down: key.NewBinding(
			key.WithKeys("down", "j"),
			key.WithHelp("↓/j", "down"),
		),
		Toggle: key.NewBinding(
			key.WithKeys("space", "x"),
			key.WithHelp("space", "toggle"),
		),
		AllOn: key.NewBinding(
			key.WithKeys("a"),
			key.WithHelp("a", "all on"),
		),
		ToggleViewMode: key.NewBinding(
			key.WithKeys("v"),
			key.WithHelp("v", "view"),
		),
	}
}
