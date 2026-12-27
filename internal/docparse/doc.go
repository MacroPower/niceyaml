// Package docparse parses a stream of YAML tokens into documents.
//
// Each parse reads the tokens with the copy of go-yaml's parser in
// internal/yamlparse, which this doc calls the go-yaml parser.
//
// The go-yaml parser rejects or misreads some valid YAML. It rejects a
// comment on a line of its own in several places. One bad document also
// costs it the whole stream.
//
// The parser also reads some text that YAML refuses. It takes a "-" on the
// line of a tag, as in "a: !t - 1". It takes a "-" that starts an entry
// inside a flow collection, as in "[- 1]". It reads a "-" right before a
// flow indicator as a plain scalar, as in "[-]". It reads a plain scalar
// in a flow collection that holds a flow indicator, as in "[a}]". It reads
// a flow indicator into the name of an anchor or an alias, as in "[&x} 1]"
// and "a: &x, 1". It takes the token after a "&" or a "*" without a name
// as the name, as in "a: & 1". It takes a block scalar in a flow
// collection, as in "[x, |\n  a\n]". After an explicit key, it takes a "-"
// that starts a line of a flow collection at or left of an indent. That
// indent is the indent of the block node that holds the collection, as in
// "key: {? A\n- b}". [tokens.Tokenize] reports each such token as an
// invalid token. The parser refuses a run with an invalid token before it
// reads the run. So the first invalid token of a run fails the run, also
// when the parser refuses an earlier token of the run. The parser can
// refuse a run at the invalid token of a "-", a plain scalar, an anchor,
// an alias, or a block scalar header above. The error of such a run
// matches a sentinel, such as [ErrTagSequence]. The "-" after an explicit
// key fails with [FlowIndentMessage], and the "&" or the "*" without a
// name fails with [NamelessMessage]. A "%" that opens a plain scalar is an
// invalid token too. It fails with [FlowDirectiveMessage] in a flow
// collection, as in "[%x]", and with [PercentMessage] elsewhere, as in "a:
// %x". None of these messages has a sentinel.
//
// [Parse] avoids the faults of the parser. It cuts the stream into runs
// that each parse on their own, and drops the comments that make the
// parser reject or misread valid YAML. For each document of a run that
// does not parse, Parse puts a stand-in into the file. The [Result] holds
// the file, the copies of the tokens the parser read, and a [Failure] for
// each run that did not parse. [ParseLimits] also fails a run past a byte
// limit or a depth limit before the parser reads it. It can fail a run
// that holds a character that YAML does not allow, such as U+0001, the
// same way. [Fail] gives the Result of a stream that the caller refuses
// before the parse, with one stand-in for the whole stream.
//
// The parser cuts the comments and directives above a header, and the
// comments after a "..." marker, into nodes of their own.
// [Result.Documents] folds those nodes into the documents they belong to
// and pairs each [Document] with its tokens and the lines it covers.
package docparse
