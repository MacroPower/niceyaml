package yamldecode_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamldecode"
	parser "go.jacobcolvin.com/niceyaml/internal/yamlparse"
)

func TestDecodeText(t *testing.T) {
	t.Parallel()

	type named struct{ N int }

	type plain named

	type inline struct {
		V named `yaml:",inline"`
		M int
	}

	type below struct {
		V named
		M int
	}

	tcs := map[string]struct {
		v    any
		src  string
		want string
		opts int
	}{
		"inline field": {
			v:    &inline{},
			src:  "n: 1\nm: 2\n",
			opts: 1,
		},
		"inline field beside an unknown key": {
			v:    &inline{},
			src:  "n: 1\nm: 2\nx: 3\n",
			want: "$.x~",
			opts: 1,
		},
		"field that is not inline": {
			v:   &below{},
			src: "v:\n  n: 1\nm: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			custom := func(ctx context.Context, v *named, text []byte) error {
				return yaml.DecodeText(ctx, func(opts ...yaml.DecodeOption) error {
					assert.Len(t, opts, tc.opts)

					file, err := parser.ParseBytes(text, 0)
					if err != nil {
						return err
					}

					dec := yaml.NewDecoder(bytes.NewReader(nil), append(opts, yaml.DisallowUnknownField())...)

					return dec.DecodeFromNodeContext(ctx, file.Docs[0].Body, (*plain)(v))
				})
			}

			err := yaml.UnmarshalWithOptions([]byte(tc.src), tc.v,
				yaml.CustomUnmarshalerContext(custom), yaml.DisallowUnknownField(), yaml.CollectErrors())
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Equal(t, tc.want, pathOf(err))
			}
		})
	}

	t.Run("context without a function", func(t *testing.T) {
		t.Parallel()

		err := yaml.DecodeText(t.Context(), func(opts ...yaml.DecodeOption) error {
			assert.Empty(t, opts)

			return assert.AnError
		})
		require.ErrorIs(t, err, assert.AnError)
	})
}
