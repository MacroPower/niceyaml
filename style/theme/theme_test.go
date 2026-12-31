package theme_test

import (
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"slices"
	"sync/atomic"
	"testing"

	"charm.land/lipgloss/v2"
	"charm.land/tone"
	"github.com/charmbracelet/colorprofile"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/colors"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style"
	"go.jacobcolvin.com/niceyaml/style/kind"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

func TestMode_String(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want string
		mode theme.Mode
	}{
		"light":        {mode: theme.Light, want: "light"},
		"dark":         {mode: theme.Dark, want: "dark"},
		"unset":        {mode: theme.Mode(0), want: "Mode(0)"},
		"out of range": {mode: theme.Mode(3), want: "Mode(3)"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.mode.String())
		})
	}
}

func TestMode_MarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		want string
		mode theme.Mode
	}{
		"light":        {mode: theme.Light, want: "light"},
		"dark":         {mode: theme.Dark, want: "dark"},
		"unset":        {mode: theme.Mode(0), err: theme.ErrUnknownMode},
		"out of range": {mode: theme.Mode(3), err: theme.ErrUnknownMode},
		"negative":     {mode: theme.Mode(-1), err: theme.ErrUnknownMode},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.mode.MarshalText()
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

func TestMode_UnmarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		text string
		want theme.Mode
	}{
		"light":            {text: "light", want: theme.Light},
		"dark":             {text: "dark", want: theme.Dark},
		"capitalized name": {text: "Dark", err: theme.ErrUnknownMode},
		"unknown name":     {text: "dusk", err: theme.ErrUnknownMode},
		"number":           {text: "1", err: theme.ErrUnknownMode},
		"empty":            {text: "", err: theme.ErrUnknownMode},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The Mode starts with a value that no text names, so a case
			// with an error shows that UnmarshalText does not change it.
			got := theme.Mode(3)

			err := got.UnmarshalText([]byte(tc.text))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorContains(t, err, fmt.Sprintf("%q", tc.text))
				assert.Equal(t, theme.Mode(3), got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestMode_Encoding(t *testing.T) {
	t.Parallel()

	// A Mode reads and writes its name through any decoder that honors the
	// text methods.
	t.Run("JSON round trip", func(t *testing.T) {
		t.Parallel()

		var got struct {
			Mode theme.Mode `json:"mode"`
		}

		require.NoError(t, json.Unmarshal([]byte(`{"mode":"dark"}`), &got))
		assert.Equal(t, theme.Dark, got.Mode)

		out, err := json.Marshal(got)
		require.NoError(t, err)
		assert.JSONEq(t, `{"mode":"dark"}`, string(out))
	})

	t.Run("YAML document", func(t *testing.T) {
		t.Parallel()

		type file struct {
			Mode theme.Mode `yaml:"mode"`
		}

		source := niceyaml.NewSourceFromString("mode: dusk\n", niceyaml.WithName("theme.yaml"))

		_, err := source.Decode[file](t.Context())
		require.ErrorIs(t, err, theme.ErrUnknownMode)
		assert.Equal(t, "$.mode", yamltest.PathOf(t, yamltest.RequireError(t, err)).String())
	})

	// A decoder does not call UnmarshalText for a JSON null, so the Mode
	// keeps its value.
	t.Run("null", func(t *testing.T) {
		t.Parallel()

		got := struct {
			Mode theme.Mode `json:"mode"`
		}{Mode: theme.Dark}

		require.NoError(t, json.Unmarshal([]byte(`{"mode":null}`), &got))
		assert.Equal(t, theme.Dark, got.Mode)
	})

	// The decode of a file without a mode, or with a null for it, leaves a
	// zero Mode unset. The unset Mode names neither background.
	t.Run("missing mode stays unset", func(t *testing.T) {
		t.Parallel()

		type file struct {
			Mode theme.Mode `yaml:"mode"`
		}

		for _, text := range []string{"mode: ~\n", "mode:\n", "name: fika\n"} {
			decoded, err := niceyaml.NewSourceFromString(text).Decode[file](t.Context())
			require.NoError(t, err)
			assert.NotEqual(t, theme.Light, decoded.Mode, text)
			assert.NotEqual(t, theme.Dark, decoded.Mode, text)

			_, err = decoded.Mode.MarshalText()
			require.ErrorIs(t, err, theme.ErrUnknownMode, text)
		}
	})

	// The decoder calls UnmarshalText for a null with an anchor or a tag,
	// and the method rejects the text of that null.
	t.Run("null with a property is rejected", func(t *testing.T) {
		t.Parallel()

		type file struct {
			Mode theme.Mode `yaml:"mode"`
		}

		for _, text := range []string{"mode: &a ~\n", "mode: &a\n", "mode: !t ~\n", "mode: !!null ~\n"} {
			_, err := niceyaml.NewSourceFromString(text).Decode[file](t.Context())
			require.ErrorIs(t, err, theme.ErrUnknownMode, text)
		}
	})
}

func TestNew_NilBuild(t *testing.T) {
	t.Parallel()

	th := theme.New("test-nil-build", theme.Dark, nil)

	assert.Equal(t, "test-nil-build", th.Name)
	assert.Equal(t, theme.Dark, th.Mode)
	assert.Equal(t, style.Styles{}, th.Styles())

	got, ok := theme.Catalog{}.With(th).Get("test-nil-build")
	require.True(t, ok)
	assert.Equal(t, style.Styles{}, got.Styles())
}

func TestCharm(t *testing.T) {
	t.Parallel()

	// Each charm theme paints one palette of the default styles on a
	// surface. The default styles do not have one.
	tcs := map[string]struct {
		surface color.Color
		theme   theme.Theme
		name    string
		mode    theme.Mode
		isDark  bool
	}{
		"Charm()": {
			theme:   theme.Charm(),
			name:    "charm",
			mode:    theme.Dark,
			isDark:  true,
			surface: tone.Pepper,
		},
		"CharmLight()": {
			theme:   theme.CharmLight(),
			name:    "charm-light",
			mode:    theme.Light,
			isDark:  false,
			surface: tone.Salt,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.name, tc.theme.Name)
			assert.Equal(t, tc.mode, tc.theme.Mode)

			assert.Equal(t, style.Default(tc.isDark).With(style.WithSurface(tc.surface)), tc.theme.Styles())
			assert.Equal(t, tc.surface, tc.theme.Styles().Surface())

			// A picker finds the theme by name and under its mode.
			assert.Equal(t, tc.name, builtin(t, tc.name).Name)

			got, ok := theme.Builtin().Mode(tc.mode).Get(tc.name)
			require.True(t, ok)
			assert.Equal(t, tc.theme.Styles(), got.Styles())
		})
	}
}

