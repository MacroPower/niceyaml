package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/fang/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/fangs"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

// TestRootCmdProfileFlags checks that each profile flag writes its
// profile. It also checks that a run samples blocking events only when it
// writes a block profile, and contention events only when it writes a
// mutex profile.
//
// The profiler configures process-wide runtime settings, so these tests do
// not run in parallel.
//
//nolint:paralleltest // See above.
func TestRootCmdProfileFlags(t *testing.T) {
	tcs := map[string]struct {
		flag      string
		wantMutex int
		wantBlock bool
	}{
		"no profile flags": {},
		"heap profile":     {flag: "--heap-profile"},
		"allocs profile":   {flag: "--allocs-profile"},
		"cpu profile":      {flag: "--cpu-profile"},
		"block profile":    {flag: "--block-profile", wantBlock: true},
		"mutex profile":    {flag: "--mutex-profile", wantMutex: 1},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // See above.
		t.Run(name, func(t *testing.T) {
			runtime.SetBlockProfileRate(0)
			runtime.SetMutexProfileFraction(0)
			t.Cleanup(func() {
				runtime.SetBlockProfileRate(0)
				runtime.SetMutexProfileFraction(0)
			})

			dir := t.TempDir()

			yamlPath := yamltest.WriteFile(t, dir, "doc.yaml", "name: a\n")

			// An explicit schema keeps validate from fetching the
			// SchemaStore catalog.
			schemaPath := yamltest.WriteFile(t, dir, "schema.json", `{"type": "object"}`)

			profilePath := filepath.Join(dir, "out.prof")

			args := []string{"validate", "--schema", schemaPath, yamlPath}
			if tc.flag != "" {
				args = append(args, tc.flag, profilePath)
			}

			rootCmd, stopProfiler := newRootCmd()
			rootCmd.SetOut(io.Discard)
			rootCmd.SetErr(io.Discard)
			rootCmd.SetArgs(args)

			require.NoError(t, rootCmd.Execute())

			// Given a negative rate, SetMutexProfileFraction reports the
			// current fraction and keeps it.
			gotMutex := runtime.SetMutexProfileFraction(-1)

			// The runtime does not offer a getter for the block profile
			// rate, so the test waits on a channel one time and checks
			// whether the block profile counted the wait. At rate 0 the
			// runtime does not record any blocking events.
			before := blockEvents()

			// The runtime counts the wait only if the receive parks. In a
			// synctest bubble the sleep ends only once every goroutine in
			// the bubble has durably blocked, so done closes only after
			// the receive has parked on it.
			synctest.Test(t, func(*testing.T) {
				done := make(chan struct{})
				go func() {
					time.Sleep(10 * time.Millisecond)
					close(done)
				}()

				<-done
			})

			gotBlock := blockEvents() > before

			require.NoError(t, stopProfiler())
			assert.Equal(t, tc.wantMutex, gotMutex)
			assert.Equal(t, tc.wantBlock, gotBlock)

			if tc.flag != "" {
				assert.FileExists(t, profilePath)
			}
		})
	}
}

// blockEvents returns the number of blocking events the block profile has
// counted since the process started.
func blockEvents() int64 {
	n, _ := runtime.BlockProfile(nil)

	for {
		// Leave room for records that other goroutines add between calls.
		records := make([]runtime.BlockProfileRecord, n+16)

		var ok bool

		n, ok = runtime.BlockProfile(records)
		if !ok {
			continue
		}

		var count int64

		for i := range records[:n] {
			count += records[i].Count
		}

		return count
	}
}

