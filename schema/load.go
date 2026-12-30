package schema

import (
	"fmt"

	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/internal/httpfetch"
)

// DefaultLoadLimit is the most bytes of a schema document that a
// [Registry] reads when [WithLoadLimit] does not set another limit.
// [Compile] refuses YAML of more than this many bytes.
const DefaultLoadLimit = 10 << 20

// WithLoadLimit is a [RegistryOption] that sets the most bytes of each
// schema document that the registry reads. The limit covers the file that
// a [Ref] from [File] or [FileFS] names and the URL that a Ref from [URL]
// names. It also covers each document that a $ref names. A document that
// holds more fails to load with a [*LoadError] that holds a [*FetchError]
// whose cause matches [niceyaml.ErrLimit]. The schema is at fault for that
// error, not the document that it validates, so [niceyaml.IsInvalid]
// reports false for it.
//
// The limit also covers the YAML text of each schema that the registry
// compiles, such as the bytes of a Ref from [Embedded] or [Loadable]. YAML
// text of more than the limit fails its compile with an error that matches
// [ErrCompile] and niceyaml.ErrLimit. The registry compiles JSON text from
// those Refs whatever its size.
//
// The go-yaml decoder takes several hundred times the size of its text in
// memory, so a YAML schema of 10 MiB can take gigabytes. A registry for
// untrusted documents sets a lower limit, as the Untrusted Documents
// section of the package documentation describes:
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(access),
//	    schema.WithLoadLimit(1<<20),
//	    schema.WithResolvers(schema.Directive()),
//	)
//
// The limit defaults to [DefaultLoadLimit]. [niceyaml.NoLimit] removes it,
// so the registry reads a document of any size. An n of zero or less does
// not change the limit. An unset field of a configuration thus keeps the
// default. Given more than once, the last option with a positive limit
// wins.
func WithLoadLimit(n int) RegistryOption {
	return func(c *registryConfig) {
		if n > 0 {
			c.loadLimit = n
		}
	}
}

// LoadError is the error of a [Registry] that could not load or compile
// the schema that a [Ref] names. [Registry.Schema] and [Registry.Load]
// return it, and so do [Registry.Lookup] and [Registry.Check], bound to
// the document. It matches [ErrLoad] or [ErrCompile], whichever Phase
// holds, and [errors.Is] and [errors.As] see through it to Err. Its
// message names the schema by [Ref.Name]:
//
//	load schema: "https://example.com/s": fetch https://example.com/s: status 404
//
// A program that shows the error to the author of a document, such as a
// server, can build a message of its own from the fields. The
// [*FetchError] of each document that did not load names the file or URL,
// including one that the [Access] refused. For a URL that the registry
// fetched, it holds the status of the response:
//
//	fetchErr, ok := errors.AsType[*schema.FetchError](err)
//	if ok && fetchErr.StatusCode == http.StatusNotFound {
//	    return errSchemaNotFound
//	}
type LoadError struct {
	// Err is why the schema did not load or compile. For a schema whose
	// $refs name documents that did not load, Err holds the error of each
	// such document, as [Registry.Schema] describes.
	Err error
	// Phase is [ErrLoad] for a schema that did not load, and [ErrCompile]
	// for one that did not compile.
	Phase error
	// Ref is the Ref that the resolver or the caller gave for the schema.
	// Its [Ref.Key] keeps any password in the userinfo of a URL, and
	// [Ref.Name] replaces the password, as the message does. Key is the
	// only method that keeps the password, and the Ref itself formats and
	// logs as its Name.
	Ref Ref
	// Dependencies names each document that the failed attempt reached, in
	// the form that [Schema.Dependencies] returns. A program that watches
	// its schema files watches these documents. When one of them changes,
	// the program passes it to [Registry.Invalidate] and checks the
	// document that named the schema again. Dependencies covers a failed
	// compile, where no [*FetchError] names the document at fault, such as
	// a $ref document that loaded but does not parse. It also names each
	// file and URL that the [Access] refused during the attempt, whether
	// the Ref or a $ref named it.
	//
	// Dependencies is nil when the registry did not attempt to load the
	// schema. A registry without an Access refuses a Ref that a document
	// named before any attempt. A Ref without a cache key, such as a Ref
	// from [URL] whose key is not an HTTP URL, fails before any attempt
	// too. Dependencies is also nil when the context of the request ended
	// before an attempt answered it, and for every error of
	// [Registry.Load].
	Dependencies []Ref
}

// Error returns the message of Phase, the name of the schema in quotes,
// and the message of Err.
func (e *LoadError) Error() string {
	return fmt.Sprintf("%v: %q: %v", e.Phase, e.Ref.Name(), e.Err)
}