func TestCharmLight_ReadableOnSurface(t *testing.T) {
	t.Parallel()

	// The light palette targets a white terminal, but the Salt surface of
	// the theme is a shade darker. So every token must keep the WCAG AA
	// contrast of 4.5:1 there too.
	tokens := []kind.Kind{
		kind.Text,
		kind.Comment,
		kind.CommentPreproc,
		kind.LiteralBoolean,
		kind.LiteralNull,
		kind.LiteralNumber,
		kind.LiteralString,
		kind.NameAlias,
		kind.NameAnchor,
		kind.NameDecorator,
		kind.NameTag,
		kind.Punctuation,
		kind.PunctuationHeading,
	}

	for _, k := range tokens {
		st := theme.CharmLight().Style(k)
		assert.GreaterOrEqual(t, yamltest.Contrast(st.GetForeground(), st.GetBackground()), 4.5,
			"%s draws %s", k, style.Encode(st))
	}
}

func TestCatalog_With(t *testing.T) {
	t.Parallel()

	t.Run("added theme is returned by Get", func(t *testing.T) {
		t.Parallel()

		c := theme.Builtin().With(theme.New("test-custom", theme.Dark, marked(kind.Comment)))

		got, ok := c.Get("test-custom")
		require.True(t, ok)
		assert.Equal(t, "test-custom", got.Name)
		assert.Equal(t, theme.Dark, got.Mode)
		assert.True(t, isMarked(got.Styles(), kind.Comment))
	})

	t.Run("added theme goes on the end", func(t *testing.T) {
		t.Parallel()

		c := theme.Builtin().With(theme.New("test-listed", theme.Light, empty))

		all := c.All()
		assert.Len(t, all, theme.Builtin().Len()+1)
		assert.Equal(t, "test-listed", all[len(all)-1].Name)
		assert.Equal(t, theme.Light, all[len(all)-1].Mode)
	})

	t.Run("later theme of one name wins", func(t *testing.T) {
		t.Parallel()

		c := theme.Catalog{}.With(
			theme.New("test-replace", theme.Dark, marked(kind.Comment)),
			theme.New("test-replace", theme.Light, marked(kind.NameTag)),
		)

		got, ok := c.Get("test-replace")
		require.True(t, ok)
		assert.Equal(t, theme.Light, got.Mode)
		assert.True(t, isMarked(got.Styles(), kind.NameTag))
		assert.Equal(t, 1, c.Len())
	})

	t.Run("built-in theme is replaced in place", func(t *testing.T) {
		t.Parallel()

		c := theme.Builtin().With(theme.New("vulcan", theme.Dark, marked(kind.NameTag)))

		got, ok := c.Get("vulcan")
		require.True(t, ok)
		assert.True(t, isMarked(got.Styles(), kind.NameTag))
		assert.Equal(t, namesOf(theme.Builtin()), namesOf(c), "replacing keeps the position")
	})

	t.Run("receiver is unchanged", func(t *testing.T) {
		t.Parallel()

		base := theme.Catalog{}.With(theme.New("test-base", theme.Dark, empty))
		_ = base.With(
			theme.New("test-extra", theme.Dark, empty),
			theme.New("test-base", theme.Light, empty),
		)

		assert.Equal(t, 1, base.Len())

		got, ok := base.Get("test-base")
		require.True(t, ok)
		assert.Equal(t, theme.Dark, got.Mode)

		_, ok = base.Get("test-extra")
		assert.False(t, ok)
	})
}

func TestCatalog_Get(t *testing.T) {
	t.Parallel()

	t.Run("built-in theme", func(t *testing.T) {
		t.Parallel()

		got, ok := theme.Builtin().Get("dracula")
		require.True(t, ok)
		assert.Equal(t, "dracula", got.Name)
		assert.Equal(t, theme.Dark, got.Mode)

		text := got.Styles().Style(kind.Text)
		assert.Equal(t, lipgloss.Color("#f8f8f2"), text.GetForeground())
		assert.Equal(t, lipgloss.Color("#282a36"), text.GetBackground())
	})

	t.Run("unknown theme", func(t *testing.T) {
		t.Parallel()

		_, ok := theme.Builtin().Get("no-such-theme")
		assert.False(t, ok)
	})

	t.Run("zero catalog", func(t *testing.T) {
		t.Parallel()

		var c theme.Catalog

		_, ok := c.Get("dracula")
		assert.False(t, ok)
		assert.Empty(t, c.All())
		assert.Equal(t, 0, c.Len())
	})
}

func TestCatalog_Mode(t *testing.T) {
	t.Parallel()

	c := theme.Catalog{}.With(
		theme.New("a-dark", theme.Dark, empty),
		theme.New("b-light", theme.Light, empty),
		theme.New("c-dark", theme.Dark, empty),
		// New keeps an unset mode, and the zero Theme holds one, so
		// neither background lists these two.
		theme.New("d-unset", theme.Mode(0), empty),
		theme.Theme{Name: "e-zero"},
	)

	dark := c.Mode(theme.Dark)
	assert.Equal(t, 2, dark.Len())
	assert.Equal(t, []string{"a-dark", "c-dark"}, namesOf(dark))

	_, ok := dark.Get("b-light")
	assert.False(t, ok)

	light := c.Mode(theme.Light)
	assert.Equal(t, 1, light.Len())
	assert.Equal(t, []string{"b-light"}, namesOf(light))

	none := light.Mode(theme.Dark)
	assert.Equal(t, 0, none.Len())
	assert.Empty(t, none.All())

	builtinDark := theme.Builtin().Mode(theme.Dark)
	builtinLight := theme.Builtin().Mode(theme.Light)
	assert.Equal(t, theme.Builtin().Len(), builtinDark.Len()+builtinLight.Len())

	for _, th := range builtinDark.All() {
		assert.Equal(t, theme.Dark, th.Mode, th.Name)
	}

	assert.True(t, slices.IsSorted(namesOf(builtinDark)), "filtering keeps the name order")
}

