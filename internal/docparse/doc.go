// Package docparse parses a stream of YAML tokens into documents.
//
// Each parse reads the tokens with the copy of go-yaml's parser in
// internal/yamlparse, which this doc calls the go-yaml parser. That parser
// refuses a whole stream for one bad document.
//
// [Parse] keeps a bad document from failing the whole stream. It cuts the
// stream into runs that each parse on their own. For each document of a
// run that does not parse, Parse puts a stand-in into the file. The
// [Result] holds the file, the copies of the tokens that the parser read,
// and a [Failure] for each run that did not parse.
//
// [ParseLimits] also fails a run past a byte limit or a depth limit before
// the parser reads it. It can fail a run that holds a character that YAML
// does not allow, such as U+0001, the same way. [Fail] returns the Result
// of a stream that the caller refuses before the parse. That Result holds
// one stand-in for the whole stream.
//
// # Documents
//
// The parser cuts the comments and directives above a header, and the
// comments after a "..." marker, into nodes of their own.
// [Result.Documents] folds those nodes into the documents they belong to.
// It pairs each [Document] with its tokens and the lines it covers.
//
// # Invalid Tokens
//
// The parser also reads some text that YAML refuses:
//
//   - A "-" on the line of a tag, as in "a: !t - 1".
//   - A "-" that starts an entry inside a flow collection, as in "[- 1]".
//   - A "-" right before a flow indicator, as in "[-]". The parser reads
//     it as a plain scalar.
//   - A plain scalar in a flow collection that holds a flow indicator, as
//     in "[a}]".
//   - A flow indicator in the name of an anchor or an alias, as in "[&x}
//     1]" and "a: &x, 1".
//   - A "&" or a "*" without a name, as in "a: & 1". The parser takes the
//     token after it as the name.
//   - A block scalar in a flow collection, as in "[x, |\n  a\n]".
//   - A "-" that starts a line of a flow collection after an explicit key,
//     as in "key: {? A\n- b}". The "-" stands at or left of the indent of
//     the block node that holds the collection.
//
// [tokens.Tokenize] reports each such token as an invalid token. The
// parser refuses a run with an invalid token before it reads the run. So
// the first invalid token of a run fails the run, even when the parser
// refuses an earlier token of the run.
//
// The error of a run that fails at such a token matches a sentinel, such
// as [ErrTagSequence], with two exceptions. The "-" after an explicit key
// fails with [FlowIndentMessage], and the "&" or the "*" without a name
// fails with [NamelessMessage]. Neither message has a sentinel.
//
// A "%" that opens a plain scalar is an invalid token too. It fails with
// [FlowDirectiveMessage] in a flow collection, as in "[%x]", and with
// [PercentMessage] elsewhere, as in "a: %x". Neither message has a
// sentinel.
package docparse
