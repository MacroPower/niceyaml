package schemastore_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/capture"
	"go.jacobcolvin.com/niceyaml/internal/filepaths"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/schema"
	"go.jacobcolvin.com/niceyaml/schema/schemastore"
)

// catalogURL is the URL that the stores of these tests fetch their catalog
// from.
const catalogURL = "https://example.com/catalog.json"

// The URLs of the schemas that testCatalog and workflowCatalog name.
const (
	testSchemaURL     = "https://example.com/test.json"
	workflowSchemaURL = "https://example.com/github-workflow.json"
)

// The catalogs, the transport, and the error that tests share.
var (
	// A transport function that answers every URL with status 500.
	serverError = yamltest.Respond(http.StatusInternalServerError, "")

	// The error that raisedByLookup reports for a lookup that returns.
	errLookupReturned = errors.New("lookup returned")

	// A one-entry catalog whose pattern matches every .yaml file.
	testCatalog = schemastore.Catalog{
		Schemas: []schemastore.CatalogEntry{
			{
				Name:      "Test",
				URL:       testSchemaURL,
				FileMatch: []string{"*.yaml"},
			},
		},
	}

	// A one-entry catalog whose pattern matches the .yaml files of a
	// GitHub workflows directory.
	workflowCatalog = schemastore.Catalog{
		Schemas: []schemastore.CatalogEntry{
			{
				Name:      "GitHub Workflow",
				URL:       workflowSchemaURL,
				FileMatch: []string{".github/workflows/*.yaml"},
			},
		},
	}

	// A catalog with an entry for GitHub workflows, an entry for Docker
	// Compose files, and an entry that matches every .yaml file.
	toolsCatalog = schemastore.Catalog{
		Schemas: []schemastore.CatalogEntry{
			{
				Name:      "GitHub Workflow",
				URL:       "https://json.schemastore.org/github-workflow.json",
				FileMatch: []string{".github/workflows/*.yaml"},
			},
			{
				Name:      "Docker Compose",
				URL:       "https://json.schemastore.org/docker-compose.json",
				FileMatch: []string{"docker-compose.yaml", "docker-compose.yml"},
			},
			{
				Name:      "Generic",
				URL:       "https://example.com/generic.json",
				FileMatch: []string{"*.yaml"},
			},
		},
	}

	// A catalog whose first entry matches every .yaml file and whose
	// second matches one file name.
	layeredCatalog = schemastore.Catalog{
		Schemas: []schemastore.CatalogEntry{
			{Name: "Generic", URL: "https://example.com/generic.json", FileMatch: []string{"*.yaml"}},
			{Name: "Specific", URL: "https://example.com/specific.json", FileMatch: []string{"myapp.yaml"}},
		},
	}
)

func TestStore_FindMatch(t *testing.T) {
	t.Parallel()

	catalog := schemastore.Catalog{
		Schemas: []schemastore.CatalogEntry{
			{
				Name:      "GitHub Workflow",
				URL:       "https://json.schemastore.org/github-workflow.json",
				FileMatch: []string{".github/workflows/*.yml", ".github/workflows/*.yaml"},
			},
			{
				Name:      "Dependabot",
				URL:       "https://json.schemastore.org/dependabot-2.0.json",
				FileMatch: []string{".github/dependabot.yml", ".github/dependabot.yaml"},
			},
			{
				Name:      "JSON Schema Draft 7",
				URL:       "https://json.schemastore.org/schema.json",
				FileMatch: []string{"*.json"}, // JSON only, no YAML.
			},
			{
				Name:      "No file match",
				URL:       "https://json.schemastore.org/no-match.json",
				FileMatch: nil,
			},
			{
				Name:      "CircleCI",
				URL:       "https://json.schemastore.org/circleciconfig.json",
				FileMatch: []string{"**/.circleci/config.{yml,yaml}"},
			},
			{
				Name:      "Not YAML",
				URL:       "https://json.schemastore.org/not-yaml.json",
				FileMatch: []string{"*.{toml,ini}"},
			},
			{
				Name:      "Issue Template",
				URL:       "https://json.schemastore.org/github-issue-forms.json",
				FileMatch: []string{"**/.github/ISSUE_TEMPLATE/!(config).yml"}, // Extglob only.
			},
			{
				Name:      "Mixed Patterns",
				URL:       "https://json.schemastore.org/mixed.json",
				FileMatch: []string{"**/mixed/!(config).yml", "**/mixed/*.yaml"},
			},
			{
				Name:      "Compose Overrides",
				URL:       "https://json.schemastore.org/compose-overrides.json",
				FileMatch: []string{"**/compose/*.yml", "!docker-compose.yml"},
			},
			{
				Name:      "Local File",
				URL:       "file:///schemas/local.json", // The registry fetches only HTTP.
				FileMatch: []string{"**/local/*.yaml"},
			},
			{
				Name:      "Uppercase Scheme",
				URL:       "HTTPS://json.schemastore.org/upper.json",
				FileMatch: []string{"**/upper/*.yaml"},
			},
			{
				Name:      "No URL",
				URL:       "", // The registry has nothing to fetch.
				FileMatch: []string{"**/no-url/*.yaml"},
			},
		},
	}

	tcs := map[string]struct {
		filePath string
		want     string // Name of the matching entry, or "" for no match.
	}{
		"no match for an entry with a file URL": {filePath: "repo/local/config.yaml"},
		"no match for an entry without a URL":   {filePath: "repo/no-url/config.yaml"},
		"matches an entry with an uppercase HTTPS scheme": {
			filePath: "repo/upper/config.yaml",
			want:     "Uppercase Scheme",
		},
		"matches brace alternative yml": {
			filePath: ".circleci/config.yml",
			want:     "CircleCI",
		},
		"matches brace alternative yaml": {
			filePath: "repo/.circleci/config.yaml",
			want:     "CircleCI",
		},
		"no match for brace alternatives without a yaml extension": {filePath: "settings.toml"},
		"matches github workflow yaml": {
			filePath: ".github/workflows/ci.yaml",
			want:     "GitHub Workflow",
		},
		"matches github workflow yml": {
			filePath: ".github/workflows/build.yml",
			want:     "GitHub Workflow",
		},
		"matches github workflow under an absolute repo path": {
			filePath: "/home/user/repo/.github/workflows/ci.yaml",
			want:     "GitHub Workflow",
		},
		"matches dependabot yaml": {
			filePath: ".github/dependabot.yaml",
			want:     "Dependabot",
		},
		"matches dependabot yml": {
			filePath: ".github/dependabot.yml",
			want:     "Dependabot",
		},
		"matches json file": {
			filePath: "schema.json",
			want:     "JSON Schema Draft 7",
		},
		"no match for an extglob pattern": {
			// The matcher does not implement extglob. The pattern can
			// match only a file named after the text of the group, so the
			// store drops it.
			filePath: ".github/ISSUE_TEMPLATE/bug.yml",
		},
		"no match for the literal spelling of an extglob pattern": {
			filePath: ".github/ISSUE_TEMPLATE/!(config).yml",
		},
		"matches the supported pattern beside an extglob one": {
			filePath: "repo/mixed/config.yaml",
			want:     "Mixed Patterns",
		},
		"matches a pattern beside an exclusion": {
			filePath: "repo/compose/override.yml",
			want:     "Compose Overrides",
		},
		"no match for an excluded file": {filePath: "repo/compose/docker-compose.yml"},
		"no match for unrelated file":   {filePath: "config.yaml"},
		"empty file path":               {filePath: ""},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := newCatalogStore(t, catalog)

			entry, err := store.FindMatch(t.Context(), tc.filePath)
			if tc.want == "" {
				require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch)
				require.ErrorIs(t, err, schema.ErrNoMatch)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, entry.Name)
		})
	}
}

func TestStore_FindMatchPrefersSpecificPattern(t *testing.T) {
	t.Parallel()

	// Most cases list a broad entry before a specific one that matches the
	// same path, as the SchemaStore catalog does.
	tcs := map[string]struct {
		path    string
		entries []schemastore.CatalogEntry
		want    string
	}{
		"winget installer manifest": {
			path: "/repo/manifests/m/Microsoft/Foo/1.0/Microsoft.Foo.installer.yaml",
			entries: []schemastore.CatalogEntry{
				{Name: "Singleton", FileMatch: []string{"**/manifests/?/*/*/*/*.*.yaml"}},
				{Name: "Installer", FileMatch: []string{"**/manifests/?/*/*/*/*.*.installer.yaml"}},
			},
			want: "Installer",
		},
		"moon tasks": {
			path: "/repo/.moon/tasks/node.yml",
			entries: []schemastore.CatalogEntry{
				{Name: "Ansible", FileMatch: []string{"**/tasks/*.yml", "**/handlers/*.yml"}},
				{Name: "moon", FileMatch: []string{"**/.moon/tasks/**/*.yml"}},
			},
			want: "moon",
		},
		"mason package": {
			path: "/repo/packages/foo/package.yaml",
			entries: []schemastore.CatalogEntry{
				{Name: "hpack", FileMatch: []string{"package.yaml"}},
				{Name: "Mason", FileMatch: []string{"**/packages/*/package.yaml"}},
			},
			want: "Mason",
		},
		"vespertide migration": {
			path: "/repo/migrations/x.vespertide.yml",
			entries: []schemastore.CatalogEntry{
				{Name: "Drupal", FileMatch: []string{"*.migration.*.yml", "**/migrations/*.yml"}},
				{Name: "Vespertide", FileMatch: []string{"**/migrations/**/*.vespertide.yml"}},
			},
			want: "Vespertide",
		},
		"non-ASCII pattern counts characters": {
			path: "/repo/abcd/日本語/x.yml",
			entries: []schemastore.CatalogEntry{
				{Name: "Japanese", FileMatch: []string{"日本語/*.yml"}},
				{Name: "ASCII", FileMatch: []string{"abcd/*/*.yml"}},
			},
			want: "ASCII",
		},
		"broad entry when the specific one does not match": {
			path: "/repo/tasks/main.yml",
			entries: []schemastore.CatalogEntry{
				{Name: "Ansible", FileMatch: []string{"**/tasks/*.yml"}},
				{Name: "moon", FileMatch: []string{"**/.moon/tasks/**/*.yml"}},
			},
			want: "Ansible",
		},
		"catalog order breaks a tie": {
			path: "/repo/config.yaml",
			entries: []schemastore.CatalogEntry{
				{Name: "First", FileMatch: []string{"*.yaml"}},
				{Name: "Second", FileMatch: []string{"**/*.yaml"}},
			},
			want: "First",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			catalog := schemastore.Catalog{}
			for i, entry := range tc.entries {
				entry.URL = fmt.Sprintf("https://example.com/schema-%d.json", i)
				catalog.Schemas = append(catalog.Schemas, entry)
			}

			store := newCatalogStore(t, catalog)

			entry, err := store.FindMatch(t.Context(), tc.path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, entry.Name)
		})
	}
}