func TestBuiltin(t *testing.T) {
	t.Parallel()

	all := theme.Builtin().All()
	names := namesOf(theme.Builtin())

	assert.Equal(t, "abap", names[0])
	assert.Contains(t, names, "charm")
	assert.Contains(t, names, "charm-light")
	assert.True(t, slices.IsSorted(names))
	assert.Equal(t, len(names), theme.Builtin().Len())

	// Every entry is complete and builds.
	for _, th := range all {
		assert.NotEmpty(t, th.Name)
		assert.Contains(t, []theme.Mode{theme.Light, theme.Dark}, th.Mode, th.Name)
		assert.NotEqual(t, style.Styles{}, th.Styles(), th.Name)
		assert.NotEqual(t, lipgloss.NoColor{}, th.Style(kind.Comment).GetForeground(), th.Name)
	}

	// The slice is a copy.
	all[0] = theme.Theme{}

	assert.Equal(t, "abap", theme.Builtin().All()[0].Name)
}

func TestBuiltin_Surface(t *testing.T) {
	t.Parallel()

	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()

			// A theme with a background holds it as its surface, and the
			// text takes it.
			surface := styles.Surface()
			if surface == nil {
				surface = lipgloss.NoColor{}
			}

			assert.Equal(t, surface, styles.Style(kind.Text).GetBackground())

			// Without the surface, every kind keeps its foreground and any
			// fill of its own. The kinds that took the surface show the
			// terminal's own background. No fill repeats the surface, so
			// none of them paints it.
			plain := styles.With(style.WithSurface(nil))

			assert.Nil(t, plain.Surface())
			assert.NotEqual(t, lipgloss.NoColor{}, plain.Style(kind.GenericHighlight).GetBackground())

			for k := range kind.All() {
				painted, got := styles.Style(k), plain.Style(k)
				assert.Equal(t, painted.GetForeground(), got.GetForeground(), "foreground of %s", k)

				if unset(got.GetBackground()) {
					assert.Equal(t, surface, painted.GetBackground(), "background of %s", k)

					continue
				}

				assert.Equal(t, painted.GetBackground(), got.GetBackground(), "fill of %s", k)

				if !unset(surface) {
					assert.NotEqual(t, yamltest.ColorHex(surface), yamltest.ColorHex(got.GetBackground()),
						"%s fills with the surface", k)
				}
			}
		})
	}

	// Most built-in themes paint a surface, and some leave the terminal's
	// own background in place.
	dracula := builtin(t, "dracula").Styles()
	assert.Equal(t, yamltest.ColorHex(lipgloss.Color("#282a36")), yamltest.ColorHex(dracula.Surface()))
	assert.Nil(t, builtin(t, "pygments").Styles().Surface())
}

func TestBuiltin_ColorProfiles(t *testing.T) {
	t.Parallel()

	// A profile with few colors draws each color as an entry of its table,
	// so two colors of a theme can become one.
	tcs := map[string]struct {
		a, b    func(styles style.Styles) color.Color
		theme   string
		profile colorprofile.Profile
	}{
		"16 colors, comments on the surface": {
			theme:   "solarized-dark",
			profile: colorprofile.ANSI,
			a:       foregroundOf(kind.Comment),
			b:       style.Styles.Surface,
		},
		"16 colors, the two highlights": {
			theme:   "github",
			profile: colorprofile.ANSI,
			a:       backgroundOf(kind.GenericHighlight),
			b:       backgroundOf(kind.GenericHighlightDim),
		},
		"256 colors, the two highlights": {
			theme:   "catppuccin-mocha",
			profile: colorprofile.ANSI256,
			a:       backgroundOf(kind.GenericHighlight),
			b:       backgroundOf(kind.GenericHighlightDim),
		},
		"256 colors, dim highlight on the surface": {
			theme:   "monokai",
			profile: colorprofile.ANSI256,
			a:       backgroundOf(kind.GenericHighlightDim),
			b:       style.Styles.Surface,
		},
		"256 colors, subtle heading on the surface": {
			theme:   "gruvbox",
			profile: colorprofile.ANSI256,
			a:       backgroundOf(kind.GenericHeadingSubtle),
			b:       style.Styles.Surface,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			styles := builtin(t, tc.theme).Styles()
			a, b := tc.a(styles), tc.b(styles)

			assert.NotEqual(t, yamltest.ColorHex(a), yamltest.ColorHex(b))
			assert.Equal(t,
				yamltest.ColorHex(tc.profile.Convert(a)),
				yamltest.ColorHex(tc.profile.Convert(b)),
			)
		})
	}

	// A terminal with 256 colors keeps the text of every theme visible.
	t.Run("256 colors, text on the surface", func(t *testing.T) {
		t.Parallel()

		for _, th := range theme.Builtin().All() {
			styles := th.Styles()

			surface := styles.Surface()
			if surface == nil {
				continue
			}

			for k := range kind.All() {
				st := styles.Style(k)
				if yamltest.ColorHex(st.GetBackground()) != yamltest.ColorHex(surface) {
					continue
				}

				assert.NotEqual(t,
					yamltest.ColorHex(colorprofile.ANSI256.Convert(surface)),
					yamltest.ColorHex(colorprofile.ANSI256.Convert(st.GetForeground())),
					"%s hides %s", th.Name, k)
			}
		}
	})
}

// foregroundOf returns a function that returns the foreground of k.
func foregroundOf(k kind.Kind) func(style.Styles) color.Color {
	return func(styles style.Styles) color.Color {
		return styles.Style(k).GetForeground()
	}
}

// backgroundOf returns a function that returns the background of k.
func backgroundOf(k kind.Kind) func(style.Styles) color.Color {
	return func(styles style.Styles) color.Color {
		return styles.Style(k).GetBackground()
	}
}

