package httpfetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/limitread"
	"go.jacobcolvin.com/niceyaml/internal/quantity"
)

// URLError is the error of a URL that [Get] refuses before it sends a
// request. Its message starts with "parse URL". It names the URL only when
// the URL starts with http:// or https://, as [Get] describes.
type URLError struct {
	// Err holds the message and the cause of the refusal.
	Err error
}

// Error returns the message of Err.
func (e *URLError) Error() string {
	return e.Err.Error()
}

// Unwrap returns Err.
func (e *URLError) Unwrap() error {
	return e.Err
}

// Error is the error of a [Get] that does not refuse its URL and does not
// return a body. It wraps the cause.
type Error struct {
	// Err is why Get did not return a body.
	Err error
	// URL is the URL as [Redacted] spells it.
	URL string
	// StatusCode is the status of the response. It is 0 when Get did not
	// send a request or the client returned an error, such as for a
	// refused connection or a refused redirect.
	StatusCode int
}

// Error returns "fetch", the URL, and the message of Err.
func (e *Error) Error() string {
	return "fetch " + e.URL + ": " + e.Err.Error()
}

// Unwrap returns Err.
func (e *Error) Unwrap() error {
	return e.Err
}

// TooLarge returns the error of a text of more than limit bytes. The noun
// names the text in the message. For the noun "response" and a limit of
// 10<<20, the message is "response is larger than 10 MiB".
//
// The error wraps a [*niceyaml.LimitError] of [niceyaml.LimitLoad] with
// limit as its Max. So it matches [niceyaml.ErrLimit], as the error of a
// Source past its byte limit does. The error does not declare a document
// at fault, so [niceyaml.IsInvalid] reports false for it.
func TooLarge(noun string, limit int) error {
	return &sizeError{noun: noun, limit: &niceyaml.LimitError{Kind: niceyaml.LimitLoad, Max: limit}}
}

// sizeError is the error that [TooLarge] returns. It wraps the limit.
type sizeError struct {
	limit *niceyaml.LimitError
	noun  string
}

func (e *sizeError) Error() string {
	return e.noun + " is larger than " + quantity.Bytes(e.limit.Max)
}

// Unwrap returns the [*niceyaml.LimitError] of e.
func (e *sizeError) Unwrap() error {
	return e.limit
}

// Get sends an HTTP GET request for rawURL with client and returns the
// body. It refuses any status other than 200 OK and any body of more than
// limit bytes. The error of a body past the limit wraps the error of
// [TooLarge]. A limit of [math.MaxInt] reads a body of any size.
//
// Get refuses these URLs with a [*URLError] before it sends a request:
//
//   - A URL that does not parse.
//   - An http or https URL with an empty host. When a third slash follows
//     the scheme, the parser reads any userinfo as part of the path.
//   - A URL without a password whose host ends in a colon, when an "@"
//     follows the host. A password that starts with "/", "?" or "#" parses
//     that way. The parser reads the username as a host with an empty
//     port, and the password as part of a path, query or fragment. A
//     request for such a URL can send the password to a host named after
//     the user.
//
// Every other error is an [*Error].
//
// Errors name the URL as [Redacted] spells it, so a password that Redacted
// finds does not reach logs. Redacted keeps a username as written, so a
// token given as the username does reach logs.
//
// A [*URLError] quotes the URL only when the URL starts with http:// or
// https://, because Redacted can miss a password in other text. When a URL
// that does not parse holds a span that Redacted hides as a password, the
// error omits the reason. The reason can quote part of the password.
//
// A password that holds an unencoded "/", "?" or "#" can also parse as
// part of a URL that Get does not refuse. Get then sends the request to
// the host that the parser reads. Two forms of password parse that way:
//
//   - A password that starts with digits and then one of those delimiters
//     parses as a host with a valid port. Get cannot tell such a URL from
//     a URL with an "@" in its path, so its errors name the URL as
//     written.
//   - A password that holds an "@" and later one of those delimiters
//     parses as a shorter password and a host named after the text between
//     them. Get cannot tell such a URL from a URL with a password and an
//     "@" in its path. Its errors name the URL as Redacted spells it, and
//     Redacted hides the whole password. When the client returns an error,
//     Get omits the reason, because the reason can name the host. The
//     error of a failed DNS lookup names it, for example. When ctx has
//     ended, the error wraps the error of ctx in place of the reason.
func Get(ctx context.Context, client *http.Client, rawURL string, limit int) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		if _, ok := redactSpan(rawURL); ok {
			return nil, &URLError{
				Err: fmt.Errorf("%s: reason withheld because it can quote the password", parsePrefix(rawURL)),
			}
		}

		return nil, &URLError{Err: fmt.Errorf("%s: %w", parsePrefix(rawURL), reason(err))}
	}

	if namesNoHost(u, rawURL) {
		return nil, &URLError{Err: fmt.Errorf("%s: URL names no host", parsePrefix(rawURL))}
	}

	if hidesPassword(u, rawURL) {
		return nil, &URLError{Err: fmt.Errorf(
			`%s: empty port and a later "@" suggest a password with an unencoded "/", "?" or "#"`,
			parsePrefix(rawURL),
		)}
	}

	name := redacted(u, nil, rawURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, &Error{URL: name, Err: fmt.Errorf("create request: %w", reason(err))}
	}

	resp, err := client.Do(req)
	if err != nil {
		if splitsPassword(u, rawURL) {
			ctxErr := ctx.Err()
			if ctxErr != nil {
				return nil, &Error{URL: name, Err: ctxErr}
			}

			return nil, &Error{URL: name, Err: errors.New("reason withheld because it can quote the password")}
		}

		return nil, &Error{URL: name, Err: reason(err)}
	}
	defer resp.Body.Close() //nolint:errcheck // Best-effort close.

	if resp.StatusCode != http.StatusOK {
		return nil, &Error{URL: name, StatusCode: resp.StatusCode, Err: fmt.Errorf("status %d", resp.StatusCode)}
	}

	data, err := limitread.ReadAll(resp.Body, limit)
	if err != nil {
		return nil, &Error{URL: name, StatusCode: resp.StatusCode, Err: fmt.Errorf("read response: %w", err)}
	}

	if len(data) > limit {
		return nil, &Error{URL: name, StatusCode: resp.StatusCode, Err: TooLarge("response", limit)}
	}

	return data, nil
}