func TestExitCode(t *testing.T) {
	t.Parallel()

	// The bomb expands to 10^5 scalars from a few hundred bytes, and it
	// conforms to the schema otherwise.
	bomb := "name: a\n" + yamltest.AliasLevels(5)

	// Each case runs nyaml validate in a directory of its own that holds
	// schema.json, the schema of nameSchema. An argument that does not
	// name a flag names a path in that directory.
	tcs := map[string]struct {
		// Contents of the files to write, by name.
		files    map[string]string
		args     []string
		canceled bool
		want     int
	}{
		"valid document": {
			files: map[string]string{"a.yaml": "name: a\n"},
			args:  []string{"--schema", "schema.json", "a.yaml"},
			want:  0,
		},
		"valid document of many aliases to a small mapping": {
			files: map[string]string{
				"a.yaml": stringtest.LinesLF(
					"name: a",
					"base: &b {os: linux, arch: amd64}",
					"matrix:",
				) + strings.Repeat("  - *b\n", 400),
			},
			args: []string{"--schema", "schema.json", "a.yaml"},
			want: 0,
		},
		"schema violation": {
			files: map[string]string{"a.yaml": "value: 1\n"},
			args:  []string{"--schema", "schema.json", "a.yaml"},
			want:  exitInvalid,
		},
		"syntax error": {
			files: map[string]string{"a.yaml": "name: [\n"},
			args:  []string{"--schema", "schema.json", "a.yaml"},
			want:  exitInvalid,
		},
		"document past the alias limit": {
			files: map[string]string{"a.yaml": bomb},
			args:  []string{"--schema", "schema.json", "a.yaml"},
			want:  exitInvalid,
		},
		"invalid documents in two files": {
			files: map[string]string{"a.yaml": "value: 1\n", "b.yaml": "name: [\n"},
			args:  []string{"--schema", "schema.json", "a.yaml", "b.yaml"},
			want:  exitInvalid,
		},
		"file that does not read": {
			args: []string{"--schema", "schema.json", "missing.yaml"},
			want: exitFailure,
		},
		"invalid document beside a file that does not read": {
			files: map[string]string{"a.yaml": "value: 1\n"},
			args:  []string{"--schema", "schema.json", "a.yaml", "missing.yaml"},
			want:  exitFailure,
		},
		"schema that does not load": {
			files: map[string]string{"a.yaml": "name: a\n"},
			args:  []string{"--schema", "missing.json", "a.yaml"},
			want:  exitFailure,
		},
		"invalid document beside a directive that does not load": {
			files: map[string]string{
				"a.yaml": yamltest.SchemaDirective("./schema.json", "value: 1\n"),
				"b.yaml": yamltest.SchemaDirective("./missing.json", "name: b\n"),
			},
			args: []string{"a.yaml", "b.yaml"},
			want: exitFailure,
		},
		"valid document under a YAML schema": {
			files: map[string]string{"schema.yaml": "required: [name]\n", "a.yaml": "name: a\n"},
			args:  []string{"--schema", "schema.yaml", "a.yaml"},
			want:  0,
		},
		"violation of a YAML schema": {
			files: map[string]string{"schema.yaml": "required: [name]\n", "a.yaml": "value: 1\n"},
			args:  []string{"--schema", "schema.yaml", "a.yaml"},
			want:  exitInvalid,
		},
		"YAML schema that does not parse": {
			files: map[string]string{"schema.yaml": "required: [name\n", "a.yaml": "name: a\n"},
			args:  []string{"--schema", "schema.yaml", "a.yaml"},
			want:  exitFailure,
		},
		"valid document under a directive that names a YAML schema": {
			files: map[string]string{
				"schema.yaml": "required: [name]\n",
				"a.yaml":      yamltest.SchemaDirective("./schema.yaml", "name: a\n"),
			},
			args: []string{"a.yaml"},
			want: 0,
		},
		"violation of a YAML schema that a directive names": {
			files: map[string]string{
				"schema.yaml": "required: [name]\n",
				"a.yaml":      yamltest.SchemaDirective("./schema.yaml", "value: 1\n"),
			},
			args: []string{"a.yaml"},
			want: exitInvalid,
		},
		"invalid document beside a directive whose YAML schema does not parse": {
			files: map[string]string{
				"schema.yaml": "required: [name\n",
				"a.yaml":      yamltest.SchemaDirective("./schema.json", "value: 1\n"),
				"b.yaml":      yamltest.SchemaDirective("./schema.yaml", "name: b\n"),
			},
			args: []string{"a.yaml", "b.yaml"},
			want: exitFailure,
		},
		"invalid documents as JSON": {
			files: map[string]string{"a.yaml": "value: 1\n", "b.yaml": "name: [\n"},
			args:  []string{"--output=json", "--schema", "schema.json", "a.yaml", "b.yaml"},
			want:  exitInvalid,
		},
		"invalid document beside a file that does not read as JSON": {
			files: map[string]string{"a.yaml": "value: 1\n"},
			args:  []string{"--output=json", "--schema", "schema.json", "a.yaml", "missing.yaml"},
			want:  exitFailure,
		},
		"no file argument": {
			args: []string{"--schema", "schema.json"},
			want: exitFailure,
		},
		"canceled run": {
			files:    map[string]string{"a.yaml": "value: 1\n"},
			args:     []string{"--schema", "schema.json", "a.yaml"},
			canceled: true,
			want:     exitFailure,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			yamltest.WriteFile(t, dir, "schema.json", string(nameSchema))

			yamltest.WriteFiles(t, dir, tc.files)

			args := make([]string, 0, len(tc.args))
			for _, arg := range tc.args {
				if !strings.HasPrefix(arg, "-") {
					arg = filepath.Join(dir, arg)
				}

				args = append(args, arg)
			}

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			if tc.canceled {
				cancel()
			}

			assert.Equal(t, tc.want, exitCode(quietValidateCmd(io.Discard, io.Discard, args...).ExecuteContext(ctx)))
		})
	}
}

