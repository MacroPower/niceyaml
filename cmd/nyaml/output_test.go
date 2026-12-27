package main

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutputFormat_String(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want   string
		format outputFormat
	}{
		"text":    {format: outputText, want: "text"},
		"json":    {format: outputJSON, want: "json"},
		"unknown": {format: outputFormat(9), want: "outputFormat(9)"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.format.String())
		})
	}
}

func TestOutputFormat_MarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err    error
		want   string
		format outputFormat
	}{
		"text":           {format: outputText, want: "text"},
		"json":           {format: outputJSON, want: "json"},
		"past the last":  {format: outputJSON + 1, err: errUnknownOutput},
		"negative value": {format: -1, err: errUnknownOutput},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.format.MarshalText()
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Contains(t, err.Error(), tc.format.String())
				assert.Nil(t, got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

func TestOutputFormat_UnmarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		text string
		// The value of the receiver before the call.
		before outputFormat
		want   outputFormat
	}{
		"text":         {text: "text", before: outputJSON, want: outputText},
		"json":         {text: "json", before: outputText, want: outputJSON},
		"unknown name": {text: "yaml", before: outputJSON, want: outputJSON, err: errUnknownOutput},
		"another case": {text: "JSON", before: outputText, want: outputText, err: errUnknownOutput},
		"empty":        {text: "", before: outputJSON, want: outputJSON, err: errUnknownOutput},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.before

			err := got.UnmarshalText([]byte(tc.text))
			assert.Equal(t, tc.want, got)

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Contains(t, err.Error(), "want text or json")

				return
			}

			require.NoError(t, err)
		})
	}
}

func TestAddOutputFlagCompletion(t *testing.T) {
	t.Parallel()

	// The directive 4 keeps the shell from offering file names.
	out := &bytes.Buffer{}

	require.NoError(t, quietValidateCmd(out, io.Discard, "__complete", "-o", "").Execute())
	assert.Equal(t, "text\njson\n:4\n", out.String())
}
