package httpfetch_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/httpfetch"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// The body limit of each Get in the tests, except in [TestGet_Unbounded].
const limit = 16

func TestGet(t *testing.T) {
	t.Parallel()

	const rawURL = "https://user:secret@example.com/s.json"

	tcs := map[string]struct {
		transport yamltest.RoundTripFunc
		err       error
		want      string
		status    int
	}{
		"body at the limit": {
			transport: yamltest.Respond(http.StatusOK, strings.Repeat("x", limit)),
		},
		"body past the limit": {
			transport: yamltest.Respond(http.StatusOK, strings.Repeat("x", limit+1)),
			status:    http.StatusOK,
			err:       niceyaml.ErrLimit,
			want:      "fetch https://user:xxxxx@example.com/s.json: response is larger than 16 bytes",
		},
		"status other than OK": {
			transport: yamltest.Respond(http.StatusServiceUnavailable, ""),
			status:    http.StatusServiceUnavailable,
			want:      "fetch https://user:xxxxx@example.com/s.json: status 503",
		},
		"body that does not read": {
			transport: yamltest.RespondBody(iotest.ErrReader(io.ErrUnexpectedEOF)),
			status:    http.StatusOK,
			err:       io.ErrUnexpectedEOF,
			want:      "fetch https://user:xxxxx@example.com/s.json: read response: unexpected EOF",
		},
		"no response": {
			transport: func(*http.Request) (*http.Response, error) {
				return nil, syscall.ECONNREFUSED
			},
			err:  syscall.ECONNREFUSED,
			want: "fetch https://user:xxxxx@example.com/s.json: connection refused",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			data, err := httpfetch.Get(t.Context(), tc.transport.Client(), rawURL, limit)
			if tc.want == "" {
				require.NoError(t, err)
				assert.Len(t, data, limit)

				return
			}

			require.EqualError(t, err, tc.want)

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			}

			fetchErr, ok := errors.AsType[*httpfetch.Error](err)
			require.True(t, ok)
			assert.Equal(t, "https://user:xxxxx@example.com/s.json", fetchErr.URL)
			assert.Equal(t, tc.status, fetchErr.StatusCode)
			assert.False(t, niceyaml.IsInvalid(err))
		})
	}
}

func TestGet_Unbounded(t *testing.T) {
	t.Parallel()

	// A limit of math.MaxInt reads a body of any size.
	body := strings.Repeat("x", 1<<20)
	client := yamltest.Respond(http.StatusOK, body).Client()

	data, err := httpfetch.Get(t.Context(), client, "https://example.com/s.json", math.MaxInt)
	require.NoError(t, err)
	assert.Len(t, data, len(body))
}

func TestTooLarge(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		noun  string
		want  string
		limit int
	}{
		"mebibytes": {noun: "response", limit: 10 << 20, want: "response is larger than 10 MiB"},
		"bytes":     {noun: "file", limit: 1000, want: "file is larger than 1000 bytes"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := httpfetch.TooLarge(tc.noun, tc.limit)
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, niceyaml.ErrLimit)
			assert.False(t, niceyaml.IsInvalid(err))

			limit, ok := errors.AsType[*niceyaml.LimitError](err)
			require.True(t, ok)
			assert.Equal(t, niceyaml.LimitError{Kind: niceyaml.LimitLoad, Max: tc.limit}, *limit)
		})
	}
}

