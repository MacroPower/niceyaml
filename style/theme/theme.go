package theme

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"charm.land/tone"

	"go.jacobcolvin.com/niceyaml/style"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

// Mode is the background a theme targets. Its text form is "light" or
// "dark", so a Mode decodes from a YAML or JSON string, and [flag.TextVar]
// reads one from a flag.
//
// The zero Mode is unset and names neither background. A decoder calls
// [Mode.UnmarshalText] neither for a missing value nor for a plain null,
// so a Mode that a file leaves out remains unset. For a YAML null with an
// anchor or a tag, the decoder does call the method, which rejects that
// null. [Palette.Theme], [FromColors], and [Derive] reject an unset Mode
// with [ErrUnknownMode]. [New] does not check the Mode it gets.
//
// A type that holds a Mode reads text. A niceyaml decode into such a type
// counts the text that the aliases of the decoded value write out against
// the alias limit. It also counts the text that it writes for the aliases
// of each Mode against the document byte limit and the depth limit. The
// Decoding section of [go.jacobcolvin.com/niceyaml] describes both counts.
// A config loader whose documents repeat large anchors decodes the mode as
// a string and calls [Mode.UnmarshalText] itself.
type Mode int

// Background modes.
const (
	// Light marks themes that target light backgrounds.
	Light Mode = iota + 1
	// Dark marks themes that target dark backgrounds.
	Dark
)

// String returns "light" for [Light] and "dark" for [Dark]. For any other
// value, it returns the value in the form Mode(3). The zero Mode thus
// prints as Mode(0).
func (m Mode) String() string {
	switch m {
	case Light:
		return "light"
	case Dark:
		return "dark"
	}

	return fmt.Sprintf("Mode(%d)", int(m))
}

// MarshalText returns the name that [Mode.String] returns. For a value
// other than [Light] and [Dark], such as the zero Mode, it returns an
// error that wraps [ErrUnknownMode].
func (m Mode) MarshalText() ([]byte, error) {
	err := m.check()
	if err != nil {
		return nil, err
	}

	return []byte(m.String()), nil
}

// UnmarshalText sets m from the name "light" or "dark". For any other
// text, it returns an error that wraps [ErrUnknownMode] and does not
// change m.
func (m *Mode) UnmarshalText(text []byte) error {
	switch string(text) {
	case "light":
		*m = Light
	case "dark":
		*m = Dark
	default:
		return fmt.Errorf("%w %q, want light or dark", ErrUnknownMode, text)
	}

	return nil
}

// check returns an error that wraps [ErrUnknownMode] when m is neither
// [Light] nor [Dark].
func (m Mode) check() error {
	switch m {
	case Light, Dark:
		return nil
	case 0:
		return fmt.Errorf("%w: mode is unset", ErrUnknownMode)
	}

	return fmt.Errorf("%w: %d", ErrUnknownMode, int(m))
}

// Theme is a named color theme with its mode and a lazily built
// [style.Styles]. [Theme.Style] resolves one kind from those styles, so a
// Theme is a [style.Styler], which functions such as
// [go.jacobcolvin.com/niceyaml/printer.WithStyles] take.
//
// Find one by name with [Catalog.Get], or list them all with
// [Catalog.All]. Create custom themes with [Palette.Theme], [FromColors],
// or [New] and add them to a catalog with [Catalog.With]. [Theme.With]
// adjusts the styles of a theme and keeps its name and mode.
type Theme struct {
	// The memoized builder for the [style.Styles]. The first call builds
	// them, and copies of the Theme share the result. It is nil for the
	// zero value.
	styles func() style.Styles
	// Name is the kebab-case identifier for the theme, such as "monokai"
	// or "dracula".
	Name string
	// Mode is the background the theme targets, light or dark. The zero
	// Theme holds the unset [Mode].
	Mode Mode
}

// New creates a new [Theme] whose [Theme.Styles] calls build on its first
// call and returns the same value on every later one. A nil build gives a
// Theme whose Styles returns a zero [style.Styles].
//
// New keeps mode as it is, so a mode other than [Light] and [Dark] gives a
// Theme that [Catalog.Mode] lists for neither background.
//
// The theme styles only the kinds that build sets, and every other kind
// takes the style of its closest set ancestor. [FromColors] derives the
// kinds that a renderer paints, such as the diff lines and the highlights,
// from a few colors instead.
func New(name string, mode Mode, build func() style.Styles) Theme {
	t := Theme{Name: name, Mode: mode}
	if build != nil {
		t.styles = sync.OnceValue(build)
	}

	return t
}

// Styles returns the [style.Styles] for the theme. The first call builds
// it. Every later call, on this value or a copy of it, returns the same
// result. The zero Theme returns a zero [style.Styles].
func (t Theme) Styles() style.Styles {
	if t.styles == nil {
		return style.Styles{}
	}

	return t.styles()
}