func TestStore_FindMatchDoesNotAliasCatalog(t *testing.T) {
	t.Parallel()

	// The returned entry must not share its pattern slice with the cached
	// catalog. Otherwise a caller that writes to the slice changes which
	// entry matches next.
	store := newCatalogStore(t, layeredCatalog)

	entry, err := store.FindMatch(t.Context(), "/x/other.yaml")
	require.NoError(t, err)
	// The entry equals the one in the catalog, so the caller does not get
	// the state that the store keeps for matching.
	require.Equal(t, layeredCatalog.Schemas[0], entry)

	entry.FileMatch[0] = "*.json"

	entry, err = store.FindMatch(t.Context(), "/x/other.yaml")
	require.NoError(t, err)
	assert.Equal(t, "Generic", entry.Name)
	assert.Equal(t, []string{"*.yaml"}, entry.FileMatch)
}

func TestStore_FindMatchRepeatedPath(t *testing.T) {
	t.Parallel()

	// A registry looks up the path of a file once per document. So each
	// lookup must give what a first lookup of its path gives, whatever
	// lookups came before it.
	tcs := map[string]struct {
		paths []string
		want  []string // Name of the matching entry, or "" for no match.
	}{
		"same path": {
			paths: []string{"/x/myapp.yaml", "/x/myapp.yaml", "/x/myapp.yaml"},
			want:  []string{"Specific", "Specific", "Specific"},
		},
		"alternating paths": {
			paths: []string{"/x/myapp.yaml", "/x/other.yaml", "/x/myapp.yaml", "/x/other.yaml"},
			want:  []string{"Specific", "Generic", "Specific", "Generic"},
		},
		"unmatched path": {
			paths: []string{"/x/other.json", "/x/other.json", "/x/myapp.yaml"},
			want:  []string{"", "", "Specific"},
		},
		"two spellings of one path": {
			// Each error names the path as its caller spelled it.
			paths: []string{"other.json", "./other.json", "other.json"},
			want:  []string{"", "", ""},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := newCatalogStore(t, layeredCatalog)

			for i, path := range tc.paths {
				entry, err := store.FindMatch(t.Context(), path)

				if tc.want[i] == "" {
					require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch, "lookup %d", i)
					require.ErrorContains(t, err, fmt.Sprintf("%q", path), "lookup %d", i)

					continue
				}

				require.NoError(t, err, "lookup %d", i)
				assert.Equal(t, tc.want[i], entry.Name, "lookup %d", i)
			}
		})
	}
}

func TestStore_FindMatchAfterRefresh(t *testing.T) {
	t.Parallel()

	// A TTL of 0 disables the cache, so each lookup fetches a new catalog,
	// whose entry takes its name from the request count. A lookup matches
	// against the catalog that it fetched, not the one that an earlier
	// lookup of the same path read.
	store, requests, _ := newHeldStore(t, 3, schemastore.WithCacheTTL(0))

	for _, want := range []string{"Catalog 1", "Catalog 2", "Catalog 3"} {
		entry, err := store.FindMatch(t.Context(), "/x/config.yaml")
		require.NoError(t, err)
		assert.Equal(t, want, entry.Name)
	}

	assert.Equal(t, int32(3), requests.Load())
}

func TestStore_Entries(t *testing.T) {
	t.Parallel()

	t.Run("lists the entries the store matches against", func(t *testing.T) {
		t.Parallel()

		catalog := schemastore.Catalog{
			Schemas: []schemastore.CatalogEntry{
				{Name: "Kept", URL: "https://example.com/kept.json", FileMatch: []string{"kept.yaml"}},
				{Name: "File URL", URL: "file:///schemas/local.json", FileMatch: []string{"local.yaml"}},
				{Name: "TOML only", URL: "https://example.com/toml.json", FileMatch: []string{"*.toml"}},
				{Name: "Filtered", URL: "https://example.com/filtered.json", FileMatch: []string{"filtered.yaml"}},
				{
					Name:      "Trimmed",
					URL:       "https://example.com/trimmed.json",
					FileMatch: []string{"app.toml", "app.yaml", "!(config).yml"},
				},
				{Name: "No patterns", URL: "https://example.com/none.json"},
			},
		}

		store := newCatalogStore(t, catalog, schemastore.WithFilter(func(e schemastore.CatalogEntry) bool {
			return e.Name != "Filtered"
		}))

		entries, err := store.Entries(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []schemastore.CatalogEntry{
			{Name: "Kept", URL: "https://example.com/kept.json", FileMatch: []string{"kept.yaml"}},
			{Name: "Trimmed", URL: "https://example.com/trimmed.json", FileMatch: []string{"app.yaml"}},
		}, entries)
	})

	t.Run("lists an empty catalog", func(t *testing.T) {
		t.Parallel()

		store := newCatalogStore(t, schemastore.Catalog{Schemas: []schemastore.CatalogEntry{}})

		entries, err := store.Entries(t.Context())
		require.NoError(t, err)
		assert.Empty(t, entries)
	})

	t.Run("does not alias the catalog", func(t *testing.T) {
		t.Parallel()

		store := newCatalogStore(t, layeredCatalog)

		entries, err := store.Entries(t.Context())
		require.NoError(t, err)
		require.Equal(t, layeredCatalog.Schemas, entries)

		entries[0].FileMatch[0] = "*.json"
		entries[1] = schemastore.CatalogEntry{}

		entries, err = store.Entries(t.Context())
		require.NoError(t, err)
		assert.Equal(t, layeredCatalog.Schemas, entries)

		entry, err := store.FindMatch(t.Context(), "/x/other.yaml")
		require.NoError(t, err)
		assert.Equal(t, "Generic", entry.Name)
	})

	t.Run("loads the catalog for later lookups", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, fetchCount := newCountingStore(respondCatalog(t, testCatalog))

			_, err := store.Entries(t.Context())
			require.NoError(t, err)

			synctest.Wait()
			assert.Equal(t, int32(1), fetchCount.Load())

			// The lookup matches against the catalog that Entries loaded.
			requireEntry(t, store, "Test")

			synctest.Wait()
			assert.Equal(t, int32(1), fetchCount.Load())
		})
	})

	t.Run("reports a failed fetch before any catalog has loaded", func(t *testing.T) {
		t.Parallel()

		store := newStore(serverError.Client())

		entries, err := store.Entries(t.Context())
		require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
		require.NotErrorIs(t, err, schema.ErrNoMatch)
		assert.Nil(t, entries)
	})

	t.Run("returns the previous entries after a failed refresh", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, requests := newFailingRefreshStore(t, schemastore.WithCacheTTL(10*time.Millisecond))

			requireEntry(t, store, "Test")

			// Let the cache expire, so Entries refreshes and the refresh
			// fails.
			time.Sleep(20 * time.Millisecond)

			entries, err := store.Entries(t.Context())
			require.NoError(t, err)
			assert.Equal(t, testCatalog.Schemas, entries)
			assert.Equal(t, int32(2), requests.Load())
		})
	})
}

