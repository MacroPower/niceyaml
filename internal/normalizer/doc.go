// Package normalizer provides composable Unicode normalization for text
// search.
//
// A search for "cafe" should find "Café", and "uber" should match "ÜBER".
// Three Unicode properties defeat a byte comparison:
//
//   - A letter with a diacritic has different code points than the plain
//     letter.
//   - Lowercasing does not make every pair of case variants equal. For
//     example, it keeps "ß" and turns "SS" into "ss", but case folding
//     turns both into "ss".
//   - Fullwidth characters have different code points than their ASCII
//     counterparts.
//
// A [Normalizer] runs a pipeline with one stage for each property. [New]
// sets the stages of the pipeline. They run in a fixed order: width
// folding, diacritics removal, then case folding. The order of the options
// does not change that sequence.
//
// By default, the pipeline removes diacritics and case-folds text, but
// does not fold width:
//
//	n := normalizer.New()
//	n.Normalize("Café") // "cafe"
//
// Each [Option] turns one stage of the pipeline on or off.
package normalizer