// With returns a [Theme] with the Name and Mode of t, whose styles are
// those of t with opts applied as [style.Styles.With] applies them. The
// returned Theme builds its styles on its first call to [Theme.Styles], so
// With does not build the styles of t. With does not change t.
//
// With [style.Update], a program adjusts a theme relative to its own
// colors:
//
//	mine := t.With(style.Update(kind.Comment, func(s lipgloss.Style) lipgloss.Style {
//		return s.Italic(true)
//	}))
//
// The returned Theme has the name of t, so [Catalog.With] puts it in the
// place of t in a catalog that holds t. To list both themes, set another
// Name on the returned one. The zero Theme applies opts to a zero
// [style.Styles].
func (t Theme) With(opts ...style.Option) Theme {
	opts = slices.Clone(opts)

	return New(t.Name, t.Mode, func() style.Styles {
		return t.Styles().With(opts...)
	})
}

// Style returns the [lipgloss.Style] for st from [Theme.Styles]. A Theme
// is thus a [style.Styler], which functions such as
// [go.jacobcolvin.com/niceyaml/printer.WithStyles] take. The zero Theme
// returns an empty style for every kind.
func (t Theme) Style(st kind.Kind) lipgloss.Style {
	return t.Styles().Style(st)
}

var (
	// ErrUnknownMode reports text or a [Mode] value that names neither
	// [Light] nor [Dark]. The unset zero Mode is such a value.
	ErrUnknownMode = errors.New("unknown mode")

	// The themes that [Charm] and [CharmLight] return. The copies of a
	// Theme share its styles, so each theme builds them one time.
	charm = New("charm", Dark, func() style.Styles {
		return style.Default(true).With(style.WithSurface(tone.Pepper))
	})
	charmLight = New("charm-light", Light, func() style.Styles {
		return style.Default(false).With(style.WithSurface(tone.Salt))
	})

	// The catalog that [Builtin] returns, with a theme for each entry of
	// palettes and the two charm themes.
	builtin = func() Catalog {
		themes := make([]Theme, 0, len(palettes)+2)
		for name, p := range palettes {
			themes = append(themes, fromColors(name, p.unchecked(), p.Tokens))
		}

		themes = append(themes, charm, charmLight)

		slices.SortFunc(themes, func(a, b Theme) int {
			return strings.Compare(a.Name, b.Name)
		})

		return Catalog{}.With(themes...)
	}()
)

// Charm returns the theme of CharmTone colors for a dark background. It
// paints the dark palette of [style.Default] on a Pepper surface. The
// styles from [style.Default] do not have a surface. The catalog of
// [Builtin] lists the theme under the name "charm".
func Charm() Theme {
	return charm
}

// CharmLight returns the theme of CharmTone colors for a light background.
// It paints the light palette of [style.Default] on a Salt surface. The
// styles from [style.Default] do not have a surface. The catalog of
// [Builtin] lists the theme under the name "charm-light".
func CharmLight() Theme {
	return charmLight
}

// Catalog is an ordered set of [Theme] values, one per name.
//
// A Catalog never changes after construction. [Catalog.With] returns a new
// Catalog that holds more themes and does not change the receiver. A
// program therefore builds one at startup and shares it with every picker
// and printer that needs it. The zero Catalog is empty.
//
// Create instances with [Builtin], or from the zero value with
// [Catalog.With].
type Catalog struct {
	index  map[string]int
	themes []Theme
}

// Builtin returns the [Catalog] of every theme this package ships, in name
// order. Add to it with [Catalog.With]:
//
//	catalog := theme.Builtin().With(theme.MustFromColors("corp", corpColors, corpTokens))
func Builtin() Catalog {
	return builtin
}

// With returns a [Catalog] that holds the themes of the receiver and then
// the given ones. A theme whose name the receiver already holds replaces
// that entry in place, and With appends one with a new name. A program
// thus shadows a built-in theme by adding one of the same name. When
// several given themes share a name, the last one wins. With does not
// change the receiver.
func (c Catalog) With(themes ...Theme) Catalog {
	out := Catalog{
		index:  make(map[string]int, len(c.themes)+len(themes)),
		themes: make([]Theme, 0, len(c.themes)+len(themes)),
	}

	maps.Copy(out.index, c.index)

	out.themes = append(out.themes, c.themes...)

	for _, t := range themes {
		if i, ok := out.index[t.Name]; ok {
			out.themes[i] = t

			continue
		}

		out.index[t.Name] = len(out.themes)
		out.themes = append(out.themes, t)
	}

	return out
}

// Get returns the [Theme] held under name. The boolean reports whether the
// catalog holds one.
func (c Catalog) Get(name string) (Theme, bool) {
	i, ok := c.index[name]
	if !ok {
		return Theme{}, false
	}

	return c.themes[i], true
}

// All returns every [Theme] in the [Catalog], in order. The slice is a
// copy, so reordering it does not change the catalog.
func (c Catalog) All() []Theme {
	return slices.Clone(c.themes)
}

// Mode returns the [Catalog] of the themes that target mode, in the order
// the receiver holds them. A picker uses it to list the themes for one
// background:
//
//	for _, t := range theme.Builtin().Mode(theme.Dark).All() {
//		fmt.Println(t.Name)
//	}
func (c Catalog) Mode(mode Mode) Catalog {
	matches := make([]Theme, 0, len(c.themes))

	for _, t := range c.themes {
		if t.Mode == mode {
			matches = append(matches, t)
		}
	}

	if len(matches) == 0 {
		return Catalog{}
	}

	return Catalog{}.With(matches...)
}

// Len returns the number of themes in the [Catalog].
func (c Catalog) Len() int {
	return len(c.themes)
}