func TestStore_Refresh(t *testing.T) {
	t.Parallel()

	t.Run("replaces the catalog before the TTL expires", func(t *testing.T) {
		t.Parallel()

		store, requests, _ := newHeldStore(t, 2)

		requireEntry(t, store, "Catalog 1")

		require.NoError(t, store.Refresh(t.Context()))
		assert.Equal(t, int32(2), requests.Load())

		// The refresh restarted the TTL, so this lookup does not fetch.
		requireEntry(t, store, "Catalog 2")
		assert.Equal(t, int32(2), requests.Load())
	})

	t.Run("loads the first catalog", func(t *testing.T) {
		t.Parallel()

		store, requests := newCountingStore(respondCatalog(t, testCatalog))

		require.NoError(t, store.Refresh(t.Context()))

		requireEntry(t, store, "Test")
		assert.Equal(t, int32(1), requests.Load())
	})

	t.Run("reports a failed refresh that lookups do not", func(t *testing.T) {
		t.Parallel()

		store, requests := newFailingRefreshStore(t)

		requireEntry(t, store, "Test")

		err := store.Refresh(t.Context())
		require.ErrorIs(t, err, schemastore.ErrFetchCatalog)

		fetchErr, ok := errors.AsType[*schema.FetchError](err)
		require.True(t, ok, "want a *schema.FetchError, got %v", err)
		assert.Equal(t, http.StatusServiceUnavailable, fetchErr.StatusCode)

		// Lookups keep the previous catalog.
		requireEntry(t, store, "Test")
		assert.Equal(t, int32(2), requests.Load())
	})

	t.Run("fetches inside the retry interval", func(t *testing.T) {
		t.Parallel()

		store, requests := newCountingStore(serverError)

		requireFetchError(t, store)
		assert.Equal(t, int32(1), requests.Load())

		require.ErrorIs(t, store.Refresh(t.Context()), schemastore.ErrFetchCatalog)
		assert.Equal(t, int32(2), requests.Load())
	})

	t.Run("joins a fetch in flight", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, requests, release := newHeldStore(t, 0)

			// This lookup starts the first fetch, which the transport
			// holds.
			lookup := findMatchAsync(t.Context(), store)

			synctest.Wait()
			require.Equal(t, int32(1), requests.Load())

			refreshed := make(chan error, 1)

			go func() {
				refreshed <- store.Refresh(t.Context())
			}()

			synctest.Wait()
			release()

			require.NoError(t, receive(t, refreshed))
			requireFound(t, lookup, "Catalog 1")
			assert.Equal(t, int32(1), requests.Load())
		})
	})

	t.Run("stops waiting when the context ends", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, requests, release := newHeldStore(t, 0)

			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()

			err := store.Refresh(ctx)
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
			require.ErrorIs(t, err, context.DeadlineExceeded)

			// The fetch outlives the call that started it and records its
			// catalog.
			release()
			synctest.Wait()

			requireEntry(t, store, "Catalog 1")
			assert.Equal(t, int32(1), requests.Load())
		})
	})

	t.Run("does not fetch with an ended context", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, requests := newCountingStore(respondCatalog(t, testCatalog))

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			err := store.Refresh(ctx)
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
			require.ErrorIs(t, err, context.Canceled)

			synctest.Wait()
			assert.Equal(t, int32(0), requests.Load())
		})
	})

	t.Run("raises a panic of the fetch", func(t *testing.T) {
		t.Parallel()

		store := newStore(yamltest.RoundTripFunc(panicTransport).Client())

		err := capturedRun(t, func() error {
			//nolint:errcheck // Only a panic counts here.
			_ = store.Refresh(t.Context())

			return errLookupReturned
		})
		assert.Equal(t, &capture.PanicError{Value: "transport bug"}, err)
	})
}

func TestStore_LazyLoading(t *testing.T) {
	t.Parallel()

	// A fetch that the store starts on a goroutine of its own can reach
	// the transport after the call that started it returns. Inside the
	// bubble, synctest.Wait lets every such fetch reach the transport
	// before the test reads the count.
	synctest.Test(t, func(t *testing.T) {
		// New does not perform I/O.
		store, fetchCount := newCountingStore(respondCatalog(t, testCatalog))

		synctest.Wait()
		assert.Equal(t, int32(0), fetchCount.Load())

		// The first lookup fetches.
		requireEntry(t, store, "Test")

		synctest.Wait()
		assert.Equal(t, int32(1), fetchCount.Load())

		// The second lookup uses the cache.
		entry, err := store.FindMatch(t.Context(), "other.yaml")
		require.NoError(t, err)
		assert.Equal(t, "Test", entry.Name)

		synctest.Wait()
		assert.Equal(t, int32(1), fetchCount.Load())
	})
}

func TestStore_CacheTTL(t *testing.T) {
	t.Parallel()

	// Inside the bubble, time.Sleep moves the fake clock past the cache
	// TTL without waiting in real time.
	synctest.Test(t, func(t *testing.T) {
		store, fetchCount := newCountingStore(
			respondCatalog(t, testCatalog),
			schemastore.WithCacheTTL(10*time.Millisecond),
		)

		// The first lookup fetches.
		requireEntry(t, store, "Test")
		assert.Equal(t, int32(1), fetchCount.Load())

		// Let the cache expire.
		time.Sleep(20 * time.Millisecond)

		// The cache has expired, so the lookup fetches again.
		requireEntry(t, store, "Test")
		assert.Equal(t, int32(2), fetchCount.Load())
	})
}

func TestStore_ConcurrentFirstFetch(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// Concurrent lookups before the catalog has loaded share one
		// fetch.
		const goroutines = 10

		// The transport holds the fetch open until every caller waits on
		// it.
		store, fetchCount, release := newHeldStore(t, 0)

		entries := make([]schemastore.CatalogEntry, goroutines)
		errs := make([]error, goroutines)

		var wg sync.WaitGroup

		for i := range goroutines {
			wg.Go(func() {
				entries[i], errs[i] = store.FindMatch(t.Context(), "config.yaml")
			})
		}

		// Wait until every caller is waiting on the one fetch in flight.
		synctest.Wait()
		release()
		wg.Wait()

		assert.Equal(t, int32(1), fetchCount.Load(), "concurrent lookups should share one fetch")

		for i := range goroutines {
			require.NoError(t, errs[i])
			assert.Equal(t, "Catalog 1", entries[i].Name)
		}
	})
}

func TestStore_SlowFetch(t *testing.T) {
	t.Parallel()

	// Each subtest runs in a synctest bubble, whose clock stands still
	// until every goroutine in it waits. A lookup therefore reaches the
	// store before its own deadline, and synctest.Wait marks the moment
	// that a held fetch has reached the transport.

	t.Run("serves the previous catalog during a refresh", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, requests, release := newHeldStore(t, 1, schemastore.WithCacheTTL(10*time.Millisecond))

			requireEntry(t, store, "Catalog 1")

			// Let the cache expire.
			time.Sleep(20 * time.Millisecond)

			// This lookup starts the refresh, which the transport holds.
			refreshing := findMatchAsync(t.Context(), store)

			synctest.Wait()
			require.Equal(t, int32(2), requests.Load())

			// A lookup during the refresh gets the previous catalog
			// without waiting.
			requireFound(t, findMatchAsync(t.Context(), store), "Catalog 1")

			// The lookup that started the refresh waits for it.
			release()

			requireFound(t, refreshing, "Catalog 2")
			assert.Equal(t, int32(2), requests.Load())
		})
	})

	t.Run("stops waiting for the first fetch when the context ends", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, requests, release := newHeldStore(t, 0)

			// This lookup starts the first fetch, which the transport
			// holds.
			first := findMatchAsync(t.Context(), store)

			synctest.Wait()
			require.Equal(t, int32(1), requests.Load())

			// The store does not hold a previous catalog, so a second
			// lookup waits for the fetch until its own deadline.
			const timeout = 50 * time.Millisecond

			start := time.Now()

			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()

			requireDeadlineExceeded(t, findMatchAsync(ctx, store))
			assert.Equal(t, timeout, time.Since(start), "lookup should wait for the fetch until its deadline")

			release()

			requireFound(t, first, "Catalog 1")
			assert.Equal(t, int32(1), requests.Load())
		})
	})

	t.Run("finishes a fetch after its lookup stops waiting", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, requests, release := newHeldStore(t, 0)

			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()

			abandoned := findMatchAsync(ctx, store)

			// The lookup starts the fetch before its deadline, and the
			// transport holds it.
			synctest.Wait()
			require.Equal(t, int32(1), requests.Load())

			requireDeadlineExceeded(t, abandoned)

			// The fetch outlives the lookup that started it and records
			// its catalog, so the next lookup gets that catalog rather
			// than sending a second request.
			release()
			synctest.Wait()

			requireEntry(t, store, "Catalog 1")
			assert.Equal(t, int32(1), requests.Load())
		})
	})

	t.Run("ends a held fetch at the refresh timeout", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// The timeout is shorter than the five seconds that receive
			// waits. The default timeout is longer.
			const timeout = 50 * time.Millisecond

			store, requests, _ := newHeldStore(t, 0, schemastore.WithRefreshTimeout(timeout))

			start := time.Now()

			// The lookup context has no deadline, so only the refresh
			// timeout can end the fetch that the transport holds.
			requireDeadlineExceeded(t, findMatchAsync(t.Context(), store))
			assert.Equal(t, timeout, time.Since(start), "fetch should end at the refresh timeout")
			assert.Equal(t, int32(1), requests.Load())
		})
	})
}

func TestStore_ConcurrentAccess(t *testing.T) {
	t.Parallel()

	// A short TTL makes the lookups refresh the cache concurrently.
	store := newCatalogStore(t, toolsCatalog, schemastore.WithCacheTTL(1*time.Millisecond))

	// Several goroutines call FindMatch concurrently.
	const numGoroutines = 10

	const numIterations = 100

	filePaths := []string{
		".github/workflows/ci.yaml",
		"docker-compose.yaml",
		"config.yaml",
		"random.yaml",
		"",
	}

	var wg sync.WaitGroup

	for range numGoroutines {
		wg.Go(func() {
			for range numIterations {
				for _, path := range filePaths {
					_, _ = store.FindMatch(t.Context(), path) //nolint:errcheck // Only the race matters here.
				}
			}
		})
	}

	wg.Wait()
}

func TestStore_Filter(t *testing.T) {
	t.Parallel()

	// The filter keeps only the GitHub schemas.
	store := newCatalogStore(t, toolsCatalog, schemastore.WithFilter(func(e schemastore.CatalogEntry) bool {
		return strings.Contains(strings.ToLower(e.Name), "github")
	}))

	// The entry for GitHub workflows passes the filter.
	entry, err := store.FindMatch(t.Context(), ".github/workflows/ci.yaml")
	require.NoError(t, err)
	assert.Equal(t, "GitHub Workflow", entry.Name)

	// The filter drops the entry for Docker Compose files.
	_, err = store.FindMatch(t.Context(), "docker-compose.yaml")
	require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch)
}