func TestThemeStyles(t *testing.T) {
	t.Parallel()

	t.Run("builds once and shares across copies", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32

		th := theme.New("test-memo", theme.Dark, func() style.Styles {
			calls.Add(1)

			return marked(kind.Comment)()
		})

		first := th.Styles()

		duplicate := th
		second := duplicate.Styles()

		assert.Equal(t, int32(1), calls.Load())
		assert.True(t, isMarked(first, kind.Comment))
		assert.True(t, isMarked(second, kind.Comment))
	})

	t.Run("zero value", func(t *testing.T) {
		t.Parallel()

		var th theme.Theme

		assert.Equal(t, style.Styles{}, th.Styles())
	})
}

func TestTheme_With(t *testing.T) {
	t.Parallel()

	italic := style.Update(kind.Comment, func(s lipgloss.Style) lipgloss.Style {
		return s.Italic(true)
	})

	t.Run("adjusts the styles and keeps the name and mode", func(t *testing.T) {
		t.Parallel()

		for _, th := range []theme.Theme{builtin(t, "dracula"), theme.CharmLight()} {
			got := th.With(italic)

			assert.Equal(t, th.Name, got.Name)
			assert.Equal(t, th.Mode, got.Mode)
			assert.Equal(t, th.Style(kind.Comment).Italic(true), got.Style(kind.Comment), th.Name)
			assert.Equal(t, th.Style(kind.NameTag), got.Style(kind.NameTag), th.Name)
			assert.Equal(t, th.Styles().Surface(), got.Styles().Surface(), th.Name)
		}
	})

	t.Run("receiver is unchanged", func(t *testing.T) {
		t.Parallel()

		th := theme.New("test-with", theme.Dark, marked(kind.Comment))
		got := th.With(style.Set(kind.NameTag, lipgloss.NewStyle().Foreground(marker)))

		assert.True(t, isMarked(got.Styles(), kind.Comment))
		assert.True(t, isMarked(got.Styles(), kind.NameTag))
		assert.False(t, isMarked(th.Styles(), kind.NameTag))
	})

	t.Run("adjusted kind follows a later surface", func(t *testing.T) {
		t.Parallel()

		th := builtin(t, "dracula")
		plain := th.Styles().With(style.WithSurface(nil))
		got := th.With(italic).Styles().With(style.WithSurface(nil))

		assert.Equal(t, plain.Style(kind.Comment).Italic(true), got.Style(kind.Comment))
		assert.True(t, unset(got.Style(kind.Comment).GetBackground()))
		assert.Equal(t, got.Style(kind.Comment), got.Style(kind.CommentPreproc))
	})

	t.Run("builds on the first call to Styles", func(t *testing.T) {
		t.Parallel()

		var builds, updates atomic.Int32

		th := theme.New("test-lazy", theme.Light, func() style.Styles {
			builds.Add(1)

			return empty()
		})

		got := th.With(style.Update(kind.Comment, func(s lipgloss.Style) lipgloss.Style {
			updates.Add(1)

			return s.Foreground(marker)
		}))

		assert.Equal(t, int32(0), builds.Load())
		assert.Equal(t, int32(0), updates.Load())

		duplicate := got

		assert.True(t, isMarked(got.Styles(), kind.Comment))
		assert.True(t, isMarked(duplicate.Styles(), kind.Comment))
		assert.Equal(t, int32(1), builds.Load())
		assert.Equal(t, int32(1), updates.Load())
	})

	t.Run("keeps the options it was given", func(t *testing.T) {
		t.Parallel()

		opts := []style.Option{style.Set(kind.Comment, lipgloss.NewStyle().Foreground(marker))}
		got := theme.New("test-opts", theme.Dark, empty).With(opts...)

		// A change to the caller's slice does not reach the theme.
		opts[0] = style.Set(kind.Comment, lipgloss.NewStyle())

		assert.True(t, isMarked(got.Styles(), kind.Comment))
	})

	t.Run("result replaces the theme in a catalog", func(t *testing.T) {
		t.Parallel()

		th := builtin(t, "dracula")
		catalog := theme.Builtin().With(th.With(italic))

		assert.Equal(t, namesOf(theme.Builtin()), namesOf(catalog))

		got, ok := catalog.Get("dracula")
		require.True(t, ok)
		assert.True(t, got.Style(kind.Comment).GetItalic())
		assert.False(t, th.Style(kind.Comment).GetItalic())
	})

	t.Run("zero value", func(t *testing.T) {
		t.Parallel()

		var th theme.Theme

		got := th.With(style.Set(kind.Comment, lipgloss.NewStyle().Foreground(marker)))

		assert.Empty(t, got.Name)
		assert.True(t, isMarked(got.Styles(), kind.Comment))
		assert.Equal(t, lipgloss.NewStyle(), got.Style(kind.Text))
		assert.Equal(t, style.Styles{}, th.Styles())
	})
}

func TestPalette_SubtleTextDiffersFromText(t *testing.T) {
	t.Parallel()

	// Subtle text is de-emphasized text. So every built-in theme must give
	// it another foreground than the body text, and the dim variant
	// another one than the subtle text.
	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			text := styles.Style(kind.Text).GetForeground()
			subtle := styles.Style(kind.TextSubtle).GetForeground()
			dim := styles.Style(kind.TextSubtleDim).GetForeground()

			assert.NotEqual(t, text, subtle, "TextSubtle matches Text")
			assert.NotEqual(t, subtle, dim, "TextSubtleDim matches TextSubtle")
		})
	}
}

func TestPalette_AccentDimDiffersFromAccent(t *testing.T) {
	t.Parallel()

	// A program can draw the dimmed accent beside the accent. So the two
	// must differ in every built-in theme, even in one whose accent is
	// pure black or white.
	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			accent := styles.Style(kind.TextAccent).GetForeground()
			dim := styles.Style(kind.TextAccentDim).GetForeground()

			assert.NotEqual(t, yamltest.ColorHex(accent), yamltest.ColorHex(dim), "TextAccentDim matches TextAccent")
		})
	}
}

func TestPalette_DiffAndErrorKindsStandOut(t *testing.T) {
	t.Parallel()

	// The printer paints whole diff lines and error marks in these kinds.
	// So every built-in theme must draw each one apart from plain text,
	// and it must draw deleted lines apart from inserted ones.
	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			text := style.Encode(styles.Style(kind.Text))

			for _, k := range []kind.Kind{kind.GenericError, kind.GenericDeleted, kind.GenericInserted} {
				st := styles.Style(k)

				assert.NotEqual(t, text, style.Encode(st), "%s matches Text", k)
				assert.NotEqual(t, st.GetForeground(), st.GetBackground(), "%s draws its foreground on itself", k)
			}

			assert.NotEqual(t,
				style.Encode(styles.Style(kind.GenericDeleted)),
				style.Encode(styles.Style(kind.GenericInserted)),
				"GenericDeleted matches GenericInserted",
			)
		})
	}
}