func TestGet_ParseError(t *testing.T) {
	t.Parallel()

	// Get does not send a request for any of these URLs. Its error is a
	// URLError. Some of the URLs do not parse. A password that starts with
	// "/", "?" or "#" parses, but as an empty port and then a path, query
	// or fragment. A third slash after the scheme empties the host and
	// turns the userinfo into a path.
	tcs := map[string]struct {
		url string
		// The start of the error. An empty want stands for the start of an
		// error that names url as Redacted spells it.
		want string
	}{
		"invalid port":                           {url: "https://user:secret@example.com:port/x"},
		"invalid percent escape":                 {url: "https://user:secret@example.com/%zz"},
		"control character":                      {url: "https://user:secret@example.com/\x7f"},
		"password with a slash":                  {url: "https://user:secret/x@example.com/x"},
		"password with a question mark":          {url: "https://user:secret?x@example.com/x"},
		"password with a hash":                   {url: "https://user:secret#x@example.com/x"},
		"password starting with a slash":         {url: "https://user:/secret@example.com/x"},
		"password starting with a question mark": {url: "https://user:?secret@example.com/x"},
		"password starting with a hash":          {url: "https://user:#secret@example.com/x"},
		"username with an at sign":               {url: "https://jane@corp.com:/secret@example.com/x"},
		"empty authority":                        {url: "https:///user:secret@example.com/x"},
		"upper-case scheme and empty authority":  {url: "HTTPS:////user:secret@example.com/x"},
		"password and an empty host":             {url: "http://user:secret@/x"},
		"url with no password keeps the reason": {
			url:  "https://example.com:port/x",
			want: `parse URL "https://example.com:port/x": invalid port ":port" after host`,
		},
		"control character is quoted": {
			url:  "https://example.com/\x7f",
			want: `parse URL "https://example.com/\x7f": `,
		},
		// Get quotes only an http or https URL in a URLError. Redacted
		// finds a password after a leading "//" too, so Get withholds the
		// reason, as it does for an https URL with a password.
		"scheme-relative url is not named": {
			url:  "//user:secret@example.com/%zz",
			want: "parse URL: reason withheld",
		},
		// The parser reads an authority after a leading "//" as it does
		// after "://". So Get refuses a password with a "/" or "?" in a
		// scheme-relative URL where it refuses that password after "://".
		"scheme-relative password starting with a slash": {
			url:  "//user:/secret@example.com/x",
			want: `parse URL: empty port and a later "@" suggest`,
		},
		"scheme-relative password starting with a question mark": {
			url:  "//user:?secret@example.com/x",
			want: `parse URL: empty port and a later "@" suggest`,
		},
		"scheme-relative password with a slash": {
			url:  "//user:s3/cret@example.com/x",
			want: "parse URL: reason withheld",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := cmp.Or(tc.want, "parse URL "+strconv.Quote(httpfetch.Redacted(tc.url))+": ")

			_, err := httpfetch.Get(t.Context(), refusingClient(t), tc.url, limit)
			require.ErrorContains(t, err, want)

			urlErr, ok := errors.AsType[*httpfetch.URLError](err)
			require.True(t, ok, "want a URLError, got %T", err)
			assert.Equal(t, err.Error(), urlErr.Error())

			// Every password holds "cret", and "s3/cret" also holds "s3".
			// So these checks find either half of a password in the error.
			assert.NotContains(t, err.Error(), "s3")
			assert.NotContains(t, err.Error(), "cret")
		})
	}
}

// refusingClient returns a client that fails the test when it sends a
// request.
func refusingClient(t *testing.T) *http.Client {
	t.Helper()

	return yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("Get sent a request to host %q", r.URL.Host)

		return nil, errors.New("unexpected request")
	}).Client()
}

func TestGet_RedactsPasswordWithAtSign(t *testing.T) {
	t.Parallel()

	// A password with an "@" and then "/", "?" or "#" parses as a shorter
	// password and a host named after the text between them. Get sends the
	// request as parsed. The transport error names that host, as the error
	// of a dialer or a DNS lookup does, so Get omits the reason.
	tcs := map[string]string{
		"slash":               "https://user:p@host.invalid/tail@example.com/s.json",
		"question mark":       "https://user:p@host.invalid?tail@example.com/s.json",
		"hash":                "https://user:p@host.invalid#tail@example.com/s.json",
		"scheme-relative url": "//user:p@host.invalid/tail@example.com/s.json",
	}

	for name, rawURL := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client := yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("lookup " + r.URL.Host + ": no such host")
			}).Client()

			_, err := httpfetch.Get(t.Context(), client, rawURL, limit)
			require.ErrorContains(t, err, "fetch "+httpfetch.Redacted(rawURL)+": reason withheld")
			assert.NotContains(t, err.Error(), "host.invalid")
			assert.NotContains(t, err.Error(), "tail")
		})
	}
}