func TestStore_FetchPanicReachesCaller(t *testing.T) {
	t.Parallel()

	// The fetch runs on a goroutine that the store starts. So a panic
	// during the fetch must reach the lookup that waits for it rather than
	// end the process. A fetch that calls runtime.Goexit, as t.FailNow
	// does, must end the goroutine of that lookup the same way. Otherwise
	// every lookup waits on a fetch that never finishes.
	tcs := map[string]struct {
		transport yamltest.RoundTripFunc
		filter    func(schemastore.CatalogEntry) bool
		want      error
	}{
		"filter panics": {
			transport: respondCatalog(t, testCatalog),
			filter:    panicFilter,
			want:      &capture.PanicError{Value: "filter bug"},
		},
		"transport panics": {
			transport: panicTransport,
			want:      &capture.PanicError{Value: "transport bug"},
		},
		"filter calls runtime.Goexit": {
			transport: respondCatalog(t, testCatalog),
			filter:    goexitFilter,
			want:      capture.ErrGoexit,
		},
		"transport calls runtime.Goexit": {
			transport: goexitTransport,
			want:      capture.ErrGoexit,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, fetchCount := newCountingStore(tc.transport, schemastore.WithFilter(tc.filter))

			assert.Equal(t, tc.want, raisedByLookup(t, store))

			// The fetch that panicked or called runtime.Goexit counts as a
			// failed one. So the next lookup, which runs within the retry
			// interval, reports the failure and does not fetch again.
			res := receive(t, findMatchAsync(t.Context(), store))
			require.ErrorIs(t, res.err, schemastore.ErrFetchCatalog)
			require.NotErrorIs(t, res.err, schema.ErrNoMatch)
			assert.Equal(t, int32(1), fetchCount.Load())
		})
	}
}

func TestStore_RecordedFetchPanicLoadsAsError(t *testing.T) {
	t.Parallel()

	// After a fetch panics or calls runtime.Goexit, lookups within the
	// retry interval report ErrFetchCatalog. A registry load that returns
	// that error must fail with it. It must not raise the panic or the
	// Goexit of the fetch again in a caller that never waited on the
	// fetch.
	tcs := map[string]struct {
		transport yamltest.RoundTripFunc
		raised    error
	}{
		"panic":  {transport: panicTransport, raised: &capture.PanicError{Value: "transport bug"}},
		"goexit": {transport: goexitTransport, raised: capture.ErrGoexit},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := newStore(tc.transport.Client())

			// The first lookup waits on the fetch and raises its panic or
			// Goexit.
			require.Equal(t, tc.raised, raisedByLookup(t, store))

			reg := schema.NewRegistry()
			ref := schema.Loadable("catalog.json", func(ctx context.Context) ([]byte, error) {
				_, err := store.FindMatch(ctx, "config.yaml")

				return nil, fmt.Errorf("find catalog match: %w", err)
			})

			// A call to Schema that raises the failure again makes
			// capturedRun report the panic or the Goexit, neither of which
			// matches the errors of a failed load.
			err := capturedRun(t, func() error {
				_, err := reg.Schema(t.Context(), ref)

				return err //nolint:wrapcheck // The test inspects the error of the load.
			})
			require.ErrorIs(t, err, schema.ErrLoad)
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
		})
	}
}

func TestStore_ContextEndsAfterFetch(t *testing.T) {
	t.Parallel()

	// The context of the lookup ends only after the fetch has finished, so
	// both cases of its wait are ready at the same time. The lookup must
	// report the outcome of the fetch every time.
	tcs := map[string]struct {
		transport yamltest.RoundTripFunc
		filter    func(schemastore.CatalogEntry) bool
		wantPanic any
		wantErr   bool
	}{
		"fetch succeeds": {
			transport: respondCatalog(t, testCatalog),
		},
		"fetch fails": {
			transport: serverError,
			wantErr:   true,
		},
		"filter panics": {
			transport: respondCatalog(t, testCatalog),
			filter:    panicFilter,
			wantPanic: "filter bug",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Go picks among ready select cases at random, so repeat the
			// lookup to catch an outcome that depends on the pick.
			for range 32 {
				store := newStore(tc.transport.Client(), schemastore.WithFilter(tc.filter))

				ctx := &endsAfterFetchContext{
					Context: t.Context(),
					wait: func() {
						// A second lookup waits on the same fetch, so the
						// fetch has finished when the lookup returns or
						// panics.
						//nolint:errcheck // The panic signals only the end of the fetch.
						defer func() { _ = recover() }()

						//nolint:errcheck // Only the wait matters here.
						_, _ = store.FindMatch(t.Context(), "config.yaml")
					},
				}

				if tc.wantPanic != nil {
					assert.PanicsWithValue(t, tc.wantPanic, func() {
						//nolint:errcheck // The call panics.
						_, _ = store.FindMatch(ctx, "config.yaml")
					})

					continue
				}

				entry, err := store.FindMatch(ctx, "config.yaml")
				if tc.wantErr {
					require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
					require.NotErrorIs(t, err, context.Canceled)

					continue
				}

				require.NoError(t, err)
				assert.Equal(t, "Test", entry.Name)
			}
		})
	}
}

// endsAfterFetchContext is a context that ends when a lookup waits on it.
// Err reports nil until then, so the lookup starts a fetch. Done calls
// wait, which returns after that fetch has finished, and then reports the
// context as canceled.
type endsAfterFetchContext struct {
	context.Context

	wait  func()
	ended atomic.Bool
}

func (c *endsAfterFetchContext) Done() <-chan struct{} {
	c.wait()
	c.ended.Store(true)

	done := make(chan struct{})
	close(done)

	return done
}

func (c *endsAfterFetchContext) Err() error {
	if c.ended.Load() {
		return context.Canceled
	}

	return nil
}

func TestStore_HTTPClient(t *testing.T) {
	t.Parallel()

	// The catalog URL names a host that never resolves, so only the
	// configured client can answer it.
	client, fetchCount := yamltest.CountingClient(respondCatalog(t, testCatalog))

	store := schemastore.New(
		schemastore.WithCatalog(schema.URL("https://catalog.invalid/catalog.json")),
		schemastore.WithHTTPClient(client),
	)

	requireEntry(t, store, "Test")
	assert.Equal(t, int32(1), fetchCount.Load())
}

func TestWithCatalog(t *testing.T) {
	t.Parallel()

	data := marshalCatalog(t, testCatalog)

	path := filepath.Join(t.TempDir(), "catalog.json")
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))

	// Each Ref serves the catalog without a request. The client of the
	// store counts any request that it sends.
	tcs := map[string]struct {
		ref schema.Ref
	}{
		"Embedded": {ref: schema.Embedded([]byte(data))},
		"File":     {ref: schema.File(path)},
		"FileFS": {ref: schema.FileFS(fstest.MapFS{
			"catalog.json": &fstest.MapFile{Data: []byte(data)},
		}, "catalog.json")},
		"Loadable": {ref: schema.Loadable("catalog", func(context.Context) ([]byte, error) {
			return []byte(data), nil
		})},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client, requests := yamltest.CountingClient(serverError)

			store := schemastore.New(schemastore.WithCatalog(tc.ref), schemastore.WithHTTPClient(client))

			requireEntry(t, store, "Test")
			assert.Zero(t, requests.Load())
		})
	}
}

func TestWithCatalog_Reload(t *testing.T) {
	t.Parallel()

	t.Run("Loadable on each expired cache", func(t *testing.T) {
		t.Parallel()

		data := marshalCatalog(t, testCatalog)

		var loads atomic.Int32

		ref := schema.Loadable("catalog", func(context.Context) ([]byte, error) {
			loads.Add(1)

			return []byte(data), nil
		})

		// A TTL of zero expires the cache before each lookup.
		store := schemastore.New(schemastore.WithCatalog(ref), schemastore.WithCacheTTL(0))

		requireEntry(t, store, "Test")
		requireEntry(t, store, "Test")
		assert.Equal(t, int32(2), loads.Load())
	})

	t.Run("File on refresh", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "catalog.json")
		require.NoError(t, os.WriteFile(path, []byte(marshalCatalog(t, testCatalog)), 0o600))

		store := schemastore.New(schemastore.WithCatalog(schema.File(path)))
		requireEntry(t, store, "Test")

		require.NoError(t, os.WriteFile(path, []byte(marshalCatalog(t, layeredCatalog)), 0o600))
		require.NoError(t, store.Refresh(t.Context()))
		requireEntry(t, store, "Generic")
	})
}

