package schema

import (
	"strings"
)

// URL creates a [Ref] that names a schema by its HTTP or HTTPS URL. The
// Ref is a [Resolver] that names the URL for every document. A [Registry]
// fetches the URL once with the client that [WithHTTPClient] gave it, or
// with the loader of [WithLoader] whose prefix covers the URL. It reuses
// the compiled schema for every document that names it.
//
// URL lowercases the scheme of schemaURL and does not change the rest of
// it. A registry thus fetches and compiles a schema once, whatever the
// letter case of its scheme, and not once per spelling.
//
// URL is for a URL that the program itself writes, so it panics on an empty
// schemaURL, as [Loadable] panics on an empty key. A reference that the
// program reads from a command line might be empty or a file path. Pass
// such a reference to [FileOrURL], which returns an error instead. Pass a
// reference that a document holds, such as the one in a directive, to
// [RefBeside]. URL returns a [Ref], the type that a [Resolver] returns. A
// resolver that builds the URL from the document thus returns the Ref
// beside a nil error.
//
// A registry fetches only HTTP and HTTPS URLs. For a URL with any other
// scheme, such as a file:// URL, [Registry.Schema] and [Registry.Load]
// return an error that wraps [ErrLoad], whatever the registry has cached
// under the same key. For a local file, use [File].
//
// A fragment, such as the JSON pointer #/$defs/tasks or an anchor name,
// selects that subschema of the document that the URL names, as a $ref
// with the same fragment does. The registry caches each fragment apart, so
// it fetches the document once for each fragment that names it. An empty
// fragment names the whole document, so URL drops a trailing '#'.
//
// A $ref in the schema resolves against the URL. The registry fetches each
// HTTP or HTTPS URL that a reference names with the same client or loader.
// A reference to a file:// URL does not resolve, so a remote schema cannot
// read the local disk. A schema with a reference that does not resolve
// fails to load, as [Registry.Schema] describes.
//
// The registry sends the userinfo of the URL, such as a password, with
// each fetch of a URL that a reference names at the same scheme and host.
// It keeps the password out of the URLs that its errors name. A loader
// receives the userinfo too, and the registry quotes the error of a loader
// as it is, as [WithLoader] describes.
//
// A registry rejects a response body of more than the limit of
// [WithLoadLimit], [DefaultLoadLimit] by default, and a response with any
// status other than 200 OK. Either one fails to load with a [*LoadError]
// that holds a [*FetchError]. The client's Timeout and the context of the
// lookup bound each fetch. [Registry.Load] fetches the URL and returns the
// bytes of the whole document, whatever its fragment, for a caller that
// wants them rather than the compiled schema.
func URL(schemaURL string) Ref {
	if schemaURL == "" {
		panic("schema.URL: schema URL is empty")
	}

	key := normalizeScheme(schemaURL)
	if base, fragment, ok := strings.Cut(key, "#"); ok && fragment == "" {
		key = base
	}

	return Ref{key: key, url: true}
}

// normalizeScheme lowercases the scheme at the start of ref when "://"
// follows it. It does not change the rest of ref, because a URL path is
// case-sensitive. The registry keys its cache on the URL, so one spelling
// means one fetch and one compile. It returns a reference that does not
// start with a scheme and "://" unchanged. Such references include one
// without a scheme that holds "://" in its query, and an opaque mailto:
// URL.
func normalizeScheme(ref string) string {
	const sep = "://"

	i := strings.Index(ref, sep)
	if i < 0 || !isScheme(ref[:i]) {
		return ref
	}

	return strings.ToLower(ref[:i]) + ref[i:]
}

// isScheme reports whether s is a URL scheme as RFC 3986 defines one. Such
// a scheme is an ASCII letter followed by letters, digits, '+', '-', or
// '.'. A scheme does not hold a ':', so when a reference starts with a
// scheme and "://", the first "://" in it follows the scheme.
func isScheme(s string) bool {
	if s == "" {
		return false
	}

	for i := range len(s) {
		c := s[i]

		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
		case i > 0 && ((c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}

	return true
}
