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
// directory, which is the working directory unless [WithBaseDir] names
// another. A rooted pattern such as "/**/k8s/*.yaml" matches a file in any
// location.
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
// A Not of [Content] or [Text] also accepts a document without the path.
// Pair it with [Exists] to require the field, as [Not] shows.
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
// matcher as its reason. So the error of a registry that no resolver
// applies to says what each guard expected:
//
//	app.yaml: no matching schema
//	├── no schema directive
//	└── applies only when $.kind is "Deployment"
//
// # Descriptions
//
// A matcher describes the documents that it accepts through [Describer].
// Each matcher of this package builds its description from its arguments:
//
//   - [Content] reads `$.kind is "Deployment"`.
//   - [Text] reads `$.apiVersion passes a text test`.
//   - [Exists] reads `$.metadata exists`.
//   - [FilePath] reads `file path matches "menus/*.{yaml,yml}"`.
//   - [All] and [Any] join the descriptions of their matchers with "and"
//     and "or".
//   - [Not] reads `not ($.metadata exists)`.
//
// A [Func] does not have a description. An All, an Any, or a Not that
// holds a matcher without a description does not have one either.
// [Described] gives any matcher a description in the words of the caller,
// and it replaces the description of a matcher of this package. A custom
// matcher describes itself by implementing Describer.
//
// A description holds only the text that the program wrote: the path, the
// want, and the pattern. The base directory of [FilePath] does not appear,
// but an absolute pattern names its own directory.
//
// When no resolver applies, the error of a registry holds the description
// of each guard, and it declares the document at fault. So a server can
// show it to the author of the document. Such a server keeps absolute
// patterns out of its guards, or words them with Described.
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
// Inside the function, select a node with [niceyaml.Node.At]. Read its
// value with [niceyaml.Node.Decode], or the text of a scalar as the
// document writes it with [niceyaml.Node.Scalar].
//
// Implement the [Matcher] interface for a custom matcher that several
// callers share, and the [Describer] interface to give it a description.
package matcher