func TestWithCatalog_Error(t *testing.T) {
	t.Parallel()

	errDownload := errors.New("download broke")

	// The registry of the store does not have a schema.Access, so it
	// refuses a Ref that a document names.
	doc := yamltest.FirstDocument(t, "kind: App\n",
		niceyaml.WithFilePath("configs/app.yaml"), niceyaml.WithFS(yamltest.MapFS(map[string]string{
			"configs/catalog.json": marshalCatalog(t, testCatalog),
		})))

	beside, err := schema.RefBeside(doc, "catalog.json")
	require.NoError(t, err)

	tcs := map[string]struct {
		ref  schema.Ref
		err  error
		want string
	}{
		"Ref that a document names": {
			ref: beside,
			err: schema.ErrAccessNotSet,
			want: `fetch schema catalog: load catalog "configs/catalog.json": ` +
				`registry needs schema.WithAccess to load a schema that a document names`,
		},
		"zero Ref": {
			want: `fetch schema catalog: load catalog: ref carries no loader`,
		},
		"compiled schema": {
			ref:  schema.MustCompile([]byte(`{"type": "object"}`)).Ref(),
			want: `fetch schema catalog: load catalog: ref carries a compiled schema rather than bytes`,
		},
		"Loadable error": {
			ref: schema.Loadable("catalog", func(context.Context) ([]byte, error) {
				return nil, errDownload
			}),
			err:  errDownload,
			want: `fetch schema catalog: load catalog "catalog": download broke`,
		},
		// The store names the catalog even when the error of the Loadable
		// quotes the same name.
		"Loadable error that quotes its key": {
			ref: schema.Loadable("catalog", func(context.Context) ([]byte, error) {
				return nil, fmt.Errorf("download %q: %w", "catalog", errDownload)
			}),
			err:  errDownload,
			want: `fetch schema catalog: load catalog "catalog": download "catalog": download broke`,
		},
		// The store names the catalog even when the error of the Loadable
		// wraps the FetchError of another registry.
		"Loadable error that wraps a FetchError": {
			ref: schema.Loadable("catalog", func(context.Context) ([]byte, error) {
				return nil, fmt.Errorf("read disk cache: %w", &schema.FetchError{
					URL: "/cache/catalog.json",
					Err: errDownload,
				})
			}),
			err: errDownload,
			want: `fetch schema catalog: load catalog "catalog": read disk cache: ` +
				`read /cache/catalog.json: download broke`,
		},
		"not a catalog": {
			ref:  schema.Loadable("catalog", func(context.Context) ([]byte, error) { return []byte(`{}`), nil }),
			want: "fetch schema catalog: parse catalog from catalog: no schemas array",
		},
		// The error of a URL that does not parse quotes the URL already,
		// so the store does not name the catalog again.
		"invalid URL": {
			ref:  schema.URL("http://\x00invalid"),
			want: `fetch schema catalog: parse URL "http://\x00invalid": net/url: invalid control character in URL`,
		},
		"invalid URL with a password": {
			ref:  schema.URL("http://svc:hunter2@\x00example.com/catalog.json"),
			want: `fetch schema catalog: parse URL "http://svc:xxxxx@\x00example.com/catalog.json": reason withheld because it can quote the password`,
		},
		"file URL": {
			ref:  schema.URL("file:///etc/catalog.json"),
			want: `fetch schema catalog: load catalog "file:///etc/catalog.json": not an HTTP or HTTPS URL`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := schemastore.New(schemastore.WithCatalog(tc.ref))

			_, err := store.FindMatch(t.Context(), "config.yaml")
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
			require.NotErrorIs(t, err, schema.ErrNoMatch)
			require.NotErrorIs(t, err, schema.ErrLoad)

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			}

			assert.Equal(t, tc.want, err.Error())
		})
	}
}

func TestWithCatalog_FileError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	large := filepath.Join(dir, "large.json")
	data := marshalCatalog(t, testCatalog)
	require.NoError(t, os.WriteFile(large, []byte(data), 0o600))

	tcs := map[string]struct {
		err  error
		path string
		opts []schemastore.Option
	}{
		"missing file": {
			path: filepath.Join(dir, "missing.json"),
			err:  os.ErrNotExist,
		},
		"file past the limit": {
			path: large,
			opts: []schemastore.Option{schemastore.WithLoadLimit(len(data) - 1)},
			err:  niceyaml.ErrLimit,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := schemastore.New(append([]schemastore.Option{
				schemastore.WithCatalog(schema.File(tc.path)),
			}, tc.opts...)...)

			_, err := store.FindMatch(t.Context(), "config.yaml")
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
			require.ErrorIs(t, err, tc.err)
			require.NotErrorIs(t, err, schema.ErrLoad)

			fetchErr, ok := errors.AsType[*schema.FetchError](err)
			require.True(t, ok, "want a FetchError, got %v", err)
			assert.Equal(t, tc.path, fetchErr.URL)
			assert.Equal(t, "fetch schema catalog: "+fetchErr.Error(), err.Error())
		})
	}
}

func TestStore_ZeroRefreshTimeout(t *testing.T) {
	t.Parallel()

	// A zero timeout keeps the default. Otherwise every fetch expires
	// before it starts.
	store := newCatalogStore(t, testCatalog, schemastore.WithRefreshTimeout(0))

	requireEntry(t, store, "Test")
}

func TestStore_NilHTTPClient(t *testing.T) {
	t.Parallel()

	// A nil client keeps the default. Otherwise the first fetch panics.
	// The default client needs a real server, so this is the one test in
	// the package that starts one. See respondCatalog for why the other
	// tests fetch from memory.
	data := marshalCatalog(t, testCatalog)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		//nolint:errcheck // Test helper.
		w.Write([]byte(data))
	}))
	t.Cleanup(server.Close)

	store := schemastore.New(
		schemastore.WithCatalog(schema.URL(server.URL)),
		schemastore.WithHTTPClient(nil),
	)

	requireEntry(t, store, "Test")
}

func TestStore_FetchError(t *testing.T) {
	t.Parallel()

	// Before any catalog has loaded, a lookup reports a failed fetch.
	tcs := map[string]*schemastore.Store{
		"server error": newStore(serverError.Client()),
		"invalid json": newStore(yamltest.Respond(http.StatusOK, "not json").Client()),

		// A JSON body with no schemas array is not a catalog. So the store
		// treats it as a failed fetch rather than as a catalog with no
		// entries.
		"null":         newStore(yamltest.Respond(http.StatusOK, `null`).Client()),
		"empty object": newStore(yamltest.Respond(http.StatusOK, `{}`).Client()),
		"null schemas": newStore(yamltest.Respond(http.StatusOK, `{"schemas": null}`).Client()),
		"error object": newStore(yamltest.Respond(http.StatusOK, `{"message": "rate limited"}`).Client()),

		// The control character makes url.Parse reject the URL, so the
		// fetch does not send a request.
		"invalid URL": schemastore.New(schemastore.WithCatalog(schema.URL("http://\x00invalid"))),

		// Port 1 is a privileged port that nothing listens on.
		"connection refused": schemastore.New(schemastore.WithCatalog(schema.URL("http://localhost:1"))),

		"read body error": newStore(yamltest.RespondBody(iotest.ErrReader(errors.New("read error"))).Client()),
	}

	for name, store := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			requireFetchError(t, store)

			doc := yamltest.FirstDocumentWithPath(t, `key: value`, "config.yaml")
			_, err := store.Resolve(t.Context(), doc)
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
			require.NotErrorIs(t, err, schema.ErrNoMatch)
		})
	}
}

func TestStore_FetchErrorFields(t *testing.T) {
	t.Parallel()

	// A fetch that gets a response holds its status, and a body past the
	// limit matches niceyaml.ErrLimit as well.
	body := marshalCatalog(t, testCatalog)

	tcs := map[string]struct {
		transport yamltest.RoundTripFunc
		err       error
		opts      []schemastore.Option
		status    int
	}{
		"server error": {
			transport: yamltest.Respond(http.StatusServiceUnavailable, ""),
			status:    http.StatusServiceUnavailable,
		},
		"not found": {
			transport: yamltest.Respond(http.StatusNotFound, ""),
			status:    http.StatusNotFound,
		},
		"catalog past the limit": {
			transport: yamltest.Respond(http.StatusOK, body),
			opts:      []schemastore.Option{schemastore.WithLoadLimit(len(body) - 1)},
			status:    http.StatusOK,
			err:       niceyaml.ErrLimit,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := newStore(tc.transport.Client(), tc.opts...)

			_, err := store.FindMatch(t.Context(), "config.yaml")
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			}

			fetchErr, ok := errors.AsType[*schema.FetchError](err)
			require.True(t, ok, "want a FetchError, got %v", err)
			assert.Equal(t, catalogURL, fetchErr.URL)
			assert.Equal(t, tc.status, fetchErr.StatusCode)
		})
	}
}

func TestWithLoadLimit(t *testing.T) {
	t.Parallel()

	body := marshalCatalog(t, testCatalog)

	// A catalog past schema.DefaultLoadLimit fails without the option, so
	// it shows which limits remove the default and which keep it.
	huge := body + strings.Repeat(" ", schema.DefaultLoadLimit)

	t.Run("pass", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			body  string
			limit int
		}{
			"catalog at the limit": {body: body, limit: len(body)},
			"NoLimit":              {body: huge, limit: niceyaml.NoLimit},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				store := newStore(
					yamltest.Respond(http.StatusOK, tc.body).Client(),
					schemastore.WithLoadLimit(tc.limit),
				)
				requireEntry(t, store, "Test")
			})
		}
	})

	t.Run("the default limit holds", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			opts []schemastore.Option
		}{
			"without the option": {},
			"zero":               {opts: []schemastore.Option{schemastore.WithLoadLimit(0)}},
			"negative":           {opts: []schemastore.Option{schemastore.WithLoadLimit(-1)}},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				store := newStore(yamltest.Respond(http.StatusOK, huge).Client(), tc.opts...)
				requireFetchError(t, store)
			})
		}
	})
}

func TestStore_RetryAfter(t *testing.T) {
	t.Parallel()

	// The bubble's clock stands still while goroutines run, so the second
	// lookup lands inside the retry interval however slowly the first one
	// returns.
	synctest.Test(t, func(t *testing.T) {
		store, fetchCount := newCountingStore(serverError, schemastore.WithRetryAfter(20*time.Millisecond))

		// The first lookup fetches and fails.
		requireFetchError(t, store)
		assert.Equal(t, int32(1), fetchCount.Load())

		// A lookup inside the retry interval reports the same failure
		// without contacting the server again.
		requireFetchError(t, store)
		assert.Equal(t, int32(1), fetchCount.Load())

		// After the interval passes, the next lookup fetches again.
		time.Sleep(30 * time.Millisecond)

		requireFetchError(t, store)
		assert.Equal(t, int32(2), fetchCount.Load())
	})
}

func TestStore_NonPositiveRetryAfter(t *testing.T) {
	t.Parallel()

	tcs := map[string]time.Duration{
		"zero":     0,
		"negative": -time.Second,
	}

	for name, interval := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// An interval of zero or less keeps the default. Otherwise the
			// store fetches again on every lookup, and each lookup can
			// cost one refresh timeout.
			store, fetchCount := newCountingStore(serverError, schemastore.WithRetryAfter(interval))

			for range 5 {
				requireFetchError(t, store)
			}

			assert.Equal(t, int32(1), fetchCount.Load())
		})
	}
}

