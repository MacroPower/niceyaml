package yamlencode_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// pointerText writes its text through a method of its pointer.
type pointerText struct {
	text string
}

func (p *pointerText) MarshalYAML() (any, error) { return p.text, nil }

func TestRefuseValue(t *testing.T) {
	t.Parallel()

	const refusal = "the type yamlencode_test.pointerText does not encode without a pointer: " +
		"hold a value of type *yamlencode_test.pointerText instead"

	type plain struct {
		X pointerText `yaml:"x"`
	}

	type omitEmpty struct {
		X pointerText `yaml:"x,omitempty"`
	}

	type omitZero struct {
		X pointerText `yaml:"x,omitzero"`
	}

	held := pointerText{text: "a"}
	own := yaml.CustomMarshalerContext(func(context.Context, pointerText) ([]byte, error) {
		return []byte("own"), nil
	})

	tcs := map[string]struct {
		input any
		want  string
		err   string
		opts  []yaml.EncodeOption
	}{
		"root":                        {input: held, err: refusal},
		"element inside an interface": {input: []any{held}, err: refusal},
		"field":                       {input: plain{X: held}, err: refusal},
		"omitempty field":             {input: omitEmpty{X: held}, err: refusal},
		"omitzero field":              {input: omitZero{X: held}, err: refusal},
		"field under OmitZero": {
			input: plain{X: held},
			opts:  []yaml.EncodeOption{yaml.OmitZero()},
			err:   refusal,
		},
		"pointer":                       {input: []any{&held}, want: "- a\n"},
		"zero element":                  {input: []any{pointerText{}}, want: "- null\n"},
		"zero field":                    {input: plain{}, want: "x: null\n"},
		"zero omitempty field":          {input: omitEmpty{}, want: "{}\n"},
		"zero omitzero field":           {input: omitZero{}, want: "{}\n"},
		"later marshaler":               {input: plain{X: held}, opts: []yaml.EncodeOption{own}, want: "x: own\n"},
		"later marshaler and omitempty": {input: omitEmpty{X: held}, opts: []yaml.EncodeOption{own}, want: "x: own\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := append([]yaml.EncodeOption{yaml.RefuseValue[pointerText]()}, tc.opts...)

			got, err := yaml.MarshalWithOptions(tc.input, opts...)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}