func TestPalette_KindStyles(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		theme string
		kind  kind.Kind
		want  string
	}{
		// Algol's source sets none of the diff and error kinds. So the
		// theme draws inserted lines in its OK color and deleted lines in
		// its Error color. It draws error marks as a badge on Error in
		// whichever body color reads better there. Abap's source colors
		// the error mark, and that color replaces the badge.
		"inserted takes ok":   {theme: "algol", kind: kind.GenericInserted, want: "#22863a bg:#ffffff"},
		"deleted takes error": {theme: "algol", kind: kind.GenericDeleted, want: "#cb2431 bg:#ffffff"},
		"error draws a badge": {theme: "algol", kind: kind.GenericError, want: "#ffffff bg:#cb2431"},
		"error token wins":    {theme: "abap", kind: kind.GenericError, want: "#ff0000 bg:#ffffff"},

		// A token spec sets what it names and takes the rest from the kind
		// above it, so "bold" alone keeps the parent's foreground.
		"attributes alone keep the parent color": {
			theme: "solarized-light",
			kind:  kind.NameTag,
			want:  "bold #268bd2 bg:#eee8d5",
		},
		"a color of its own replaces the parent's": {
			theme: "solarized-dark",
			kind:  kind.NameTag,
			want:  "#268bd2 bg:#002b36",
		},
		"a child keeps the parent's bold": {
			theme: "tokyonight-night",
			kind:  kind.PunctuationHeading,
			want:  "bold #e0af68 bg:#1a1b26",
		},

		// Algol and algol-nu set their builtin names in bold italic. Their
		// source entries draw keys and tags upright, so the keys and tags
		// below Name must not take that italic.
		"algol keys":    {theme: "algol", kind: kind.NameTag, want: "bold underline #000000 bg:#ffffff"},
		"algol tags":    {theme: "algol", kind: kind.NameDecorator, want: "bold #888888 bg:#ffffff"},
		"algol-nu keys": {theme: "algol-nu", kind: kind.NameTag, want: "bold #000000 bg:#ffffff"},
		"algol-nu tags": {theme: "algol-nu", kind: kind.NameDecorator, want: "bold #888888 bg:#ffffff"},

		// These source themes color numbers through their Literal entry,
		// and color true, false, and null through KeywordConstant or
		// Keyword. So each literal must keep that color rather than fall
		// back to the body text.
		"dracula booleans": {theme: "dracula", kind: kind.LiteralBoolean, want: "#ff79c6 bg:#282a36"},
		"dracula null":     {theme: "dracula", kind: kind.LiteralNull, want: "#ff79c6 bg:#282a36"},
		"monokai booleans": {theme: "monokai", kind: kind.LiteralBoolean, want: "#66d9ef bg:#272822"},
		"monokai null":     {theme: "monokai", kind: kind.LiteralNull, want: "#66d9ef bg:#272822"},
		"native null":      {theme: "native", kind: kind.LiteralNull, want: "bold #6ab825 bg:#202020"},
		"kanagawa-dragon booleans": {
			theme: "kanagawa-dragon",
			kind:  kind.LiteralBoolean,
			want:  "#b6927b bg:#181616",
		},
		"solarized-light numbers": {
			theme: "solarized-light",
			kind:  kind.LiteralNumberInteger,
			want:  "bold #2aa198 bg:#eee8d5",
		},
		"solarized-light booleans": {
			theme: "solarized-light",
			kind:  kind.LiteralBoolean,
			want:  "bold #859900 bg:#eee8d5",
		},
		"github-dark numbers": {
			theme: "github-dark",
			kind:  kind.LiteralNumberInteger,
			want:  "#a5d6ff bg:#0d1117",
		},
		"hrdark numbers": {theme: "hrdark", kind: kind.LiteralNumberInteger, want: "#a6be9d bg:#1d2432"},
		"modus-operandi numbers": {
			theme: "modus-operandi",
			kind:  kind.LiteralNumberInteger,
			want:  "#0000c0 bg:#ffffff",
		},
		"modus-vivendi numbers": {
			theme: "modus-vivendi",
			kind:  kind.LiteralNumberFloat,
			want:  "#00bcff bg:#000000",
		},

		// The chrome takes the foreground of the comments but not their
		// attributes. So algol draws its line numbers upright although its
		// comments are italic. Vim's source colors the chrome itself, and
		// that color replaces the navy of its comments. The chrome kinds
		// below UI inherit from it in both themes.
		"italic comments": {theme: "algol", kind: kind.Comment, want: "italic #888888 bg:#ffffff"},
		"chrome takes the comment color upright": {
			theme: "algol",
			kind:  kind.UI,
			want:  "#888888 bg:#ffffff",
		},
		"children inherit the chrome": {theme: "algol", kind: kind.UILineNumber, want: "#888888 bg:#ffffff"},
		"navy comments":               {theme: "vim", kind: kind.Comment, want: "#000080 bg:#000000"},
		"ui token replaces the comment color": {
			theme: "vim",
			kind:  kind.UI,
			want:  "#7f7f7f bg:#000000",
		},
		"ui token reaches children": {theme: "vim", kind: kind.UILineNumber, want: "#7f7f7f bg:#000000"},

		// Storm and Night share every syntax color but not their surfaces.
		// Storm renders on #24283b with #1f2335 behind the diff lines, and
		// Night renders on #1a1b26.
		"night text":     {theme: "tokyonight-night", kind: kind.Text, want: "#c0caf5 bg:#1a1b26"},
		"storm text":     {theme: "tokyonight-storm", kind: kind.Text, want: "#c0caf5 bg:#24283b"},
		"storm deleted":  {theme: "tokyonight-storm", kind: kind.GenericDeleted, want: "#db4b4b bg:#1f2335"},
		"storm inserted": {theme: "tokyonight-storm", kind: kind.GenericInserted, want: "#9ece6a bg:#1f2335"},
		"storm OK heading": {
			theme: "tokyonight-storm",
			kind:  kind.GenericHeadingOK,
			want:  "bold #24283b bg:#9ece6a",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, style.Encode(builtin(t, tc.theme).Style(tc.kind)))
		})
	}
}

