package yamlscan_test

import (
	"testing"

	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

func TestCoreTag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		text string
		want token.ReservedTagKeyword
	}{
		"verbatim int":              {text: "!<tag:yaml.org,2002:int>", want: token.IntegerTag},
		"verbatim binary":           {text: "!<tag:yaml.org,2002:binary>", want: token.BinaryTag},
		"verbatim merge":            {text: "!<tag:yaml.org,2002:merge>", want: token.MergeTag},
		"verbatim unreserved name":  {text: "!<tag:yaml.org,2002:x>", want: "!!x"},
		"shorthand":                 {text: "!!int", want: token.IntegerTag},
		"local tag":                 {text: "!foo", want: "!foo"},
		"verbatim tag of another":   {text: "!<tag:x>", want: "!<tag:x>"},
		"verbatim tag without end":  {text: "!<tag:yaml.org,2002:int", want: "!<tag:yaml.org,2002:int"},
		"core prefix without angle": {text: "tag:yaml.org,2002:int", want: "tag:yaml.org,2002:int"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamlscan.CoreTag(tc.text))
		})
	}
}
