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
// The parser also reads some text that YAML refuses, such as "[- 1]". For
// such text, [tokens.Tokenize] reports an invalid token. A run fails at its
// first invalid token before the parser reads the run, even when the parser
// refuses an earlier token of the run. The error has a message such as
// [FlowSequenceMessage]. [Failure.Err] describes the sentinels that some of
// these errors match.
package docparse
