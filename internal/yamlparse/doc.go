// Package yamlparse is a copy of the parser of go-yaml. Every parse that
// reads a document as niceyaml reads it runs this copy.
//
// The copy holds the files of go-yaml's parser package at the commit that
// UPSTREAM_COMMIT names. The sync.sh script copies them from a checkout of
// go-yaml at that commit. It rewrites the package clause, and it points
// the import of go-yaml's internal errors package at the stand-in for it
// in internal/yamldecode/errors. So a syntax error of the copy is a
// [*github.com/goccy/go-yaml.SyntaxError], as one of go-yaml's parser is.
// The script also ports go-yaml's parser tests and their test data.
//
// The copy builds on the go-yaml module that go.mod requires for the ast
// and token packages. So the commit of the copy must match that version.
// LICENSE holds the license of go-yaml.
//
// Each diff under patches holds the fixes of one area. They fix defects of
// go-yaml's parser or of an earlier diff. After it copies the files and
// ports the tests, the sync.sh script applies each diff, in the order of
// their numbers. So a diff can change the ported tests too. Put a change to
// a copied file into the diff of its area, so that the next sync keeps it.
// The other Go files of the package belong to niceyaml, and a sync leaves
// them as they are.
//
// The diffs make the copy read YAML 1.2 where go-yaml's parser misreads
// it. The copy reads keys that go-yaml refuses, such as flow collection
// keys and empty keys. It refuses texts that YAML refuses and go-yaml
// reads, such as a node with two tags. It keeps comments that go-yaml
// drops, and it gives the nodes of a key the path of that key.
// [ParseBytes] reads the tokens of the scanner of internal/yamlscan, where
// go-yaml's ParseBytes reads the tokens of go-yaml's lexer. The tests of
// the package hold a case for each such reading, with a comment where the
// case alone does not say what go-yaml does.
//
// # Sync
//
// To sync the copy:
//
//  1. Check out the new commit in a clone of go-yaml.
//  2. Require the new commit of go-yaml in go.mod. The copies of go-yaml's
//     scanner in internal/yamlscan, of its decoder in internal/yamldecode,
//     and of its encoder in internal/yamlencode build on the same module,
//     so sync those copies too.
//  3. Run sync.sh with the path of the clone, and fix each diff that does
//     not apply. The script copies the files and ports the tests before it
//     applies the diffs.
//  4. Run the tests of this package. The corpus test parses each input of
//     the corpus of internal/yamlscan with the copy and with go-yaml's
//     parser. It finds the same tree and the same error on each input,
//     from the tokens of internal/yamlscan. The inputs of patchedInputs in
//     the test are the exception. For each of them, the map names the
//     patch that changes its reading and the readings that differ. By
//     default, every reading differs. An entry can limit the difference to
//     the readings that keep comments or to those that drop comments. It
//     can also limit it to the readings of the tokens of the scanner as it
//     returns them. Both parsers then read the input alike from the tokens
//     that tokens.ForParser returns. The test expects the two parses to
//     differ in the readings that the map names, so an entry that a sync
//     makes stale fails the test.
package yamlparse