func TestStore_EmptyCatalog(t *testing.T) {
	t.Parallel()

	catalog := schemastore.Catalog{
		Schemas: []schemastore.CatalogEntry{},
	}

	store := newCatalogStore(t, catalog)

	// An empty catalog does not match any path.
	_, err := store.FindMatch(t.Context(), "config.yaml")
	require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch)
}

func TestStore_CanceledContext(t *testing.T) {
	t.Parallel()

	// Each subtest runs in a synctest bubble. A lookup with a canceled
	// context returns immediately, so a fetch that it wrongly started
	// might still be on its way to the transport. Calling synctest.Wait
	// lets that fetch reach the transport before the test reads the count.

	t.Run("uses cached data without refreshing", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			// A short TTL lets the cache expire quickly.
			store, fetchCount := newCountingStore(
				respondCatalog(t, testCatalog),
				schemastore.WithCacheTTL(10*time.Millisecond),
			)

			requireEntry(t, store, "Test")

			// Let the cache expire.
			time.Sleep(20 * time.Millisecond)

			// The lookup gets a context that has already ended.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			// FindMatch does not start a refresh with a canceled context,
			// but it still returns the cached entry.
			entry, err := store.FindMatch(ctx, "config.yaml")
			require.NoError(t, err)
			assert.Equal(t, "Test", entry.Name)

			synctest.Wait()
			assert.Equal(t, int32(1), fetchCount.Load())
		})
	})

	t.Run("reports the cancellation without cached data", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			store, fetchCount := newCountingStore(respondCatalog(t, testCatalog))

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := store.FindMatch(ctx, "config.yaml")
			require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
			require.ErrorIs(t, err, context.Canceled)

			synctest.Wait()
			assert.Equal(t, int32(0), fetchCount.Load())

			// A cancellation is not a failed attempt, so the next lookup
			// fetches.
			requireEntry(t, store, "Test")

			synctest.Wait()
			assert.Equal(t, int32(1), fetchCount.Load())
		})
	})
}

func TestStore_RefetchFails(t *testing.T) {
	t.Parallel()

	// A refresh that fails leaves the previous catalog in use.
	tcs := map[string]struct {
		body   string
		status int
	}{
		"server error": {status: http.StatusInternalServerError},

		// A JSON body with no schemas array is not a catalog. So the store
		// keeps the previous catalog rather than replacing it with one
		// that has no entries.
		"null":         {status: http.StatusOK, body: `null`},
		"empty object": {status: http.StatusOK, body: `{}`},
		"null schemas": {status: http.StatusOK, body: `{"schemas": null}`},
		"error object": {status: http.StatusOK, body: `{"message": "rate limited"}`},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Inside the bubble, time.Sleep moves the fake clock past the
			// cache TTL without waiting in real time.
			synctest.Test(t, func(t *testing.T) {
				first, later := respondCatalog(t, testCatalog), yamltest.Respond(tc.status, tc.body)

				var requestCount atomic.Int32

				// The transport serves the catalog first and the response
				// of the case after. It does not open a socket, so it
				// counts only the requests of the store.
				client := yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
					if requestCount.Add(1) > 1 {
						return later(r)
					}

					return first(r)
				}).Client()

				// A short TTL lets the cache expire quickly.
				store := newStore(client, schemastore.WithCacheTTL(10*time.Millisecond))

				// The first fetch succeeds.
				requireEntry(t, store, "Test")
				assert.Equal(t, int32(1), requestCount.Load())

				// Let the cache expire.
				time.Sleep(20 * time.Millisecond)

				// FindMatch starts a refresh, which fails, but it still
				// returns the cached entry.
				requireEntry(t, store, "Test")

				// The store sent a second request for the refresh.
				assert.Equal(t, int32(2), requestCount.Load())

				// Inside the retry interval, the store serves the previous
				// catalog and does not send a request.
				requireEntry(t, store, "Test")
				assert.Equal(t, int32(2), requestCount.Load())
			})
		})
	}
}

func TestStore_Resolve(t *testing.T) {
	t.Parallel()

	schemaData := `{"type": "object"}`

	t.Run("matches known pattern", func(t *testing.T) {
		t.Parallel()

		store := newCatalogStore(t, workflowCatalog)

		requireRef(t, store, ".github/workflows/ci.yaml", workflowSchemaURL)
	})

	t.Run("no match for unknown file", func(t *testing.T) {
		t.Parallel()

		store := newCatalogStore(t, workflowCatalog)

		doc := yamltest.FirstDocumentWithPath(t, `key: value`, "random.yaml")
		_, err := store.Resolve(t.Context(), doc)
		require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch)
		require.ErrorIs(t, err, schema.ErrNoMatch)
		require.ErrorContains(t, err, "random.yaml")
	})

	t.Run("matches a relative path as written", func(t *testing.T) {
		t.Parallel()

		// Go runs a test with the package directory as its working
		// directory, so the pattern names that directory. A relative path
		// that leaves out the directory does not match the pattern,
		// whatever the working directory is.
		cwd, err := os.Getwd()
		require.NoError(t, err)

		dir := filepath.Base(cwd)
		catalog := schemastore.Catalog{
			Schemas: []schemastore.CatalogEntry{
				{
					Name:      "Local Workflow",
					URL:       "https://example.com/local.json",
					FileMatch: []string{dir + "/*.yml"},
				},
			},
		}

		store := newCatalogStore(t, catalog)

		for _, path := range []string{"ci.yml", "./ci.yml"} {
			_, err = store.FindMatch(t.Context(), path)
			require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch, path)
			// The error names the path as the caller wrote it.
			require.ErrorContains(t, err, fmt.Sprintf("%q", path))
			assert.NotContains(t, err.Error(), cwd)
		}

		// A path from a file system that carries its directories matches.
		src, err := niceyaml.NewSourceFromFS(fstest.MapFS{
			dir + "/ci.yml": &fstest.MapFile{Data: []byte("key: value\n")},
		}, dir+"/ci.yml")
		require.NoError(t, err)

		ref, err := store.Resolve(t.Context(), src.Documents()[0])
		require.NoError(t, err)
		assert.Equal(t, "https://example.com/local.json", ref.Key())

		src, err = niceyaml.NewSourceFromFS(fstest.MapFS{
			"ci.yml": &fstest.MapFile{Data: []byte("key: value\n")},
		}, "ci.yml")
		require.NoError(t, err)

		_, err = store.Resolve(t.Context(), src.Documents()[0])
		require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch)
	})

	t.Run("loads matching schema", func(t *testing.T) {
		t.Parallel()

		client := newRoutingClient(map[string]string{
			catalogURL:    marshalCatalog(t, testCatalog),
			testSchemaURL: schemaData,
		})

		ref := requireRef(t, newStore(client), "config.yaml", testSchemaURL)

		data, err := schema.NewRegistry(schema.WithHTTPClient(client)).Load(t.Context(), ref)
		require.NoError(t, err)
		assert.Equal(t, schemaData, string(data))
	})

	t.Run("error when schema URL not found", func(t *testing.T) {
		t.Parallel()

		// The client serves only the catalog, so the schema URL gets
		// status 404.
		client := newRoutingClient(map[string]string{
			catalogURL: marshalCatalog(t, testCatalog),
		})

		// The path matches, so Resolve names the schema. Only the load
		// fails, and a failed load is not a no-match.
		ref := requireRef(t, newStore(client), "config.yaml", testSchemaURL)

		_, err := schema.NewRegistry(schema.WithHTTPClient(client)).Load(t.Context(), ref)
		require.ErrorIs(t, err, schema.ErrLoad)
		require.ErrorContains(t, err, "fetch "+testSchemaURL+": status 404")
		require.NotErrorIs(t, err, schema.ErrNoMatch)
	})
}