func TestPalette_ErrorMarkShowsOnEveryToken(t *testing.T) {
	t.Parallel()

	// The printer marks an error by drawing the GenericError style over
	// the token's own style. So every built-in theme must draw a marked
	// token apart from the same token unmarked. A foreground a shade away
	// from the token's own color does not count.
	tokens := []kind.Kind{
		kind.Text,
		kind.Comment,
		kind.CommentPreproc,
		kind.LiteralBoolean,
		kind.LiteralNull,
		kind.LiteralNumberInteger,
		kind.LiteralNumberFloat,
		kind.LiteralString,
		kind.LiteralStringDouble,
		kind.LiteralStringSingle,
		kind.NameAlias,
		kind.NameAnchor,
		kind.NameDecorator,
		kind.NameTag,
		kind.PunctuationCollectEntry,
		kind.PunctuationHeading,
		kind.PunctuationBlockLiteral,
		kind.PunctuationMappingValue,
		kind.PunctuationSequenceEntry,
	}

	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			mark := styles.Style(kind.GenericError)

			for _, k := range tokens {
				token := styles.Style(k)
				marked := colors.OverrideStyles(token, mark)

				assert.True(t, standsOut(token, marked),
					"an error mark on %s draws %s over %s", k, style.Encode(marked), style.Encode(token))
			}
		})
	}
}

func TestPalette_ErrorAndDiffBadgesReadable(t *testing.T) {
	t.Parallel()

	// The error mark replaces the style of the token it covers, and the
	// printer paints whole deleted lines. So the text of both must be
	// readable on its background.
	tcs := map[string]struct {
		theme string
		kind  kind.Kind
	}{
		"gruvbox-light error mark": {theme: "gruvbox-light", kind: kind.GenericError},
		"gruvbox-light deleted":    {theme: "gruvbox-light", kind: kind.GenericDeleted},
		"evergarden error mark":    {theme: "evergarden", kind: kind.GenericError},
		"gruvbox error mark":       {theme: "gruvbox", kind: kind.GenericError},
		"monokai error mark":       {theme: "monokai", kind: kind.GenericError},
		"monokailight error mark":  {theme: "monokailight", kind: kind.GenericError},
		"rpgle error mark":         {theme: "rpgle", kind: kind.GenericError},
		"solarized-dark256 error mark": {
			theme: "solarized-dark256",
			kind:  kind.GenericError,
		},
		"witchhazel error mark": {theme: "witchhazel", kind: kind.GenericError},
		"xcode-dark error mark": {theme: "xcode-dark", kind: kind.GenericError},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			th := builtin(t, tc.theme)

			st := th.Style(tc.kind)
			assert.GreaterOrEqual(t, yamltest.Contrast(st.GetForeground(), st.GetBackground()), 4.5,
				"%s draws %s", tc.kind, style.Encode(st))
		})
	}
}

func TestPalette_DirectivesMatchSourceComments(t *testing.T) {
	t.Parallel()

	// These source themes draw CommentPreproc in plain italic, the same as
	// their comments, and use bold only for CommentPreprocFile. So YAML
	// directives must render like comments.
	themes := []string{
		"catppuccin-frappe",
		"catppuccin-latte",
		"catppuccin-macchiato",
		"catppuccin-mocha",
		"tokyonight-day",
		"tokyonight-moon",
		"tokyonight-night",
		"tokyonight-storm",
	}

	for _, name := range themes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			th := builtin(t, name)

			got := th.Style(kind.CommentPreproc)
			assert.False(t, got.GetBold(), "CommentPreproc is bold")
			assert.Equal(t,
				style.Encode(th.Style(kind.Comment)),
				style.Encode(got),
			)
		})
	}
}

func TestPalette_NullMatchesBooleans(t *testing.T) {
	t.Parallel()

	// Every source theme colors null, true, and false as one keyword
	// constant, so every built-in theme draws null like the booleans.
	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				style.Encode(th.Style(kind.LiteralBoolean)),
				style.Encode(th.Style(kind.LiteralNull)),
			)
		})
	}
}

func TestPalette_DiffAndErrorKindsUpright(t *testing.T) {
	t.Parallel()

	// The source themes do not set their diff or error tokens in italic,
	// so these kinds must not take italic from a kind above them.
	upright := []kind.Kind{
		kind.GenericDeleted,
		kind.GenericInserted,
		kind.GenericError,
		kind.GenericErrorInvalid,
		kind.GenericErrorUnknown,
	}

	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			for _, k := range upright {
				assert.False(t, styles.Style(k).GetItalic(), "%s renders italic", k)
			}
		})
	}

	// The source of fruity sets its headings in bold, and the source of
	// swapoff sets its strong text in bold. The diff lines of the two
	// themes must not take that bold.
	for _, name := range []string{"fruity", "swapoff"} {
		t.Run(name+" diff lines", func(t *testing.T) {
			t.Parallel()

			th := builtin(t, name)

			for _, k := range []kind.Kind{kind.GenericDeleted, kind.GenericInserted} {
				assert.False(t, th.Style(k).GetBold(), "%s renders bold", k)
			}
		})
	}
}

func TestPalette_HeadingsCarryForeground(t *testing.T) {
	t.Parallel()

	// A heading paints a background. So every built-in theme must also give
	// it a foreground. The default foreground of the terminal might be
	// hard to read on that background.
	headings := []kind.Kind{
		kind.GenericHeading,
		kind.GenericHeadingAccent,
		kind.GenericHeadingSubtle,
		kind.GenericHeadingOK,
		kind.GenericHeadingWarn,
		kind.GenericHeadingError,
	}

	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			for _, k := range headings {
				st := styles.Style(k)
				assert.NotEqual(t, lipgloss.NoColor{}, st.GetBackground(), "%s has no background", k)
				assert.NotEqual(t, lipgloss.NoColor{}, st.GetForeground(), "%s has no foreground", k)
			}
		})
	}
}

