// Package yamlparse is a copy of the parser of go-yaml, which every parse
// that reads a document as niceyaml reads it runs.
//
// The copy holds the files of go-yaml's parser package at the commit that
// UPSTREAM_COMMIT names. The sync.sh script copies them from a checkout of
// go-yaml at that commit. It rewrites the package clause, and it points the
// import of go-yaml's internal errors package at the stand-in for it in
// internal/yamldecode/errors. So a syntax error of the copy is a
// [*github.com/goccy/go-yaml.SyntaxError], as one of go-yaml's parser is.
// The script also ports go-yaml's parser tests and their test data. The copy
// builds on the go-yaml module that go.mod requires for the ast, lexer, and
// token packages. So the commit of the copy must match that version.
// LICENSE holds the license of go-yaml.
//
// Each diff under patches fixes a defect of go-yaml's parser. After it
// copies the files, the sync.sh script applies each diff, in the order of
// the names. A change to a copied file goes into a diff of its own, so the
// next sync keeps it. With the diffs, the copy differs from go-yaml as
// follows:
//
//   - An explicit key in a flow collection can hold a flow collection, with
//     or without an anchor and a tag, as in "{? &x {a: b}: c}" and
//     "[? !!map {a: b}]". Go-yaml refuses such a key, or it reads its tag
//     as the key and drops the collection. A block mapping still refuses
//     such a key. A ":" after the collection takes the value of the key. A
//     key without a ":", or with a ":" that a "," or the end of the
//     collection follows, takes a null. A key inside that collection can
//     repeat a key of the mapping that holds the pair. The nodes inside it
//     take paths through "?", such as "$.?.a". Two collection keys repeat
//     each other when their contents match, whatever their quotes and
//     comments, as two scalar keys do.
//   - A "," ends the single pair of a flow sequence at any column, as in
//     "[ a: 1\n  , b]". Go-yaml reads a "," at the column of the pair's key,
//     or of its "?", as one more key. So go-yaml refuses the text.
//   - The single pair of a flow sequence takes a null when a "," or a "]"
//     follows its ":", as in "[a: ]" and "[a: , b]". Go-yaml reads that ","
//     or "]" as the value of the pair, and it refuses the text. It gives
//     the pair a null only when the "]" stands left of the key, as in
//     "[a:\n]". An explicit key without a value in a flow sequence takes a
//     null the same way, with or without its ":", as in "[? a]" and
//     "[? a: ]". The null takes its position from the ":", or from the key
//     when the pair has no ":". For a key with a tag or an anchor, that
//     position comes from the key scalar, not from the tag or the anchor.
//   - In a flow collection, a tag right after a "?" at the end of its line
//     tags the scalar of the key on a later line, as in
//     "[? !t # c\n a: b]". Go-yaml groups a tag only with a scalar on its
//     own line. So it reads such a tag as the tag of a null key, and it
//     reads "[? !t\n a]" as [{null: a}]. A comment line between the tag
//     and the scalar keeps the go-yaml reading in each parse mode, and so
//     does a ":", a ",", or a closing bracket after the tag. An anchor
//     between the "?" and the tag keeps the go-yaml refusal of
//     "[? &x !t\n a]". A tag after the "?" of a block mapping takes only a
//     scalar on its own line, as in go-yaml.
//
// # Sync
//
// To sync the copy:
//
//  1. Check out the new commit in a clone of go-yaml.
//  2. Require the new commit of go-yaml in go.mod. The copies of go-yaml's
//     scanner in internal/yamlscan and of its decoder in internal/yamldecode
//     build on the same module, so sync those copies too.
//  3. Run sync.sh with the path of the clone, and fix each diff that does not
//     apply.
//  4. Run the tests of this package. The corpus test parses each input of
//     the corpus of internal/yamlscan with the copy and with go-yaml's
//     parser. It finds the same tree and the same error on each input, from
//     the tokens of go-yaml's lexer and from those of internal/yamlscan.
package yamlparse
