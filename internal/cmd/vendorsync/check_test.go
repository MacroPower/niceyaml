package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"
)

func TestCheck(t *testing.T) {
	t.Parallel()

	diff := stringtest.JoinLF("--- a/code.txt", "+++ b/code.txt", "@@ -1,3 +1,3 @@", " a", "-b", "+B", " c", "")

	tcs := map[string]struct {
		err   error
		files map[string]string
		want  []string
	}{
		"package matches its diffs": {
			files: map[string]string{"code.txt": letters("b\n", "B\n")},
			want:  []string{"sync.sh reproduces the package"},
		},
		"file changed without its diff": {
			files: map[string]string{"code.txt": letters("b\n", "B\n", "z\n", "Z\n")},
			err:   errDiffer,
			want:  []string{"\n-Z\n", "\n+z\n"},
		},
		"diff changed without its file": {
			files: map[string]string{"code.txt": letters()},
			err:   errDiffer,
			want:  []string{"\n-b\n", "\n+B\n"},
		},
		"copied file missing": {
			files: map[string]string{"code.txt": "-"},
			err:   errDiffer,
			want:  []string{"\n+B\n"},
		},
		"diff does not apply": {
			files: map[string]string{
				"code.txt":        letters("b\n", "B\n"),
				"patches/02.diff": diff,
			},
			err:  errSync,
			want: []string{"02.diff does not apply"},
		},
		"copy of another commit": {
			files: map[string]string{
				"code.txt":        letters("b\n", "B\n"),
				"UPSTREAM_COMMIT": "0000000000000000000000000000000000000000\n",
			},
			err: errCommit,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.files["patches/01.diff"] = diff
			root := newRepo(t, tc.files)

			out, err := runTool(t, root, "check")
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				out += err.Error()
			} else {
				require.NoError(t, err)
			}

			for _, want := range tc.want {
				assert.Contains(t, out, want)
			}

			if tc.files["code.txt"] != "-" {
				assert.Equal(t, tc.files["code.txt"], readRepo(t, root, "code.txt"))
			}
		})
	}
}