func TestGet_PasswordWithAtSignKeepsContextError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	client := yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("lookup %s: %w", r.URL.Host, r.Context().Err())
	}).Client()

	_, err := httpfetch.Get(ctx, client, "https://user:p@host.invalid/tail@example.com/s.json", limit)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, err.Error(), "host.invalid")
	assert.NotContains(t, err.Error(), "tail")
}

func TestGet_RedactsPasswordOnTransport(t *testing.T) {
	t.Parallel()

	// The dialer refuses every connection in place of a closed server, so
	// the test never dials a released port that another process might have
	// bound. The error of the client quotes the URL with a mask of its own
	// over the password. Get removes that URL and names the URL once, as
	// Redacted spells it.
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return nil, syscall.ECONNREFUSED
			},
		},
	}

	_, err := httpfetch.Get(t.Context(), client, "http://user:secret@127.0.0.1:8080/s.json", limit)
	require.ErrorIs(t, err, syscall.ECONNREFUSED)
	assert.NotContains(t, err.Error(), "secret")
	assert.NotContains(t, err.Error(), `Get "`)
	assert.Equal(t, 1, strings.Count(err.Error(), "xxxxx"))
}

func TestGet_NamesURLAsRedacted(t *testing.T) {
	t.Parallel()

	// Callers name the URL with Redacted, so Get spells it the same way in
	// its errors and does not re-encode it.
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	require.NoError(t, err)

	u.User = url.UserPassword("user", "secret")

	tcs := map[string]string{
		"password":                         u.String(),
		"space in the path":                server.URL + "/my schema.json",
		"password and a space in the path": u.String() + "/my schema.json",
	}

	for name, rawURL := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := httpfetch.Get(t.Context(), server.Client(), rawURL, limit)
			require.ErrorContains(t, err, "fetch "+httpfetch.Redacted(rawURL)+": status 404")
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestRedacted(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		url  string
		want string
	}{
		"password": {
			url:  "https://user:secret@example.com/s.json",
			want: "https://user:xxxxx@example.com/s.json",
		},
		"password keeps a space in the path": {
			url:  "https://user:secret@example.com/my schema.json",
			want: "https://user:xxxxx@example.com/my schema.json",
		},
		"password keeps non-ascii text in the path": {
			url:  "https://user:secret@example.com/ünï.json",
			want: "https://user:xxxxx@example.com/ünï.json",
		},
		"password keeps an at sign in the username": {
			url:  "https://jane@corp.com:secret@example.com/s.json",
			want: "https://jane@corp.com:xxxxx@example.com/s.json",
		},
		"password keeps the scheme case": {
			url:  "HTTPS://user:secret@example.com/s.json",
			want: "HTTPS://user:xxxxx@example.com/s.json",
		},
		"encoded password with a query and fragment": {
			url:  "https://user:s%40cret@example.com/s.json?q=1#f",
			want: "https://user:xxxxx@example.com/s.json?q=1#f",
		},
		"empty password": {
			url:  "https://user:@example.com/s.json",
			want: "https://user:xxxxx@example.com/s.json",
		},
		"user without password": {
			url:  "https://user@example.com/s.json",
			want: "https://user@example.com/s.json",
		},
		"no userinfo keeps its spelling": {
			url:  "file:///srv/my schema.json",
			want: "file:///srv/my schema.json",
		},
		"not a url": {
			url:  "embedded:0123abcd",
			want: "embedded:0123abcd",
		},
		"password in a url that does not parse": {
			url:  "https://user:secret@example.com/%zz",
			want: "https://user:xxxxx@example.com/%zz",
		},
		"password in a url with an invalid port": {
			url:  "https://user:secret@example.com:port/x",
			want: "https://user:xxxxx@example.com:port/x",
		},
		"password with a slash in a url that does not parse": {
			url:  "https://user:s3/cret@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password with a question mark in a url that does not parse": {
			url:  "https://user:s3?cret@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password with a hash in a url that does not parse": {
			url:  "https://user:s3#cret@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password starting with a slash": {
			url:  "https://user:/s3cret@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password starting with a question mark": {
			url:  "https://user:?s3cret@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password starting with a hash": {
			url:  "https://user:#s3cret@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"username with an at sign and a password starting with a slash": {
			url:  "https://jane@corp.com:/s3cret@example.com/x",
			want: "https://jane@corp.com:xxxxx@example.com/x",
		},
		"user without password and an empty port keeps its spelling": {
			url:  "https://jane@corp.com:/x",
			want: "https://jane@corp.com:/x",
		},
		"password with an at sign and then a slash": {
			url:  "https://user:p@ss/word@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password with an at sign and then a question mark": {
			url:  "https://user:p@ss?word@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password with an at sign and then a hash": {
			url:  "https://user:p@ss#word@example.com/x",
			want: "https://user:xxxxx@example.com/x",
		},
		"password and an at sign in the path redacts through the path": {
			url:  "https://user:pw@example.com/pkg@1.0/x",
			want: "https://user:xxxxx@1.0/x",
		},
		"password in a scheme-relative url": {
			url:  "//user:secret@example.com/x",
			want: "//user:xxxxx@example.com/x",
		},
		"password keeps a space in the path of a scheme-relative url": {
			url:  "//user:secret@example.com/my schema.json",
			want: "//user:xxxxx@example.com/my schema.json",
		},
		"password with a slash in a scheme-relative url": {
			url:  "//user:s3/cret@example.com/x",
			want: "//user:xxxxx@example.com/x",
		},
		"password starting with a slash in a scheme-relative url": {
			url:  "//user:/s3cret@example.com/x",
			want: "//user:xxxxx@example.com/x",
		},
		"password starting with a question mark in a scheme-relative url": {
			url:  "//user:?s3cret@example.com/x",
			want: "//user:xxxxx@example.com/x",
		},
		"password with an at sign and then a slash in a scheme-relative url": {
			url:  "//user:p@ss/word@example.com/x",
			want: "//user:xxxxx@example.com/x",
		},
		"at sign in the path of a url that parses keeps its spelling": {
			url:  "https://example.com:8443/pkg@1.0/s.json",
			want: "https://example.com:8443/pkg@1.0/s.json",
		},
		"password after an empty authority": {
			url:  "https:///user:secret@example.com/s.json",
			want: "https:///user:xxxxx@example.com/s.json",
		},
		"empty authority with no at sign keeps its spelling": {
			url:  "https:///s.json",
			want: "https:///s.json",
		},
		"file url with an at sign in the path keeps its spelling": {
			url:  "file:///srv/a:b@c.json",
			want: "file:///srv/a:b@c.json",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, httpfetch.Redacted(tc.url))
		})
	}
}

func TestIsHTTPURL(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		url  string
		want bool
	}{
		"http":                 {url: "http://example.com/s.json", want: true},
		"https":                {url: "https://example.com/s.json", want: true},
		"upper-case scheme":    {url: "HTTPS://example.com/s.json", want: true},
		"mixed-case scheme":    {url: "hTtP://example.com/s.json", want: true},
		"scheme alone":         {url: "https://", want: true},
		"file url":             {url: "file:///srv/s.json"},
		"scheme without slash": {url: "https:example.com"},
		"shorter than scheme":  {url: "http:/"},
		"relative path":        {url: "schemas/s.json"},
		"empty":                {url: ""},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, httpfetch.IsHTTPURL(tc.url))
		})
	}
}