// Is reports whether target is Phase.
func (e *LoadError) Is(target error) bool {
	return target == e.Phase
}

// Unwrap returns Err.
func (e *LoadError) Unwrap() error {
	return e.Err
}

// DetachErrors returns a copy of e with Err detached by detach. The copy
// keeps the other fields of e. [niceyaml.Detach] calls it.
func (e *LoadError) DetachErrors(detach func(error) error) error {
	c := *e
	c.Err = detach(e.Err)

	return &c
}

// FetchError is the error of one schema document that the registry did not
// load. The document is a file that the registry reads, an HTTP or HTTPS
// URL that it fetches, or the catalog that a
// [go.jacobcolvin.com/niceyaml/schema/schemastore.Store] reads or fetches.
// A [*LoadError] holds the FetchError of the schema that it names, or the
// FetchError of each failed document that a $ref names. [errors.As] finds
// one inside a join of several too.
//
// A FetchError names each such file or URL, whether the [Access] refused
// it or the read or fetch failed. The Err of a FetchError for a path that
// the Access does not allow matches [ErrFileNotAllowed]. It matches the
// same sentinel for a path that leads out of a file system, such as an
// absolute path.
//
// The Err of a FetchError for a URL that the Access does not allow is
// [ErrURLNotAllowed] itself. The registry did not send a request for that
// URL. For a redirect that the Access refuses, the registry sent the
// request for the URL that the FetchError names. Its Err wraps
// ErrURLNotAllowed after "redirect:" and names the refused hop. So
// [errors.Is] matches the sentinel for both, but only a URL that the
// registry never requested has the sentinel itself as its Err.
//
// The registry refuses a URL that is not an HTTP or HTTPS URL before any
// fetch. The error of such a URL does not hold a FetchError. An HTTP or
// HTTPS URL that does not parse fails before any fetch too. When the
// Access does not allow every URL, the Access refuses such a URL, and its
// FetchError has an Err of ErrURLNotAllowed. When the Access allows every
// URL, as [AllowAnyURL] and the Access from [Unrestricted] do, the fetch
// refuses it. Its error does not hold a FetchError.
//
// Off Windows, a drive-letter path on disk fails before any read with
// [fs.ErrInvalid] under an Access that allows any file, as the Access from
// [Unrestricted] does. A path that names a directory, or anything else
// that is not a regular file, fails with [fs.ErrInvalid] too.
//
// The message reads as "fetch https://example.com/s.json: status 404" for
// a URL and as "read /srv/schemas/s.json: ..." for a file. The message of
// a refused URL reads "fetch <url>: URL not allowed". The message of a
// refused path reads "read <path>: file not allowed: ...". Each keeps its
// verb, even though the registry did not fetch or read anything.
//
// A document can name a path through its directive. So the message renders
// as [go.jacobcolvin.com/niceyaml/escape.Line] draws it. Each tab becomes
// spaces. The other C0 control characters and DEL become their Unicode
// Control Pictures, such as "␛" for an escape. The C1 control characters,
// U+0080 through U+009F, do not have pictures, so each becomes U+FFFD, the
// replacement character. Each bidirectional embedding, override, or isolate
// becomes U+FFFD too, and so does each byte that is not valid UTF-8. URL
// and Err keep their text as written.
type FetchError struct {
	// Err is why the read or fetch of the document failed. It matches
	// [niceyaml.ErrLimit] for a document past the limit of
	// [WithLoadLimit].
	Err error
	// URL names the document. It holds an HTTP or HTTPS URL with any
	// password replaced by "xxxxx", or the path of a file.
	URL string
	// StatusCode is the HTTP status of the response, or 0 when the registry
	// did not receive a response, as for a file. A response with status 200
	// OK keeps 200 when the read of its body failed or the body held more
	// than the limit.
	StatusCode int
}

// Error returns "fetch" for an HTTP or HTTPS URL and "read" otherwise,
// then the URL and the message of Err.
func (e *FetchError) Error() string {
	verb := "read "
	if httpfetch.IsHTTPURL(e.URL) {
		verb = "fetch "
	}

	if e.Err == nil {
		return escape.Line(verb + e.URL)
	}

	return escape.Line(verb + e.URL + ": " + e.Err.Error())
}

// Unwrap returns Err.
func (e *FetchError) Unwrap() error {
	return e.Err
}

// DetachErrors returns a copy of e with Err detached by detach. The copy
// keeps the other fields of e. [niceyaml.Detach] calls it.
func (e *FetchError) DetachErrors(detach func(error) error) error {
	c := *e
	c.Err = detach(e.Err)

	return &c
}

// readError returns the [*FetchError] of the file at name, whose read
// failed with err.
func readError(name string, err error) error {
	return &FetchError{URL: name, Err: err}
}
