package yamlscan_test

import (
	"math"
	"testing"
	"time"

	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

func TestCoreValue(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		tag   token.ReservedTagKeyword
		value any
		want  any
		// Refused reports that the decoder refuses value under tag.
		refused bool
	}{
		"text under a null tag":                 {tag: token.NullTag, value: "x"},
		"text of an integer under an int tag":   {tag: token.IntegerTag, value: "0x50", want: uint64(80)},
		"text of a float under an int tag":      {tag: token.IntegerTag, value: "1.5", refused: true},
		"float under an int tag":                {tag: token.IntegerTag, value: 1.0, refused: true},
		"integer under a float tag":             {tag: token.FloatTag, value: uint64(1), want: 1.0},
		"text of an infinity under a float tag": {tag: token.FloatTag, value: "-.inf", want: math.Inf(-1)},
		"text out of range under a float tag":   {tag: token.FloatTag, value: "1e999", want: math.Inf(1)},
		"word under a float tag":                {tag: token.FloatTag, value: "x", refused: true},
		"yes under a bool tag":                  {tag: token.BooleanTag, value: "Yes", want: true},
		"no under a bool tag":                   {tag: token.BooleanTag, value: "no", want: false},
		"integer under a bool tag":              {tag: token.BooleanTag, value: uint64(1), want: true},
		"null under a bool tag":                 {tag: token.BooleanTag, refused: true},
		"base64 text under a binary tag":        {tag: token.BinaryTag, value: "a Gk=", want: []byte("hi")},
		"null under a binary tag":               {tag: token.BinaryTag, want: []byte{}},
		"other text under a binary tag":         {tag: token.BinaryTag, value: "a", refused: true},
		"date under a timestamp tag": {
			tag:   token.TimestampTag,
			value: "2001-12-14",
			want:  time.Date(2001, time.December, 14, 0, 0, 0, 0, time.UTC),
		},
		"date that does not exist": {tag: token.TimestampTag, value: "2001-13-14", refused: true},
		"null under a timestamp tag": {
			tag:     token.TimestampTag,
			refused: true,
		},
		"text under a local tag": {tag: "!t", value: "x", want: "x"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := yamlscan.CoreValue(tc.tag, tc.value)
			assert.Equal(t, !tc.refused, ok)

			if ok {
				assert.Equal(t, tc.want, got)
			}
		})
	}
}