func TestPalette_HeadingsReadable(t *testing.T) {
	t.Parallel()

	// A heading paints an accent or status color. Its text must contrast
	// with that color at least as much as either body color does. So a
	// light accent on a light theme takes the dark body color.
	headings := []kind.Kind{
		kind.GenericHeading,
		kind.GenericHeadingOK,
		kind.GenericHeadingWarn,
		kind.GenericHeadingError,
	}

	for _, th := range paletteThemes() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			text := styles.Style(kind.Text)

			for _, k := range headings {
				st := styles.Style(k)
				got := yamltest.Contrast(st.GetForeground(), st.GetBackground())

				for _, body := range []color.Color{text.GetForeground(), text.GetBackground()} {
					if unset(body) {
						continue
					}

					assert.GreaterOrEqual(t, got, yamltest.Contrast(body, st.GetBackground()),
						"%s draws %s", k, style.Encode(st))
				}
			}
		})
	}
}

// maxContrastLoss is the largest factor by which a derived highlight can
// divide the contrast of the comments. It bounds the body text the same
// way only where the body's own contrast is less than 4.5 times
// maxContrastLoss. Body text with more contrast than that keeps at least
// 4.5:1.
const maxContrastLoss = 1.25

func TestPalette_HighlightsReadable(t *testing.T) {
	t.Parallel()

	// The printer draws a highlight over a token by replacing the token's
	// background or by blending into it. The apart of each mode is the
	// least distance between the background and the dim highlight in that
	// mode. It is also the least distance between the dim highlight and
	// the highlight. Each apart is more than minMarkDistance.
	modes := map[string]struct {
		apply func(base, overlay lipgloss.Style) lipgloss.Style
		apart float64
	}{
		"override": {apply: colors.OverrideStyles, apart: 0.135},
		"blend":    {apply: colors.BlendStyles, apart: 0.08},
	}

	// TestDefault_HighlightsReadable in the style package covers the
	// highlights of Charm and CharmLight, with and without their surfaces.
	for _, th := range paletteThemes() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			text := styles.Style(kind.Text)

			bg := textBackground(t, styles)

			// Body text keeps the WCAG AA 4.5:1 on every highlight, or its
			// own contrast divided by maxContrastLoss where that is lower.
			// Comments keep their own contrast divided by maxContrastLoss.
			floors := map[kind.Kind]float64{
				kind.Text:    min(4.5, yamltest.Contrast(text.GetForeground(), bg)/maxContrastLoss),
				kind.Comment: yamltest.Contrast(styles.Style(kind.Comment).GetForeground(), bg) / maxContrastLoss,
			}

			// The printer paints diff lines and error marks in these
			// kinds, and a theme can draw each on a fill of its own. A
			// blended highlight mixes the fill halfway toward a surface
			// near the background. The text thus keeps about the contrast
			// that it has on a blend of the fill with the background. The
			// floor is that contrast divided by maxContrastLoss.
			//
			// A painted highlight replaces the fill, and text drawn in the
			// background color keeps little contrast on a surface near the
			// background. So the test requires only that the text differ
			// from the surface.
			fills := map[kind.Kind]float64{}

			for _, k := range []kind.Kind{kind.GenericInserted, kind.GenericDeleted, kind.GenericError} {
				st := styles.Style(k)
				if yamltest.ColorHex(st.GetBackground()) != yamltest.ColorHex(bg) {
					fills[k] = yamltest.Contrast(
						st.GetForeground(),
						colors.Blend(st.GetBackground(), bg),
					) / maxContrastLoss
				}
			}

			for mode, m := range modes {
				for _, hl := range []kind.Kind{kind.GenericHighlight, kind.GenericHighlightDim} {
					for k, floor := range floors {
						got := m.apply(styles.Style(k), styles.Style(hl))
						assert.GreaterOrEqual(t, yamltest.Contrast(got.GetForeground(), got.GetBackground()), floor,
							"%s over %s draws %s on %s in %s mode",
							hl, k, yamltest.ColorHex(got.GetForeground()), yamltest.ColorHex(got.GetBackground()), mode)
					}

					for k, floor := range fills {
						got := m.apply(styles.Style(k), styles.Style(hl))
						if mode == "override" {
							assert.NotEqual(
								t,
								yamltest.ColorHex(got.GetForeground()),
								yamltest.ColorHex(got.GetBackground()),
								"%s over %s hides its text",
								hl,
								k,
							)

							continue
						}

						assert.GreaterOrEqual(t, yamltest.Contrast(got.GetForeground(), got.GetBackground()), floor,
							"%s over %s draws %s on %s in %s mode",
							hl, k, yamltest.ColorHex(got.GetForeground()), yamltest.ColorHex(got.GetBackground()), mode)
					}
				}

				other := m.apply(text, styles.Style(kind.GenericHighlightDim)).GetBackground()
				current := m.apply(text, styles.Style(kind.GenericHighlight)).GetBackground()

				assert.GreaterOrEqual(
					t,
					distance(bg, other),
					m.apart,
					"in %s mode, dim highlight %s sits close to the background %s",
					mode,
					yamltest.ColorHex(other),
					yamltest.ColorHex(bg),
				)
				assert.GreaterOrEqual(
					t,
					distance(other, current),
					m.apart,
					"in %s mode, highlight %s sits close to the dim highlight %s",
					mode,
					yamltest.ColorHex(current),
					yamltest.ColorHex(other),
				)
			}
		})
	}
}

func TestPalette_HighlightNearAccent(t *testing.T) {
	t.Parallel()

	// In each of these themes, a hue close to the accent meets the rules
	// for the highlight tints. The highlight thus takes a hue near the
	// accent's. The cases depend on the constants behind Derive, so a
	// change to those constants might fail them.
	tcs := map[string]struct{}{
		"tokyonight-night": {},
		"xcode-dark":       {},
		"dracula":          {},
		"evergarden":       {},
	}

	for name := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			styles := builtin(t, name).Styles()
			accent := hue(styles.Style(kind.TextAccent).GetForeground())
			highlight := hue(styles.Style(kind.GenericHighlight).GetBackground())

			turn := math.Abs(accent - highlight)
			turn = min(turn, 360-turn)

			assert.LessOrEqual(t, turn, 20.0,
				"highlight hue %.1f sits %.1f degrees from the accent hue %.1f", highlight, turn, accent)
		})
	}
}

