// Package style maps the kinds of text in a rendering to lipgloss styles.
//
// A YAML rendering gives each kind of token, such as keys, strings,
// numbers, and punctuation, a style of its own. A [Styles] value maps each
// [kind.Kind] to the [lipgloss.Style] it renders with. The kind package
// declares the kinds and their hierarchy and does not depend on a terminal
// library. The packages that mark content, such as line and diff,
// therefore name kinds without depending on lipgloss. This package puts
// the styles behind them.
//
// A theme does not have to set every kind, because a Styles value resolves
// inheritance. A kind that is not set takes the style of its parent in the
// hierarchy. For example, [kind.LiteralNumberFloat] inherits from
// [kind.LiteralNumber], which inherits from [kind.Literal], which inherits
// from [kind.Text].
//
// # Construction
//
// [New] creates a [Styles] value that resolves inherited styles.
//
// Provide a base [lipgloss.Style] and use [Set] to override specific
// kinds:
//
//	styles := style.New(
//	    lipgloss.NewStyle().Foreground(lipgloss.Color("15")),
//	    style.Set(kind.Comment, lipgloss.NewStyle().Foreground(lipgloss.Color("8"))),
//	    style.Set(kind.LiteralNumber, lipgloss.NewStyle().Foreground(lipgloss.Color("6"))),
//	)
//
// With this configuration, [kind.LiteralNumberFloat] and
// [kind.LiteralNumberInteger] inherit the cyan foreground from
// [kind.LiteralNumber], but [kind.LiteralString] takes the white of the
// base style. [Styles.With] derives a new value with more overrides and
// resolves inheritance again. A later override of a parent thus also
// reaches the children that inherit from it.
//
// [Set] replaces the whole style of a kind, but [Update] adjusts the style
// that the kind already has. Its function takes the style that the kind
// resolves to and returns the style to set. A program thus changes one
// property of a kind under any theme and keeps the theme's colors:
//
//	italic := style.Update(kind.Comment, func(s lipgloss.Style) lipgloss.Style {
//		return s.Italic(true)
//	})
//
//	styles := theme.Charm().Styles().With(italic)
//
// A custom kind, such as one that a program names for its own overlay,
// inherits from the parent that [kind.Parent] returns for it. When a
// program names the custom kind below a predefined kind, the custom kind
// takes the style of the predefined kind under any theme. It does not need
// a color of its own. To name such a kind, join the names with a '.', as
// [kind.Kind.Child] does:
//
//	const match = kind.GenericHighlight + ".match"
//
//	p := printer.New(printer.WithStyles(theme.Charm()))
//
// A [Set] on the custom kind replaces the inherited style, and an [Update]
// adjusts it. A custom kind without a '.' in its name, such as
// kind.Kind("match"), inherits from [kind.Text].
//
// # Surface
//
// A theme usually draws all of its text on one background, its surface.
// [WithSurface] sets that color, and a [Styles] value holds it separately
// from the style of each kind. The surface becomes the background of every
// kind whose own style does not set one. Kinds that paint a fill of their
// own, such as highlights, headings, and error marks, keep their fill.
// [Styles.Surface] returns the color.
//
// A program can therefore remove the surface of a theme. The theme then
// draws on the terminal's own background and keeps each fill:
//
//	plain := theme.Charm().Styles().With(style.WithSurface(nil))
//
// Each theme picks its colors for its own surface. On a terminal
// background of another color, some of its text might be hard to read.
//
// For a kind that takes the surface, [Styles.Style] returns a style with
// the surface as its background. When a program adjusts that style and
// passes it to [Set], the kind gets the surface as a fill of its own. The
// kind then keeps that fill when the surface changes. [Update] passes its
// function the style without the surface, so the adjusted kind still takes
// whichever surface the value has.
//
// [Default] does not set a surface, so it suits output that a program
// prints inline. It takes whether the terminal's background is dark and
// returns a palette whose text reads on that background:
//
//	isDark := lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
//	styles := style.Default(isDark)
//
// # Themes
//
// The [go.jacobcolvin.com/niceyaml/style/theme] subpackage provides
// predefined themes, such as Monokai, Dracula, and Catppuccin. A program
// finds a theme by name and gets [Styles] with the colors of that theme.
// [go.jacobcolvin.com/niceyaml/style/theme.FromColors] builds a custom
// theme from a few colors. It derives other kinds, such as the diff lines,
// the error marks, and the highlights, from those colors. A
// [go.jacobcolvin.com/niceyaml/style/theme.Palette] decodes such a theme
// from a file.
//
// # Style Strings
//
// [Parse] and [MustParse] decode Pygments-style strings into
// [lipgloss.Style] values, and [Encode] writes a style as such a string.
// Syntax highlighting configurations and theme files commonly use this
// format.
//
// A Pygments-style string holds space-separated tokens, and [Parse]
// applies them left to right. A later foreground color replaces an earlier
// one, and a later background color does the same. A no* keyword clears
// the attribute only when it follows the keyword that set it. The string
// "bold nobold" thus leaves bold off, and "nobold bold" turns it on.
//
// Colors use hex format:
//
//   - #rrggbb sets the foreground color, such as #ff0000 for red.
//   - #rgb sets the foreground color in short form, such as #f00 for red.
//   - bg:#rrggbb and bg:#rgb set the background color.
//
// Modifiers set and clear text attributes:
//
//   - bold and nobold turn bold text on and off.
//   - italic and noitalic turn italic text on and off.
//   - underline and nounderline turn underlined text on and off.
//
// For Pygments compatibility, [Parse] accepts and ignores the noinherit
// token and a border color, such as border:#rrggbb. For a malformed border
// color, it returns an error that wraps [ErrInvalidColor].
//
// [ParseColor] reads one color in the same form, for a color that a
// program reads on its own, such as a field of a config file.
//
// Example usage:
//
//	// A simple foreground color:
//	red, err := style.Parse("#ff0000")
//
//	// Bold text with a specific color:
//	keyword, err := style.Parse("bold #c678dd")
//
//	// A foreground color and a background color:
//	full, err := style.Parse("#abb2bf bg:#282c34")
//
//	// For package-level variables, use MustParse:
//	var keywordStyle = style.MustParse("bold #c678dd")
//
//	// To convert a style back to a string:
//	s := style.Encode(keyword) // "bold #c678dd"
package style