func TestIntegration(t *testing.T) {
	t.Parallel()

	schemaData := stringtest.Input(`
		{
			"type": "object",
			"properties": {
				"on": {"type": ["string", "object"]}
			},
			"required": ["on"]
		}
	`)

	// The check function validates a document through a registry whose
	// store serves workflowCatalog.
	check := func(t *testing.T, input, filePath string) error {
		t.Helper()

		client := newRoutingClient(map[string]string{
			catalogURL:        marshalCatalog(t, workflowCatalog),
			workflowSchemaURL: schemaData,
		})

		reg := schema.NewRegistry(
			schema.WithHTTPClient(client),
			schema.WithResolvers(newStore(client)),
		)

		return reg.Check(t.Context(), yamltest.FirstDocumentWithPath(t, input, filePath))
	}

	t.Run("validates matching document", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, check(t, `on: push`, ".github/workflows/ci.yaml"))
	})

	t.Run("rejects invalid document", func(t *testing.T) {
		t.Parallel()

		require.Error(t, check(t, `name: test`, ".github/workflows/ci.yaml"))
	})

	t.Run("returns ErrNoMatch for unmatched document", func(t *testing.T) {
		t.Parallel()

		require.ErrorIs(t, check(t, `key: value`, "random.yaml"), schema.ErrNoMatch)
	})

	t.Run("fetches each schema once", func(t *testing.T) {
		t.Parallel()

		store, catalogFetches := newCountingStore(respondCatalog(t, workflowCatalog))
		schemaClient, schemaFetches := yamltest.CountingClient(yamltest.Respond(http.StatusOK, schemaData))

		reg := schema.NewRegistry(
			schema.WithHTTPClient(schemaClient),
			schema.WithResolvers(store),
		)

		for _, name := range []string{"ci.yaml", "release.yaml", "lint.yaml"} {
			doc := yamltest.FirstDocumentWithPath(t, `on: push`, ".github/workflows/"+name)

			err := reg.Check(t.Context(), doc)
			require.NoError(t, err)
		}

		assert.Equal(t, int32(1), catalogFetches.Load())
		assert.Equal(t, int32(1), schemaFetches.Load(), "the registry should fetch the schema once")
	})

	t.Run("reports an unreachable catalog and stops at the store", func(t *testing.T) {
		t.Parallel()

		var fallbackCalls atomic.Int32

		fallback := schema.ResolverFunc(func(context.Context, *niceyaml.Node) (schema.Ref, error) {
			fallbackCalls.Add(1)

			return schema.Ref{}, schema.ErrNoMatch
		})

		reg := schema.NewRegistry(
			schema.WithResolvers(schemastore.New(schemastore.WithCatalog(schema.URL("http://localhost:1"))), fallback),
		)

		doc := yamltest.FirstDocumentWithPath(t, `key: value`, "config.yaml")

		err := reg.Check(t.Context(), doc)
		require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
		require.ErrorIs(t, err, schema.ErrResolve)
		require.NotErrorIs(t, err, schema.ErrNoMatch)
		assert.Zero(t, fallbackCalls.Load(), "the registry should not try resolvers after the store")
	})

	t.Run("goes on to the next resolver behind a fail-open wrapper", func(t *testing.T) {
		t.Parallel()

		// The catalog loads through another registry, so its error matches
		// schema.ErrLoad.
		client := &http.Client{Transport: yamltest.Respond(http.StatusNotFound, "")}
		other := schema.NewRegistry(schema.WithHTTPClient(client))
		store := schemastore.New(schemastore.WithCatalog(
			schema.Loadable("catalog", func(ctx context.Context) ([]byte, error) {
				return other.Load(ctx, schema.URL(catalogURL))
			}),
		))

		tcs := map[string]struct {
			wrap func(error) error
			want int32
		}{
			"wrapper that formats the cause": {
				wrap: func(err error) error {
					//nolint:errorlint // The wrapper drops the chain of the store on purpose.
					return fmt.Errorf("%w: %v", schema.ErrNoMatch, err)
				},
				want: 1,
			},
			"wrapper that wraps the cause": {
				wrap: func(err error) error { return fmt.Errorf("%w: %w", schema.ErrNoMatch, err) },
				want: 0,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				failOpen := schema.ResolverFunc(func(ctx context.Context, doc *niceyaml.Node) (schema.Ref, error) {
					ref, err := store.Resolve(ctx, doc)
					if errors.Is(err, schemastore.ErrFetchCatalog) {
						return schema.Ref{}, tc.wrap(err)
					}

					return ref, err //nolint:wrapcheck // The wrapper passes the result of the store on.
				})

				var fallbackCalls atomic.Int32

				fallback := schema.ResolverFunc(func(context.Context, *niceyaml.Node) (schema.Ref, error) {
					fallbackCalls.Add(1)

					return schema.Ref{}, schema.ErrNoMatch
				})

				reg := schema.NewRegistry(schema.WithResolvers(failOpen, fallback))

				_, err := reg.Resolve(t.Context(), yamltest.FirstDocumentWithPath(t, `key: value`, "config.yaml"))
				require.ErrorIs(t, err, schema.ErrNoMatch)
				assert.Equal(t, tc.want, fallbackCalls.Load())
			})
		}
	})
}

// Helper functions.

// newStore creates a [*schemastore.Store] that fetches its catalog from
// catalogURL through client. It applies opts after those settings.
func newStore(client *http.Client, opts ...schemastore.Option) *schemastore.Store {
	return schemastore.New(append([]schemastore.Option{
		schemastore.WithCatalog(schema.URL(catalogURL)),
		schemastore.WithHTTPClient(client),
	}, opts...)...)
}

// newCatalogStore creates a [*schemastore.Store] whose client answers
// every URL with catalog as JSON. It applies opts after the client.
func newCatalogStore(tb testing.TB, catalog schemastore.Catalog, opts ...schemastore.Option) *schemastore.Store {
	tb.Helper()

	return newStore(respondCatalog(tb, catalog).Client(), opts...)
}

// newCountingStore creates a [*schemastore.Store] that fetches its catalog
// through rt. It applies opts after the client. It also returns a count of
// the requests that the store has sent.
func newCountingStore(rt http.RoundTripper, opts ...schemastore.Option) (*schemastore.Store, *atomic.Int32) {
	client, requests := yamltest.CountingClient(rt)

	return newStore(client, opts...), requests
}

// newFailingRefreshStore creates a [*schemastore.Store] whose transport
// answers the first request with testCatalog and every later one with
// status 503. It applies opts after the client. It also returns a count of
// the requests that the store has sent.
func newFailingRefreshStore(tb testing.TB, opts ...schemastore.Option) (*schemastore.Store, *atomic.Int32) {
	tb.Helper()

	first, later := respondCatalog(tb, testCatalog), yamltest.Respond(http.StatusServiceUnavailable, "")

	var calls atomic.Int32

	return newCountingStore(yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) > 1 {
			return later(r)
		}

		return first(r)
	}), opts...)
}

// respondCatalog returns a transport function that answers every URL with
// catalog as JSON.
//
// Tests in this package fetch through transport functions like this one
// rather than from test servers on http.DefaultTransport. Closing a test
// server closes the idle connections of http.DefaultTransport. That
// transport returns a connection to its idle pool immediately before it
// returns a response without a body to the client. So a request that
// another test has in flight can fail with "transport connection broken"
// instead of getting its response.
func respondCatalog(tb testing.TB, catalog schemastore.Catalog) yamltest.RoundTripFunc {
	tb.Helper()

	return yamltest.Respond(http.StatusOK, marshalCatalog(tb, catalog))
}

// panicTransport is a transport function that panics.
func panicTransport(*http.Request) (*http.Response, error) {
	panic("transport bug")
}

// panicFilter is a catalog filter that panics.
func panicFilter(schemastore.CatalogEntry) bool {
	panic("filter bug")
}

// goexitTransport is a transport function that calls runtime.Goexit, as
// t.FailNow does.
func goexitTransport(*http.Request) (*http.Response, error) {
	runtime.Goexit()

	panic("unreachable")
}

// goexitFilter is a catalog filter that calls runtime.Goexit, as t.FailNow
// does.
func goexitFilter(schemastore.CatalogEntry) bool {
	runtime.Goexit()

	return true
}

// raisedByLookup looks config.yaml up in store and returns what the lookup
// raises, as [capture.Run] reports it. A panic gives a
// [*capture.PanicError], and a call to runtime.Goexit gives
// [capture.ErrGoexit]. For a lookup that returns, raisedByLookup returns
// errLookupReturned.
func raisedByLookup(t *testing.T, store *schemastore.Store) error {
	t.Helper()

	return capturedRun(t, func() error {
		//nolint:errcheck // Only a panic or a call to runtime.Goexit counts here.
		_, _ = store.FindMatch(t.Context(), "config.yaml")

		return errLookupReturned
	})
}

// capturedRun returns what [capture.Run] returns for fn: the error of fn,
// a [*capture.PanicError], or [capture.ErrGoexit]. It calls capture.Run on
// a goroutine of its own and waits for the result with receive. So the
// test fails rather than hangs when fn does not end within the time that
// receive waits.
func capturedRun(t *testing.T, fn func() error) error {
	t.Helper()

	results := make(chan error, 1)

	go func() {
		results <- capture.Run(fn)
	}()

	return receive(t, results)
}

// newRoutingClient returns a client whose transport answers each URL in
// routes with its body and every other URL with status 404.
func newRoutingClient(routes map[string]string) *http.Client {
	return yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, ok := routes[r.URL.String()]
		if !ok {
			return yamltest.Respond(http.StatusNotFound, "")(r)
		}

		return yamltest.Respond(http.StatusOK, body)(r)
	}).Client()
}

// marshalCatalog returns catalog as JSON.
func marshalCatalog(tb testing.TB, catalog schemastore.Catalog) string {
	tb.Helper()

	data, err := json.Marshal(catalog)
	require.NoError(tb, err)

	return string(data)
}

// newHeldStore creates a [*schemastore.Store] whose transport answers
// every URL with a one-entry catalog whose pattern matches every .yaml
// file. It applies opts after the client. The entry takes its name from
// the request count, so the first one is "Catalog 1". The transport
// answers the first immediate requests at once and holds each later one
// until the caller calls release or the context of the request ends. The
// returned counter holds the number of requests that the transport has
// received. The cleanup of the test releases the held requests.
//
// The transport replaces a test server so that the store works inside a
// synctest bubble. There, a goroutine that waits on a socket does not
// count as durably blocked.
func newHeldStore(
	t *testing.T,
	immediate int32,
	opts ...schemastore.Option,
) (*schemastore.Store, *atomic.Int32, func()) {
	t.Helper()

	var requests atomic.Int32

	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	t.Cleanup(release)

	client := yamltest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if n > immediate {
			select {
			case <-unblock:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}

		data, err := json.Marshal(schemastore.Catalog{
			Schemas: []schemastore.CatalogEntry{{
				Name:      fmt.Sprintf("Catalog %d", n),
				URL:       testSchemaURL,
				FileMatch: []string{"*.yaml"},
			}},
		})
		if err != nil {
			return nil, fmt.Errorf("marshal catalog: %w", err)
		}

		return yamltest.Respond(http.StatusOK, string(data))(r)
	}).Client()

	return newStore(client, opts...), &requests, release
}

// requireEntry looks config.yaml up in store and requires the entry named
// want.
func requireEntry(t *testing.T, store *schemastore.Store, want string) {
	t.Helper()

	entry, err := store.FindMatch(t.Context(), "config.yaml")
	require.NoError(t, err)
	assert.Equal(t, want, entry.Name)
}