// TestRootCmdStopWithoutStart covers a command that never reaches
// PersistentPreRunE, such as --help or a flag parse error, and so does not
// leave a profiler behind.
//
//nolint:paralleltest // See above.
func TestRootCmdStopWithoutStart(t *testing.T) {
	_, stopProfiler := newRootCmd()

	require.NoError(t, stopProfiler())
}

func TestErrorHandler(t *testing.T) {
	t.Parallel()

	src := niceyaml.NewSourceFromString("name: a\n")
	err := yamltest.Bind(t, src, niceyaml.NewError("bad name", niceyaml.AtPath(paths.MustParse("$.name"))))

	// A writer that is not a terminal does not report its background, so
	// the excerpt takes the dark theme, drawn on the terminal's own
	// background.
	plainCharm := theme.Charm().Styles().With(style.WithSurface(nil))
	want := fangs.NewErrorHandler(fangs.WithPrinter(printer.New(printer.WithStyles(plainCharm))))

	render := func(handler fang.ErrorHandler, err error) string {
		var buf bytes.Buffer

		handler(&colorprofile.Writer{Forward: &buf, Profile: colorprofile.TrueColor}, fang.Styles{}, err)

		return buf.String()
	}

	assert.Equal(t, render(want, err), render(errorHandler(), err))

	// Stdout holds the problems of a reported error, also when a caller
	// wraps it.
	reported := &reportedError{err: err}
	assert.Empty(t, render(errorHandler(), reported))
	assert.Empty(t, render(errorHandler(), fmt.Errorf("validate: %w", reported)))
}

func TestHelpColorScheme(t *testing.T) {
	t.Parallel()

	csFunc := helpColorScheme()

	tcs := map[string]struct {
		isDark bool
		want   fang.ColorScheme
	}{
		"light terminal": {isDark: false, want: fangs.ColorScheme(theme.CharmLight())},
		"dark terminal":  {isDark: true, want: fangs.ColorScheme(theme.Charm())},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, csFunc(lipgloss.LightDark(tc.isDark)))
		})
	}
}