// parsePrefix returns the start of an error about a URL that [Get] refuses
// before it sends a request. It quotes rawURL as [Redacted] spells it when
// rawURL starts with http:// or https://. The first "://" of such a URL
// ends the scheme, so [Redacted] finds any password after it.
func parsePrefix(rawURL string) string {
	if !IsHTTPURL(rawURL) {
		return "parse URL"
	}

	return fmt.Sprintf("parse URL %q", Redacted(rawURL))
}

// reason returns the reason that err reports, without the URL that a
// [*url.Error] quotes before it. An error of [url.Parse] quotes the URL as
// the caller wrote it, with any password. The reason of such an error can
// quote the part of the URL that the parser rejects, but it does not quote
// the whole URL.
func reason(err error) error {
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		return urlErr.Err
	}

	return err
}

// IsHTTPURL reports whether rawURL starts with http:// or https://, in any
// letter case. A schema registry fetches only such a URL. The SchemaStore
// catalog keeps only the entries whose URL passes, so the registry does
// not refuse the URL of an entry for its scheme. IsHTTPURL does not parse
// rawURL, so [Get] can still refuse a URL that passes, such as one that
// does not parse.
func IsHTTPURL(rawURL string) bool {
	for _, prefix := range []string{"http://", "https://"} {
		if len(rawURL) >= len(prefix) && strings.EqualFold(rawURL[:len(prefix)], prefix) {
			return true
		}
	}

	return false
}

// Redacted returns rawURL with any password in its userinfo replaced by
// "xxxxx", for use in messages. It keeps every other byte as written,
// unlike [url.URL.Redacted], which re-encodes the URL. When Redacted does
// not find a password, it returns rawURL unchanged, so a name that is not
// a URL keeps its spelling.
//
// The parser can misread a password that holds an unencoded "/", "?" or
// "#". So Redacted replaces a wider span in these URLs:
//
//   - A URL that does not parse.
//   - An http or https URL with an empty host.
//   - A URL without a password whose host ends in a colon, when an "@"
//     follows the host.
//   - A URL with a password and an "@" after its authority.
//
// The span runs from the first colon after "://" or a leading "//" to the
// last "@". It covers a password that holds one of those delimiters, at
// its start or later, even after an "@" in the password. It can also cover
// text that is not a password, such as a port, or a host and path before
// an "@" in the path.
//
// A password that starts with digits and then one of those delimiters
// parses as a host with a valid port. Redacted cannot tell such a URL from
// a URL with an "@" in its path, so it returns the URL unchanged.
func Redacted(rawURL string) string {
	u, err := url.Parse(rawURL)

	return redacted(u, err, rawURL)
}

