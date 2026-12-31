package main

import (
	"cmp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"
)

func TestRenumber(t *testing.T) {
	t.Parallel()

	// The numbers in the name of each diff order it, so 10 applies after 2.
	first := func(headers ...string) string {
		return stringtest.JoinLF(
			"--- a/code.txt", "+++ b/code.txt",
			headers[0], " a", "-b", "+B", "+B2", " c",
			headers[1], " x", "-y", " z", "",
		)
	}
	second := func(header string) string {
		return stringtest.JoinLF("--- a/code.txt", "+++ b/code.txt", header, " B2", " c", "-d", "+D", " e", " f", "")
	}

	right := map[string]string{
		"2-first.diff":   first("@@ -1,3 +1,4 @@", "@@ -24,3 +25,2 @@ func x()"),
		"10-second.diff": second("@@ -3,5 +3,5 @@"),
	}

	letterDiff := func(header, before, after string) string {
		return stringtest.JoinLF("--- a/code.txt", "+++ b/code.txt", header, "-"+before, "+"+after, "")
	}

	code := letters("b\n", "B\nB2\n", "d\n", "D\n", "y\n", "")

	tcs := map[string]struct {
		err   error
		code  string
		diffs map[string]string
		want  map[string]string
		out   []string
	}{
		"right headers": {
			diffs: right,
			want:  right,
		},
		"wrong line counts": {
			diffs: map[string]string{
				"2-first.diff":   first("@@ -1,3 +1,3 @@", "@@ -24,9 +25 @@ func x()"),
				"10-second.diff": right["10-second.diff"],
			},
			want: right,
			out:  []string{"renumbered 2-first.diff"},
		},
		"wrong line numbers": {
			diffs: map[string]string{
				"2-first.diff":   first("@@ -1,3 +1,4 @@", "@@ -20,3 +20,2 @@ func x()"),
				"10-second.diff": second("@@ -9,5 +7,5 @@"),
			},
			want: right,
			out:  []string{"renumbered 2-first.diff", "renumbered 10-second.diff"},
		},
		"diffs with the same number": {
			diffs: map[string]string{
				"2-key.diff":   letterDiff("@@ -9 +9 @@", "b", "B"),
				"2-key-b.diff": letterDiff("@@ -9 +9 @@", "y", "Y"),
			},
			code: letters("b\n", "B\n", "y\n", "Y\n"),
			want: map[string]string{
				"2-key.diff":   letterDiff("@@ -2 +2 @@", "b", "B"),
				"2-key-b.diff": letterDiff("@@ -25 +25 @@", "y", "Y"),
			},
			out: []string{"renumbered 2-key.diff", "renumbered 2-key-b.diff"},
		},
		"hunks without context": {
			diffs: map[string]string{
				"1.diff": stringtest.JoinLF(
					"--- a/code.txt", "+++ b/code.txt",
					"@@ -2,7 +2,7 @@", "-b", "+B", "+B2",
					"@@ -4 +5 @@", "-d", "+D",
					"@@ -25,3 +26,3 @@", "-y", "",
				),
			},
			want: map[string]string{
				"1.diff": stringtest.JoinLF(
					"--- a/code.txt", "+++ b/code.txt",
					"@@ -2 +2,2 @@", "-b", "+B", "+B2",
					"@@ -4 +5 @@", "-d", "+D",
					"@@ -25 +25,0 @@", "-y", "",
				),
			},
			out: []string{"renumbered 1.diff"},
		},
		"diff that does not apply": {
			diffs: map[string]string{
				"2-first.diff": first("@@ -1,9 +1,9 @@", "@@ -24,3 +25,2 @@ func x()"),
				"10-second.diff": stringtest.JoinLF(
					"--- a/code.txt",
					"+++ b/code.txt",
					"@@ -1 +1 @@",
					"-other",
					"+text",
					"",
				),
			},
			err: errSync,
		},
		"conflict marker": {
			diffs: map[string]string{
				"2-first.diff": first("<<<<<<< HEAD\n@@ -1,3 +1,3 @@", "@@ -24,3 +25,2 @@ func x()"),
			},
			err: errNotHunk,
		},
		"conflict marker in a hunk": {
			diffs: map[string]string{
				"10-second.diff": second("@@ -3,5 +3,5 @@\n B2\n=======\n B2"),
			},
			err: errNotHunk,
		},
		"no diffs": {
			err: errNoDiffs,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"code.txt": cmp.Or(tc.code, code)}
			for name, text := range tc.diffs {
				files["patches/"+name] = text
			}

			root := newRepo(t, files)
			want := tc.want

			out, err := runTool(t, root, "renumber", "copy")
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				want = tc.diffs
			} else {
				require.NoError(t, err)
				assert.Contains(t, out, "sync.sh reproduces the package")
			}

			for name, text := range want {
				assert.Equal(t, text, readRepo(t, root, "patches/"+name))
			}

			for _, line := range tc.out {
				assert.Contains(t, out, line+"\n")
			}

			if len(tc.out) == 0 {
				assert.NotContains(t, out, "renumbered")
			}
		})
	}
}