// requireFetchError looks config.yaml up in store and requires the error
// of a failed catalog fetch, which is not a no-match.
func requireFetchError(t *testing.T, store *schemastore.Store) {
	t.Helper()

	_, err := store.FindMatch(t.Context(), "config.yaml")
	require.ErrorIs(t, err, schemastore.ErrFetchCatalog)
	require.NotErrorIs(t, err, schema.ErrNoMatch)
}

// requireRef resolves a document at filePath through store and returns its
// reference, which must name the schema at wantURL.
func requireRef(t *testing.T, store *schemastore.Store, filePath, wantURL string) schema.Ref {
	t.Helper()

	doc := yamltest.FirstDocumentWithPath(t, `key: value`, filePath)

	ref, err := store.Resolve(t.Context(), doc)
	require.NoError(t, err)
	assert.Equal(t, wantURL, ref.Key())

	return ref
}

// findMatchResult holds what the FindMatch call that findMatchAsync
// started returned.
type findMatchResult struct {
	err   error
	entry schemastore.CatalogEntry
}

// findMatchAsync looks up config.yaml with FindMatch in a new goroutine
// and sends the result on the returned channel.
func findMatchAsync(ctx context.Context, store *schemastore.Store) <-chan findMatchResult {
	results := make(chan findMatchResult, 1)

	go func() {
		entry, err := store.FindMatch(ctx, "config.yaml")
		results <- findMatchResult{err: err, entry: entry}
	}()

	return results
}

// requireFound receives the result of a lookup that findMatchAsync started
// and requires the entry named want.
func requireFound(t *testing.T, results <-chan findMatchResult, want string) {
	t.Helper()

	result := receive(t, results)
	require.NoError(t, result.err)
	assert.Equal(t, want, result.entry.Name)
}

// requireDeadlineExceeded receives the result of a lookup that
// findMatchAsync started and requires the error of a fetch whose context
// passed its deadline.
func requireDeadlineExceeded(t *testing.T, results <-chan findMatchResult) {
	t.Helper()

	result := receive(t, results)
	require.ErrorIs(t, result.err, schemastore.ErrFetchCatalog)
	require.ErrorIs(t, result.err, context.DeadlineExceeded)
}

// receive returns the next value from ch and fails the test when none
// arrives within five seconds. Inside a synctest bubble the five seconds
// pass on the bubble's clock, which moves only when every goroutine waits.
// So a failure there means that the value never arrives.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()

	select {
	case v := <-ch:
		return v

	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a value")

		var zero T

		return zero
	}
}

func TestStore_ParseErrorRedactsCredentials(t *testing.T) {
	t.Parallel()

	store := schemastore.New(
		schemastore.WithCatalog(schema.URL("http://svc:hunter2@example.com/catalog.json")),
		schemastore.WithHTTPClient(yamltest.Respond(http.StatusOK, "<html>not json</html>").Client()),
	)

	_, err := store.FindMatch(t.Context(), "a.yaml")
	require.Error(t, err)

	// The message hides the password of the catalog URL, as the error of a
	// failed fetch does.
	assert.Contains(t, err.Error(), "svc:xxxxx@")
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestStore_FindMatchSupportedPatterns(t *testing.T) {
	t.Parallel()

	// A pattern whose braces expand past the limit does not match a file.
	braces := strings.Repeat("{a,b}", 11) + ".yaml"

	// Expanding this exclusion takes all the work that the limit allows.
	// The "!" adds a byte to each of the 512 patterns that the expansion
	// builds. So the store must check the exclusion without it, as
	// matching does, to keep the exclusion.
	excludeName := strings.Repeat("a", 512) + strings.Repeat("b", 1008) + ".yaml"
	exclusion := "!**/exclude/" + strings.Repeat("{a}", 512) + strings.Repeat("b", 1008) + ".yaml"

	_, err := filepaths.ExpandBraces(exclusion[1:])
	require.NoError(t, err)

	_, err = filepaths.ExpandBraces(exclusion)
	require.ErrorIs(t, err, filepaths.ErrBraceLimit)

	// The store keeps the patterns of an entry that can match a YAML file
	// and drops the rest. FindMatch returns the patterns that the store
	// kept.
	catalog := schemastore.Catalog{Schemas: []schemastore.CatalogEntry{
		// A pattern whose extension holds a wildcard can match a YAML
		// file, so the store keeps it. It drops a pattern whose literal
		// extension it does not support.
		{
			Name:      "Azure Pipelines",
			URL:       "https://example.com/azure.json",
			FileMatch: []string{"**/azure-pipelines*.y*ml", "*.toml"},
		},

		// A file name without an extension can belong to a YAML file, as
		// .clang-format and .yamllint do. So the store keeps such a
		// pattern beside the patterns with a YAML extension. It still
		// drops a pattern with an extension that it does not support.
		{
			Name:      "clang-format",
			URL:       "https://example.com/clang-format.json",
			FileMatch: []string{".clang-format"},
		},
		{
			Name:      "yamllint",
			URL:       "https://example.com/yamllint.json",
			FileMatch: []string{"**/.yamllint", "**/.yamllint.yaml", "**/.yamllint.yml", "**/.yamllint.toml"},
		},
		{
			Name:      "BOSH job spec",
			URL:       "https://example.com/bosh.json",
			FileMatch: []string{"**/jobs/*/spec"},
		},

		// Many YAML formats use an extension of their own, so the store
		// keeps their patterns. It drops only the patterns for formats
		// known not to be YAML, such as TOML and JSON with comments.
		{
			Name:      "Citation File Format",
			URL:       "https://example.com/cff.json",
			FileMatch: []string{"CITATION.cff"},
		},
		{
			Name:      "Helm Chart.lock",
			URL:       "https://example.com/chart-lock.json",
			FileMatch: []string{"Chart.lock"},
		},
		{
			Name:      "Sublime Syntax",
			URL:       "https://example.com/sublime-syntax.json",
			FileMatch: []string{"*.sublime-syntax"},
		},
		{
			Name:      "Biome",
			URL:       "https://example.com/biome.json",
			FileMatch: []string{"biome.json", "biome.jsonc"},
		},

		// The store drops a pattern whose braces expand past the limit
		// from the entry, as it drops a pattern for a format that is not
		// YAML. An entry left without patterns does not match any file.
		{
			Name:      "Mixed",
			URL:       "https://example.com/mixed.json",
			FileMatch: []string{"**/mixed/*.yaml", "**/mixed/" + braces},
		},
		{
			Name:      "Braces",
			URL:       "https://example.com/braces.json",
			FileMatch: []string{"**/braces/" + braces},
		},
		{
			Name:      "Exclusion",
			URL:       "https://example.com/exclusion.json",
			FileMatch: []string{"**/exclude/*.yaml", exclusion},
		},
	}}

	store := newCatalogStore(t, catalog)

	tcs := map[string]struct {
		file string
		// The name and the kept patterns of the matching entry, or empty
		// for no match.
		want          string
		wantFileMatch []string
	}{
		"wildcard extension": {
			file:          "ci/azure-pipelines.yaml",
			want:          "Azure Pipelines",
			wantFileMatch: []string{"**/azure-pipelines*.y*ml"},
		},
		"unsupported extension beside a wildcard one": {file: "ci/azure.toml"},
		"hidden file without an extension": {
			file:          "/repo/.clang-format",
			want:          "clang-format",
			wantFileMatch: []string{".clang-format"},
		},
		"extensionless pattern beside YAML patterns": {
			file:          "/repo/.yamllint",
			want:          "yamllint",
			wantFileMatch: []string{"**/.yamllint", "**/.yamllint.yaml", "**/.yamllint.yml"},
		},
		"YAML pattern of the same entry": {
			file:          "/repo/.yamllint.yml",
			want:          "yamllint",
			wantFileMatch: []string{"**/.yamllint", "**/.yamllint.yaml", "**/.yamllint.yml"},
		},
		"plain name without an extension": {
			file:          "/repo/jobs/web/spec",
			want:          "BOSH job spec",
			wantFileMatch: []string{"**/jobs/*/spec"},
		},
		"unsupported extension": {file: "/repo/.yamllint.toml"},
		"cff extension": {
			file:          "/repo/CITATION.cff",
			want:          "Citation File Format",
			wantFileMatch: []string{"CITATION.cff"},
		},
		"lock extension": {
			file:          "/repo/charts/app/Chart.lock",
			want:          "Helm Chart.lock",
			wantFileMatch: []string{"Chart.lock"},
		},
		"hyphenated extension": {
			file:          "/repo/x.sublime-syntax",
			want:          "Sublime Syntax",
			wantFileMatch: []string{"*.sublime-syntax"},
		},
		"JSON pattern beside a JSONC pattern": {
			file:          "/repo/biome.json",
			want:          "Biome",
			wantFileMatch: []string{"biome.json"},
		},
		"jsonc extension": {file: "/repo/biome.jsonc"},
		"pattern beside one past the limit": {
			file:          "/repo/mixed/x.yaml",
			want:          "Mixed",
			wantFileMatch: []string{"**/mixed/*.yaml"},
		},
		"pattern past the limit": {file: "/repo/braces/" + strings.Repeat("a", 11) + ".yaml"},
		"pattern beside an exclusion at the limit": {
			file:          "/repo/exclude/x.yaml",
			want:          "Exclusion",
			wantFileMatch: []string{"**/exclude/*.yaml", exclusion},
		},
		"file an exclusion at the limit excludes": {file: "/repo/exclude/" + excludeName},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			entry, err := store.FindMatch(t.Context(), tc.file)
			if tc.want == "" {
				require.ErrorIs(t, err, schemastore.ErrNoCatalogMatch)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, entry.Name)
			assert.Equal(t, tc.wantFileMatch, entry.FileMatch)
		})
	}
}
