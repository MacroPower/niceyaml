package niceyaml_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func BenchmarkError_Unwrap(b *testing.B) {
	nested := make([]error, 50)
	for i := range nested {
		nested[i] = fmt.Errorf("violation %d", i)
	}

	err := wrapError(b, errors.New("schema"), niceyaml.WithDetails(nested...))

	b.ReportAllocs()

	for b.Loop() {
		_ = err.Unwrap()
	}
}

func BenchmarkSourceError_ExcerptOneLine(b *testing.B) {
	for _, n := range []int{500, 4000} {
		// A flow sequence on one line, with a violation at each item, puts
		// every location of the tree on the first line.
		items := strings.TrimSuffix(strings.Repeat("0,", n), ",")
		doc := yamltest.FirstDocument(b, "["+items+"]\n")

		errs := make([]error, 0, n)
		for i := range n {
			errs = append(errs, niceyaml.NewError(fmt.Sprintf("v%d", i),
				niceyaml.AtPath(paths.Current().Index(i))))
		}

		bound := yamltest.RequireSourceError(b, doc.Bind(niceyaml.NewSummary("schema violations", errs...)))

		b.Run(fmt.Sprintf("errors_%d", n), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, _ = bound.Excerpt()
			}
		})
	}
}

func BenchmarkFormatError_OneLine(b *testing.B) {
	for _, n := range []int{500, 4000} {
		// The excerpt marks the first problems of the line and counts the
		// rest, so the text grows with the tree alone.
		items := strings.TrimSuffix(strings.Repeat("0,", n), ",")
		doc := yamltest.FirstDocument(b, "["+items+"]\n")

		errs := make([]error, 0, n)
		for i := range n {
			errs = append(errs, niceyaml.NewError(fmt.Sprintf("v%d", i),
				niceyaml.AtPath(paths.Current().Index(i))))
		}

		err := doc.Bind(niceyaml.NewSummary("schema violations", errs...))

		b.Run(fmt.Sprintf("errors_%d", n), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_ = niceyaml.FormatError(err)
			}
		})
	}
}

func BenchmarkSourceBind_SentinelChain(b *testing.B) {
	source := errorTreeSource()
	sentinel := errors.New("invalid")

	for _, depth := range []int{400, 1600} {
		// Each level classifies the one below it with the sentinel, as a
		// caller does with fmt.Errorf("%w: %w", ErrSentinel, err).
		var err error = yamltest.ErrorAt("bad", "a")

		for range depth - 1 {
			err = fmt.Errorf("%w: %w", sentinel, err)
		}

		b.Run(fmt.Sprintf("depth_%d", depth), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_ = source.Bind(err).Error()
			}
		})
	}
}
