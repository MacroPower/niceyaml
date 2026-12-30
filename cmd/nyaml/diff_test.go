package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

func TestDiffCmdPrint(t *testing.T) {
	t.Parallel()

	// Stdout is not a terminal, so diff prints the hunks of each pair of
	// adjacent files and exits rather than open the interactive viewer.
	tcs := map[string]struct {
		err  error
		want string
		args []string
		// Runs the command with a context that has ended.
		canceled bool
	}{
		"two files": {
			args: []string{"a.yaml", "b.yaml"},
			want: stringtest.LinesLF(
				"--- DIR/a.yaml",
				"+++ DIR/b.yaml",
				"      @@ -1,2 +1,3 @@",
				"   1  a: 1",
				"   2 -b: [1, 2]",
				"   2 +b: [1, 3]",
				"   3 +c: 3",
			),
		},
		"each adjacent pair": {
			args: []string{"a.yaml", "b.yaml", "empty.yaml"},
			want: stringtest.LinesLF(
				"--- DIR/a.yaml",
				"+++ DIR/b.yaml",
				"      @@ -1,2 +1,3 @@",
				"   1  a: 1",
				"   2 -b: [1, 2]",
				"   2 +b: [1, 3]",
				"   3 +c: 3",
				"",
				"--- DIR/b.yaml",
				"+++ DIR/empty.yaml",
				"      @@ -1,3 +0,0 @@",
				"   1 -a: 1",
				"   2 -b: [1, 3]",
				"   3 -c: 3",
			),
		},
		"files with the same lines": {
			args: []string{"a.yaml", "copy.yaml"},
			want: "",
		},
		"without line numbers": {
			args: []string{"--line-numbers=false", "a.yaml", "b.yaml"},
			want: stringtest.LinesLF(
				"--- DIR/a.yaml",
				"+++ DIR/b.yaml",
				" @@ -1,2 +1,3 @@",
				" a: 1",
				"-b: [1, 2]",
				"+b: [1, 3]",
				"+c: 3",
			),
		},
		"a glob that names two files": {
			args: []string{"[ab].yaml"},
			want: stringtest.LinesLF(
				"--- DIR/a.yaml",
				"+++ DIR/b.yaml",
				"      @@ -1,2 +1,3 @@",
				"   1  a: 1",
				"   2 -b: [1, 2]",
				"   2 +b: [1, 3]",
				"   3 +c: 3",
			),
		},
		"one file": {
			args: []string{"a.yaml"},
			err:  errTooFewFiles,
		},
		"canceled": {
			args:     []string{"a.yaml", "b.yaml"},
			canceled: true,
			err:      context.Canceled,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			if tc.canceled {
				var cancel context.CancelFunc

				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			got, want, err := runPrint(ctx, t, diffCmd(), tc.args, tc.want)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Empty(t, got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestDiffCmdJSON(t *testing.T) {
	t.Parallel()

	const (
		abLine = `{"diff":{"changes":[{"deleted":["b: [1, 2]"],"inserted":["b: [1, 3]","c: 3"],` +
			`"before":{"start":1,"end":2},"after":{"start":1,"end":3}}]},` +
			`"before":"a.yaml","after":"b.yaml"}`
		bCopyLine = `{"diff":{"changes":[{"deleted":["b: [1, 3]","c: 3"],"inserted":["b: [1, 2]"],` +
			`"before":{"start":1,"end":3},"after":{"start":1,"end":2}}]},` +
			`"before":"b.yaml","after":"copy.yaml"}`
	)

	tcs := map[string]struct {
		// The name of one more file to write, which holds "a: <b> & c".
		markup string
		// The arguments after the output flag. Each argument that names a
		// YAML file is relative to the test directory.
		args []string
		// The lines of stdout, with names relative to the test directory.
		want []string
	}{
		"changed pair": {
			args: []string{"a.yaml", "b.yaml"},
			want: []string{abLine},
		},
		"files with the same lines": {
			args: []string{"a.yaml", "copy.yaml"},
			want: []string{`{"diff":{"changes":[]},"before":"a.yaml","after":"copy.yaml"}`},
		},
		"each adjacent pair": {
			args: []string{"a.yaml", "b.yaml", "copy.yaml"},
			want: []string{abLine, bCopyLine},
		},
		"flags of the other outputs": {
			args: []string{"--line-numbers=false", "--search", "b", "a.yaml", "b.yaml"},
			want: []string{abLine},
		},
		"newline and markup in a name": {
			markup: "x\n<&.yaml",
			args:   []string{"empty.yaml", "x*.yaml"},
			want: []string{
				`{"diff":{"changes":[{"deleted":[],"inserted":["a: <b> & c"],` +
					`"before":{"start":0,"end":0},"after":{"start":0,"end":1}}]},` +
					`"before":"empty.yaml","after":"x\n<&.yaml"}`,
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			yamltest.WriteFiles(t, dir, printFixtures)

			if tc.markup != "" {
				writeOrSkip(t, dir, tc.markup, "a: <b> & c\n")
			}

			args := []string{"-o", "json"}

			for _, arg := range tc.args {
				if strings.Contains(arg, ".yaml") {
					arg = filepath.Join(dir, arg)
				}

				args = append(args, arg)
			}

			var out bytes.Buffer

			require.NoError(t, quietDiffCmd(&out, args...).Execute())
			assert.Equal(t, stringtest.LinesLF(tc.want...), trimDir(t, out.String(), dir))
		})
	}
}

// quietDiffCmd returns nyaml diff set to run with args and to write its
// stdout to out. It does not print an error itself.
func quietDiffCmd(out io.Writer, args ...string) *cobra.Command {
	cmd := diffCmd()
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetOut(out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)

	return cmd
}

func TestDiffCmdJSONError(t *testing.T) {
	t.Parallel()

	// Each run compares three files. An error stops the run, and stdout
	// keeps the lines before it.
	tcs := map[string]struct {
		err error
		// The error message before the text of err, with names relative to
		// the test directory.
		msg string
		// The "after" names of the lines of stdout.
		want []string
		// Cancels the run before it starts.
		before bool
		// Cancels the run when it writes its first line.
		onWrite bool
		// Makes every write to stdout fail.
		closed bool
	}{
		"canceled before the run": {
			before: true,
			err:    context.Canceled,
			msg:    "diff a.yaml and b.yaml: ",
		},
		"canceled by the first write": {
			onWrite: true,
			err:     context.Canceled,
			msg:     "diff b.yaml and copy.yaml: ",
			want:    []string{"b.yaml"},
		},
		"closed stdout": {
			closed: true,
			err:    io.ErrClosedPipe,
			msg:    "write the diff of a.yaml and b.yaml: ",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			if tc.before {
				cancel()
			}

			dir := t.TempDir()
			yamltest.WriteFiles(t, dir, printFixtures)

			var buf bytes.Buffer

			out := writerFunc(func(p []byte) (int, error) {
				if tc.closed {
					return closedWriter{}.Write(p)
				}

				if tc.onWrite {
					cancel()
				}

				return buf.Write(p)
			})

			err := quietDiffCmd(out, "-o", "json",
				filepath.Join(dir, "a.yaml"),
				filepath.Join(dir, "b.yaml"),
				filepath.Join(dir, "copy.yaml"),
			).ExecuteContext(ctx)
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, exitFailure, exitCode(err))

			msg := strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), "")
			assert.True(t, strings.HasPrefix(msg, tc.msg), msg)

			var got []string

			for line := range strings.Lines(trimDir(t, buf.String(), dir)) {
				var pair struct {
					After string `json:"after"`
				}

				require.NoError(t, json.Unmarshal([]byte(line), &pair), line)

				got = append(got, pair.After)
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDiffCmdUnknownOutput(t *testing.T) {
	t.Parallel()

	err := quietDiffCmd(io.Discard, "-o", "yaml", "a.yaml", "b.yaml").Execute()
	require.ErrorIs(t, err, errUnknownOutput)
	assert.Contains(t, err.Error(), "want text or json")

	// The view command shares the viewer flags of diff but does not have a
	// machine-readable output.
	assert.Nil(t, viewCmd().Flags().Lookup("output"))
}

func TestDiffCmdHelp(t *testing.T) {
	t.Parallel()

	// The help names each trigger of printed output, and what each format
	// of --output writes.
	long := diffCmd().Long
	for _, want := range []string{
		"--print", "--output text", "--output json", `"changes":[]`, "half-open", "exit status",
	} {
		assert.Contains(t, long, want)
	}
}
