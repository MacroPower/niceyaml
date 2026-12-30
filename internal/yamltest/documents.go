package yamltest

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/paths"
)

// FirstDocument returns the root [*niceyaml.Node] of the first document of
// a YAML input, from a [*niceyaml.Source] created with opts, such as
// [niceyaml.WithReferences]. It reads the documents that
// [niceyaml.Source.Documents] returns. That method leaves out an empty
// document beside one with content, and it returns one empty document for
// an input without content.
//
// The test fails when the first document did not parse.
func FirstDocument(tb testing.TB, input string, opts ...niceyaml.SourceOption) *niceyaml.Node {
	tb.Helper()

	docs := niceyaml.NewSourceFromString(input, opts...).Documents()
	require.NotEmpty(tb, docs, "no documents found in input")
	require.NoError(tb, docs[0].Err())

	return docs[0]
}

// At scopes n to the node that path selects, through [niceyaml.Node.At].
// The test fails when the path does not select a node.
func At(tb testing.TB, n *niceyaml.Node, path paths.Path) *niceyaml.Node {
	tb.Helper()

	scoped, err := n.At(path)
	require.NoError(tb, err)

	return scoped
}

// AtOrSelf returns n for a path without a selector, and the
// [*niceyaml.Node] that [At] scopes to path for any other path. A table
// case then names a path only when it checks a scoped Node.
func AtOrSelf(tb testing.TB, n *niceyaml.Node, path paths.Path) *niceyaml.Node {
	tb.Helper()

	if path.Len() == 0 {
		return n
	}

	return At(tb, n, path)
}

// Documents returns the root [*niceyaml.Node] of each document of source
// that [niceyaml.Source.Documents] returns. That method leaves out an
// empty document beside one with content. The test fails unless it returns
// n documents. A document that did not parse keeps its place, and a test
// reads its error through [niceyaml.Node.Err].
func Documents(tb testing.TB, source *niceyaml.Source, n int) []*niceyaml.Node {
	tb.Helper()

	docs := source.Documents()
	require.Len(tb, docs, n)

	return docs
}

// AllDocuments returns the root [*niceyaml.Node] of every document of
// source that [niceyaml.Source.AllDocuments] returns. That method includes
// each empty document and each document that did not parse. The test fails
// unless it returns n documents.
func AllDocuments(tb testing.TB, source *niceyaml.Source, n int) []*niceyaml.Node {
	tb.Helper()

	docs := source.AllDocuments()
	require.Len(tb, docs, n)

	return docs
}

// Document returns the root [*niceyaml.Node] of the single document of
// source, through [niceyaml.Source.Document]. The test fails when the
// source does not hold exactly one document, or when that document did not
// parse.
func Document(tb testing.TB, source *niceyaml.Source) *niceyaml.Node {
	tb.Helper()

	doc, err := source.Document()
	require.NoError(tb, err)

	return doc
}

// Bind binds err to the single document of source through
// [niceyaml.Node.Bind]. The test fails when the source does not hold
// exactly one document.
func Bind(tb testing.TB, source *niceyaml.Source, err error) error {
	tb.Helper()

	return Document(tb, source).Bind(err)
}

// Layers merges layers through [niceyaml.NewSourceFromLayers] with the
// context of the test, and returns the merged [*niceyaml.Source]. The test
// fails when the merge returns an error, such as for a layer that does not
// parse.
func Layers(tb testing.TB, layers ...niceyaml.Layer) *niceyaml.Source {
	tb.Helper()

	merged, err := niceyaml.NewSourceFromLayers(tb.Context(), layers)
	require.NoError(tb, err)

	return merged
}

// FirstDocumentWithPath returns the [*niceyaml.Node] that [FirstDocument]
// returns for input, from a [*niceyaml.Source] with the file path
// filePath.
//
// The test fails when the first document did not parse.
func FirstDocumentWithPath(tb testing.TB, input, filePath string) *niceyaml.Node {
	tb.Helper()

	return FirstDocument(tb, input, niceyaml.WithFilePath(filePath))
}

// UnparsedDocument returns the [*niceyaml.Node] of the single document of
// a YAML input that does not parse, from a [*niceyaml.Source] created with
// opts. It reads the documents that [niceyaml.Source.AllDocuments]
// returns. The test fails when the input does not hold exactly one
// document, or when that document parsed.
func UnparsedDocument(tb testing.TB, input string, opts ...niceyaml.SourceOption) *niceyaml.Node {
	tb.Helper()

	docs := niceyaml.NewSourceFromString(input, opts...).AllDocuments()
	require.Len(tb, docs, 1)
	require.Error(tb, docs[0].Err())

	return docs[0]
}

// References returns the [niceyaml.WithReferences] option for a
// [*niceyaml.Source] created from each input, in the order of inputs. An
// alias in the source under test then names an anchor that an input
// defines:
//
//	doc := yamltest.FirstDocument(t, "server: *base\n", yamltest.References("base: &base {port: 80}\n"))
func References(inputs ...string) niceyaml.SourceOption {
	refs := make([]*niceyaml.Source, 0, len(inputs))
	for _, input := range inputs {
		refs = append(refs, niceyaml.NewSourceFromString(input))
	}

	return niceyaml.WithReferences(refs...)
}

// NoSizeLimits returns [niceyaml.WithoutLimits], followed by opts. The
// option turns off each byte limit and the depth limit of a
// [*niceyaml.Source]. A test or a benchmark that reads a large or deeply
// nested document passes it:
//
//	doc := yamltest.FirstDocument(b, input, yamltest.NoSizeLimits()...)
//
// The option does not turn off the alias limit.
func NoSizeLimits(opts ...niceyaml.SourceOption) []niceyaml.SourceOption {
	return append([]niceyaml.SourceOption{niceyaml.WithoutLimits()}, opts...)
}