// hue returns the HSV hue of c in degrees, from 0 up to 360.
func hue(c color.Color) float64 {
	cf, _ := colorful.MakeColor(c)
	h, _, _ := cf.Hsv()

	return h
}

func TestPalette_SurfaceHeadingsReadable(t *testing.T) {
	t.Parallel()

	// The accent and subtle headings paint the highlight surfaces, so
	// their text must keep the contrast that body text keeps on a
	// highlight.
	for _, th := range paletteThemes() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()
			text := styles.Style(kind.Text)

			bg := textBackground(t, styles)

			floor := min(4.5, yamltest.Contrast(text.GetForeground(), bg)/maxContrastLoss)

			for _, k := range []kind.Kind{kind.GenericHeadingAccent, kind.GenericHeadingSubtle} {
				st := styles.Style(k)
				assert.GreaterOrEqual(t, yamltest.Contrast(st.GetForeground(), st.GetBackground()), floor,
					"%s draws %s", k, style.Encode(st))
			}
		})
	}
}

func TestPalette_ChromeReadable(t *testing.T) {
	t.Parallel()

	// Several themes, such as tokyonight, dim their line numbers on
	// purpose. So the floor sits far below the WCAG minimum and rejects
	// only chrome that vanishes into the background, such as navy on
	// black.
	const floor = 1.6

	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			styles := th.Styles()

			bg := textBackground(t, styles)

			fg := styles.Style(kind.UI).GetForeground()
			assert.GreaterOrEqual(t, yamltest.Contrast(fg, bg), floor,
				"chrome draws %s on %s", yamltest.ColorHex(fg), yamltest.ColorHex(bg))
		})
	}
}

func TestBuiltin_ChromeIgnoresCommentOverride(t *testing.T) {
	t.Parallel()

	// Every built-in theme sets the chrome itself, so a program that
	// restyles comments keeps the line numbers each theme draws.
	comment := lipgloss.NewStyle().Foreground(lipgloss.Color("#123456")).Italic(true)

	for _, th := range theme.Builtin().All() {
		t.Run(th.Name, func(t *testing.T) {
			t.Parallel()

			got := th.Styles().With(style.Set(kind.Comment, comment))

			assert.Equal(t, th.Styles().Style(kind.UILineNumber), got.Style(kind.UILineNumber))
			assert.False(t, got.Style(kind.UILineNumber).GetItalic())
		})
	}
}

// minMarkDistance is about the smallest CIEDE2000 distance, on
// go-colorful's scale of 0 to about 1, at which a reader tells two colors
// apart.
const minMarkDistance = 0.05

// standsOut reports whether a reader can tell marked from token. The two
// differ in the background, in an attribute, or in the foreground by at
// least minMarkDistance.
//
//nolint:gocritic // hugeParam: value semantics match lipgloss.
func standsOut(token, marked lipgloss.Style) bool {
	if style.Encode(marked.Foreground(token.GetForeground())) != style.Encode(token) {
		return true
	}

	a, b := token.GetForeground(), marked.GetForeground()
	if unset(a) || unset(b) {
		return unset(a) != unset(b)
	}

	return distance(a, b) >= minMarkDistance
}

// paletteThemes returns every built-in theme except Charm and CharmLight.
// Those two take their headings and highlights from style.Default instead
// of Derive.
func paletteThemes() []theme.Theme {
	return slices.DeleteFunc(theme.Builtin().All(), func(th theme.Theme) bool {
		return th.Name == theme.Charm().Name || th.Name == theme.CharmLight().Name
	})
}

// textBackground returns the background of the body text in styles. It
// skips the test for a theme that leaves the background to the terminal.
func textBackground(t *testing.T, styles style.Styles) color.Color {
	t.Helper()

	bg := styles.Style(kind.Text).GetBackground()
	if unset(bg) {
		t.Skip("theme leaves the background to the terminal")
	}

	return bg
}

// builtin returns the built-in theme of the given name. The test fails
// when no built-in theme has that name.
func builtin(t *testing.T, name string) theme.Theme {
	t.Helper()

	th, ok := theme.Builtin().Get(name)
	require.True(t, ok, "no built-in theme %q", name)

	return th
}

// unset reports whether c is a color that a style leaves to the terminal.
func unset(c color.Color) bool {
	_, ok := c.(lipgloss.NoColor)

	return ok
}

// distance returns the CIEDE2000 distance between a and b, on
// go-colorful's scale of 0 to about 1.
func distance(a, b color.Color) float64 {
	ca, _ := colorful.MakeColor(a)
	cb, _ := colorful.MakeColor(b)

	return ca.DistanceCIEDE2000(cb)
}

// namesOf returns the names of the themes in c, in the order of c.
func namesOf(c theme.Catalog) []string {
	names := make([]string, 0, c.Len())
	for _, th := range c.All() {
		names = append(names, th.Name)
	}

	return names
}

// marker is the foreground that marked gives one kind. A test reads it to
// tell which theme a lookup returned.
var marker = lipgloss.Color("#123456")

// empty builds the styles of a theme that does not set a kind.
func empty() style.Styles {
	return style.New(lipgloss.NewStyle())
}

// marked returns a function that builds the styles of a theme that sets
// only the kind s, with marker as its foreground.
func marked(s kind.Kind) func() style.Styles {
	return func() style.Styles {
		return style.New(lipgloss.NewStyle(), style.Set(s, lipgloss.NewStyle().Foreground(marker)))
	}
}

// isMarked reports whether styles gives s the foreground marker.
func isMarked(styles style.Styles, s kind.Kind) bool {
	return styles.Style(s).GetForeground() == marker
}

func TestTheme_Style(t *testing.T) {
	t.Parallel()

	var _ style.Styler = theme.Theme{}

	assert.Equal(t, theme.Charm().Styles().Style(kind.Comment), theme.Charm().Style(kind.Comment))
	assert.Equal(t, lipgloss.NewStyle(), theme.Theme{}.Style(kind.Comment))

	p := printer.New(printer.WithStyles(theme.Charm()))
	assert.Equal(t, theme.Charm().Styles().Style(kind.NameTag), p.Style(kind.NameTag))
}
