package normalizer

import (
	"log/slog"
	"sync"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

// Normalizer transforms strings with a pipeline of Unicode
// transformations. The [Option] values that [New] takes set the stages of
// the pipeline.
//
// A Normalizer is safe for concurrent use. Each call borrows a pipeline
// from a pool, so concurrent calls never wait on each other.
//
// Create instances with [New].
type Normalizer struct {
	pool sync.Pool
}

// Option configures a [Normalizer].
//
// Available options:
//   - [WithCaseFold]
//   - [WithDiacriticFold]
//   - [WithWidthFold]
type Option func(*config)

// diacriticBlocks holds the combining diacritical mark blocks. The
// diacritic stage removes only the nonspacing marks in these blocks. Vowel
// signs, viramas, and kana voicing marks are also nonspacing marks, but
// they belong to the letter. Removing them makes distinct words equal, so
// the stage keeps them. It also keeps the enclosing marks in these blocks,
// such as the keycap.
var diacriticBlocks = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x0300, Hi: 0x036f, Stride: 1}, // Combining Diacritical Marks.
		{Lo: 0x1ab0, Hi: 0x1aff, Stride: 1}, // Combining Diacritical Marks Extended.
		{Lo: 0x1dc0, Hi: 0x1dff, Stride: 1}, // Combining Diacritical Marks Supplement.
		{Lo: 0x20d0, Hi: 0x20ff, Stride: 1}, // Combining Diacritical Marks for Symbols.
		{Lo: 0xfe20, Hi: 0xfe2f, Stride: 1}, // Combining Half Marks.
	},
}

func isDiacritic(r rune) bool {
	return unicode.Is(unicode.Mn, r) && unicode.Is(diacriticBlocks, r)
}

type config struct {
	caseFold   bool
	diacritics bool
	widthFold  bool
}

// New creates a new [*Normalizer].
//
// By default, the pipeline removes diacritics and case-folds text. Use
// [Option] values to customize the pipeline.
func New(opts ...Option) *Normalizer {
	cfg := config{
		caseFold:   true,
		diacritics: true,
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	n := &Normalizer{}
	n.pool.New = func() any {
		return cfg.build()
	}

	return n
}

// build creates a pipeline from the stages that the config turns on. A
// pipeline can hold state while it transforms a string, so concurrent
// calls must not share one. The pool therefore calls build whenever it has
// no idle pipeline.
func (c *config) build() transform.Transformer {
	var transformers []transform.Transformer

	if c.widthFold {
		transformers = append(transformers, width.Fold)
	}

	if c.diacritics {
		transformers = append(transformers,
			norm.NFD,
			runes.Remove(runes.Predicate(isDiacritic)),
			norm.NFC,
		)
	}

	if c.caseFold {
		// The x/text Fold swaps upper- and lowercase Cherokee instead of
		// mapping both to one form, so Lower follows it to collapse each
		// pair. Fold returns lowercase for every other rune, which Lower
		// keeps as is.
		transformers = append(transformers,
			cases.Fold(),
			cases.Lower(language.Und),
		)
	}

	switch len(transformers) {
	case 0:
		return transform.Nop
	case 1:
		return transformers[0]
	default:
		return transform.Chain(transformers...)
	}
}

// WithCaseFold is an [Option] that turns Unicode case folding on or off.
// When enabled is true, the default, the pipeline case-folds text for
// case-insensitive comparison.
func WithCaseFold(enabled bool) Option {
	return func(c *config) {
		c.caseFold = enabled
	}
}

// WithDiacriticFold is an [Option] that turns diacritics removal on or
// off. When enabled is true, the default, the pipeline decomposes text and
// removes the combining diacritical marks, such as accents, umlauts, and
// cedillas. Then it composes the text again. For example, "Ö" becomes "O"
// before any case folding. The pipeline keeps marks that form part of a
// letter, such as the voicing mark of "ガ" and the vowel signs of Thai and
// Devanagari.
func WithDiacriticFold(enabled bool) Option {
	return func(c *config) {
		c.diacritics = enabled
	}
}

// WithWidthFold is an [Option] that turns Unicode width folding on or off.
// When enabled is true, the pipeline changes fullwidth and halfwidth
// characters to their canonical forms. For example, "ａｂｃ" becomes "abc".
// The default is false.
func WithWidthFold(enabled bool) Option {
	return func(c *config) {
		c.widthFold = enabled
	}
}

// Normalize runs the pipeline on the input string and returns the result.
// It returns the input string unchanged when n is nil or when a
// transformation fails.
func (n *Normalizer) Normalize(in string) string {
	if n == nil {
		return in
	}

	t, ok := n.pool.Get().(transform.Transformer)
	if !ok {
		return in
	}

	defer n.pool.Put(t)

	out, _, err := transform.String(t, in)
	if err != nil {
		slog.Debug("normalize string", slog.Any("error", err))

		return in
	}

	return out
}