// redacted is [Redacted] for rawURL, given the u and err that [url.Parse]
// returns for it. [Get] calls it to name the URL that it already parsed.
func redacted(u *url.URL, err error, rawURL string) string {
	if err == nil && !namesNoHost(u, rawURL) && !hidesPassword(u, rawURL) {
		if _, ok := u.User.Password(); !ok {
			return rawURL
		}
	}

	name, _ := redactSpan(rawURL)

	return name
}

// splitsPassword reports whether u, parsed from rawURL, can hold part of a
// password after its userinfo. The parser ends the authority at the first
// "/", "?" or "#", and it splits the userinfo at the last "@" before that
// delimiter. So a password with an "@" and then one of those delimiters
// parses as a shorter password. The rest of the password becomes the host
// and part of the path, query or fragment. A URL with a password and an
// "@" after its authority can be such a URL.
func splitsPassword(u *url.URL, rawURL string) bool {
	_, ok := u.User.Password()

	return ok && atAfterAuthority(rawURL)
}

// namesNoHost reports whether u, parsed from rawURL, is an http or https
// URL with an empty host, as when a third slash follows the scheme. The
// parser then reads any userinfo as part of the path, and a request cannot
// reach a host. A file URL can also have an empty host, so the check skips
// any URL that [IsHTTPURL] rejects.
func namesNoHost(u *url.URL, rawURL string) bool {
	return u.Host == "" && IsHTTPURL(rawURL)
}

// atAfterAuthority reports whether rawURL holds an "@" after its
// authority. The authority ends at the first "/", "?" or "#" after "://"
// or a leading "//".
func atAfterAuthority(rawURL string) bool {
	start, ok := authorityStart(rawURL)
	if !ok {
		return false
	}

	rest := rawURL[start:]
	end := strings.IndexAny(rest, "/?#")

	return end >= 0 && strings.Contains(rest[end:], "@")
}

// hidesPassword reports whether u, parsed from rawURL, can hide a password
// that the parser did not read as one. The parser reads "user:/pass@host"
// after "://" as the host "user:" with an empty port and then the path
// "/pass@host". It reads a leading "?" or "#" in the password the same
// way. A username can hold an unencoded "@", so "jane@corp.com:/pass@host"
// reads as the user "jane" and the host "corp.com:".
//
// So a URL can hide a password when its userinfo lacks a password, its
// host ends in a colon, and an "@" follows the host. An authority seldom
// ends in an empty port, so the check seldom flags a URL without a
// password.
func hidesPassword(u *url.URL, rawURL string) bool {
	if _, ok := u.User.Password(); ok || !strings.HasSuffix(u.Host, ":") {
		return false
	}

	_, ok := redactSpan(rawURL)

	return ok
}

// redactSpan returns rawURL with everything from the first colon after
// "://" or a leading "//" to the last "@" replaced by "xxxxx". It also
// reports whether it found such a span. The span does not stop at the
// first "/", "?" or "#", because a password can hold one of them.
//
// [url.Parse] also splits the userinfo at the last "@" of the authority,
// and the password at the first colon. So in a URL that parses with a
// password and does not hold an "@" after its authority, the span is the
// password alone.
func redactSpan(rawURL string) (string, bool) {
	start, ok := authorityStart(rawURL)
	if !ok {
		return rawURL, false
	}

	rest := rawURL[start:]

	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return rawURL, false
	}

	colon := strings.Index(rest[:at], ":")
	if colon < 0 {
		return rawURL, false
	}

	return rawURL[:start+colon+1] + "xxxxx" + rest[at:], true
}

// authorityStart returns the index after a leading "//" of rawURL, or
// after its first "://". It reports false when rawURL does not hold either
// mark. [url.Parse] reads an authority there, after a leading "//" in a
// URL without a scheme and after "://" in a URL with one. A scheme does
// not hold a colon, so the first "://" ends it.
func authorityStart(rawURL string) (int, bool) {
	if strings.HasPrefix(rawURL, "//") {
		return len("//"), true
	}

	const sep = "://"

	i := strings.Index(rawURL, sep)
	if i < 0 {
		return 0, false
	}

	return i + len(sep), true
}
