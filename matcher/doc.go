// Package matcher provides predicates over YAML documents. A [Matcher]
// reports whether a document meets a condition, such as a field that holds
// a given value or a source file whose path matches a pattern.
//
// Several APIs of the module take a Matcher:
//
//   - [go.jacobcolvin.com/niceyaml/schema.When] guards a schema resolver,
//     which then names its schema only for the documents that the matcher
//     accepts.
//   - [go.jacobcolvin.com/niceyaml/manifest.Claim] loads each document
//     that the matcher accepts as a kind, when the document does not have
//     a kind field.
//   - [go.jacobcolvin.com/niceyaml/manifest.WithIgnore] skips each
//     document that the matcher accepts.
//
// A matcher that cannot decide returns an error. The causes include a
// context that ended and an alias in the document that the path cannot
// follow. A file path pattern without a base directory is another cause. A
// [Content] matcher also returns the error of a value that fails the
// validation of its Go type. Each of these APIs fails the document with
// the error rather than treating it as a decline.
//
// # Matching Strategies
//
// Match documents by the scalar at a YAML path using [Content] or [Text].
// Each scalar has two readings, and they differ when the scalar looks like
// a number. Its text is the string that the document writes, so the text
// of version: 1.10 is "1.10". Its value is what YAML reads from that text,
// so the value of version: 1.10 is the number 1.1.
//
// Fields that name something, such as kind or apiVersion, are text even
// when they look like a number. [Content] compares a string with the text,
// and [Text] passes the text to a function that can test it for a prefix
// or a pattern. [Content] compares a number or a bool with the value, so
// 16 matches replicas: 0x10 and 1.0 matches version: 1. A quoted "2" is a
// string and does not match any number.
//
// A program can give the [niceyaml.Source] a rule that decodes a Go type,
// through [niceyaml.WithTypeRules]. [Content] then compares a want of that
// type with the value that the rule gives.
//
// Use [Exists] to match documents that hold a node at a path, whatever its
// value, when the presence of a field matters more than its content.
//
// Match documents by their source file using [FilePath], which tests the
// file path of the document against a glob pattern. [FilePath] suits
// directory conventions in which the location of a file implies its schema
// or its kind.
//
// A relative pattern such as "configs/*.yaml" applies under a base
// directory. Documents read from disk carry the absolute path of their
// file, so the pattern matches them however the caller spelled that path:
//
//	m := matcher.MustFilePath("configs/*.yaml")
//
//	source, err := niceyaml.NewSourceFromFile("./configs/app.yaml")
//
// The base is the working directory at the time [FilePath] runs.
// [WithBaseDir] names another base, such as the root of a project or the
// directory of a configuration file. A pattern that starts with "**"
// applies under the base too. So "**/values.yaml" matches that file at any
// depth of the project and in no other project. A rooted pattern such as
// "/**/k8s/*.yaml" does not use the base, so it matches a file in any
// location.
//
// Documents that carry a relative path, such as those from an [io/fs.FS],
// match by that path as written.
//
// # Composing Matchers
//
// Combine matchers with [All] (AND) and [Any] (OR) to build conditions
// from several matchers. For example, a matcher for a Kubernetes
// Deployment accepts one pair of apiVersion and kind:
//
//	apiVersion := paths.Doc().Child("apiVersion")
//	kind := paths.Doc().Child("kind")
//	m := matcher.All(
//	    matcher.Content(apiVersion, "apps/v1"),
//	    matcher.Content(kind, "Deployment"),
//	)
//
// Negate a matcher with [Not] to match the absence of a field, or to
// exclude a pattern:
//
//	m := matcher.All(
//	    matcher.MustFilePath("k8s/**"),
//	    matcher.Not(matcher.MustFilePath("k8s/vendor/**")),
//	)
//
// Not accepts every document that its matcher declines. [Content] and
// [Text] decline a document without the path, so a Not of either accepts
// such a document. Pair the Not with [Exists] in an All to require the
// field.
//
// # Schema Routing
//
// A resolver that [go.jacobcolvin.com/niceyaml/schema.When] guards reports
// [go.jacobcolvin.com/niceyaml/schema.ErrNoMatch] for each document that
// the matcher declines, so a [go.jacobcolvin.com/niceyaml/schema.Registry]
// moves on to its next resolver. When the matcher returns an error, the
// registry stops at that document rather than routing it to a later
// resolver.
//
// When the matcher declines a document,
// [go.jacobcolvin.com/niceyaml/schema.When] gives the description of the
// matcher as its reason, as the Descriptions section explains. So the
// error of a registry that no resolver applies to says what each guard
// expected:
//
//	app.yaml: no matching schema
//	├── no schema directive
//	└── applies only when $.kind is "Deployment"
//
// # Descriptions
//
// A matcher describes the documents that it accepts through [Describer].
// Of the APIs outside this package that take a matcher, only
// [go.jacobcolvin.com/niceyaml/schema.When] reads the description, as the
// Schema Routing section shows.
//
// Each matcher of this package builds its description from its arguments:
//
//   - [Content] reads `$.kind is "Deployment"`, with a string want in
//     quotes and any other want as Go formats it, such as 3, true, or 5s.
//   - [Text] reads `$.apiVersion passes a text test`.
//   - [Exists] reads `$.metadata exists`.
//   - [FilePath] reads `file path matches "menus/*.{yaml,yml}"`, with the
//     pattern as written.
//   - [All] and [Any] join the descriptions of their matchers with "and"
//     and "or". Beside another matcher, a description that itself joins
//     two or more others reads in parentheses.
//   - [Not] reads `not ($.metadata exists)`, with the description of its
//     matcher in parentheses.
//
// A [Func] does not have a description. An All or an Any does not have one
// either when it does not hold a matcher, or when one of its matchers does
// not have one. A Not does not have one when its matcher does not.
// [Described] gives any matcher a description in the words of the caller,
// and it replaces the description of a matcher of this package. A custom
// matcher describes itself by implementing Describer.
//
// A description holds only the text that the program wrote: the path, the
// want, and the pattern. The base directory of [FilePath] does not appear,
// but an absolute pattern names its own directory.
//
// When no resolver applies, the error of a registry declares the document
// at fault. So a server can show it to the author of the document. Such a
// server keeps absolute patterns out of its guards, or words them with
// Described.
//
// # Custom Matching Logic
//
// A [Func] makes tests that the other matchers cannot make. It can test
// for a null, a mapping, or a sequence, for a number in a range, or for
// two fields that must agree:
//
//	m := matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
//	    // Custom logic here.
//	    return true, nil
//	})
//
// Inside the function, select a node with [niceyaml.Node.At] and read it
// with [niceyaml.Node.Decode], which converts the scalar to the Go type
// that it fills. The decoded value can differ from the text and the YAML
// value that [Content] and [Text] read. A decode into a string reads
// version: 1.10 as "1.1". A decode into an int reads a quoted "2" as 2.
// [niceyaml.Node.Scalar] returns the text of a scalar as the document
// writes it. So it reads version: 1.10 as "1.10".
//
// Implement the [Matcher] interface for a custom matcher that several
// callers share, and the [Describer] interface to give it a description.
package matcher
