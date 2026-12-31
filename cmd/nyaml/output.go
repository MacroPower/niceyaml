package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"
	"go.jacobcolvin.com/x/cobras"

	"go.jacobcolvin.com/niceyaml"
)

// errUnknownOutput reports text or an [outputFormat] value that does not
// name one of the outputFormat constants. [outputFormat.MarshalText] and
// [outputFormat.UnmarshalText] return it.
var errUnknownOutput = errors.New("unknown output format")

// outputFormat specifies the format in which a command writes its results.
// It is the value of the --output flag, which [addOutputFlag] adds.
type outputFormat int

const (
	// The outputText format is for a person to read. It is the zero value.
	outputText outputFormat = iota
	// The outputJSON format writes one JSON object on each line, for a
	// program to read.
	outputJSON
)

// String returns "text" for [outputText], "json" for [outputJSON], and
// "outputFormat(n)" for any other value n.
func (f outputFormat) String() string {
	switch f {
	case outputText:
		return "text"
	case outputJSON:
		return "json"
	default:
		return "outputFormat(" + strconv.Itoa(int(f)) + ")"
	}
}

// MarshalText implements [encoding.TextMarshaler]. The text is the name
// that [outputFormat.String] returns. For a value that is not one of the
// outputFormat constants, MarshalText returns an error that wraps
// [errUnknownOutput].
func (f outputFormat) MarshalText() ([]byte, error) {
	if f < outputText || f > outputJSON {
		return nil, fmt.Errorf("%w: %v", errUnknownOutput, f)
	}

	return []byte(f.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler]. It reads the name
// of a format, "text" or "json", as [outputFormat.String] writes it. For
// any other text, it returns an error that wraps [errUnknownOutput] and
// leaves f as it was.
func (f *outputFormat) UnmarshalText(text []byte) error {
	for format := outputText; format <= outputJSON; format++ {
		if string(text) == format.String() {
			*f = format

			return nil
		}
	}

	return fmt.Errorf("%w %q, want text or json", errUnknownOutput, text)
}

// addOutputFlag adds the --output flag to cmd, with -o as its short form
// and [outputText] as its default. The returned format holds the value of
// the flag after cmd parses its flags. An unknown name fails that parse.
// Shell completion offers the name of each format.
func addOutputFlag(cmd *cobra.Command) *outputFormat {
	var (
		output outputFormat
		names  []cobra.Completion
	)

	for format := outputText; format <= outputJSON; format++ {
		names = append(names, format.String())
	}

	cmd.Flags().TextVarP(&output, "output", "o", outputText, "Output format, text or json")

	// The registration fails only for a flag that cmd does not have, or
	// for one that has a completion already.
	cobras.Must(cmd.RegisterFlagCompletionFunc("output",
		cobra.FixedCompletions(names, cobra.ShellCompDirectiveNoFileComp)))

	return &output
}

// problemWriter writes problems as JSON Lines, one object for each node
// that [niceyaml.Problems] yields. It keeps the first error of a write and
// writes nothing after it. A caller thus checks for an error only at the
// end of the run, with [problemWriter.report]. A nil problemWriter writes
// nothing, for a run whose output is not JSON.
//
// Create instances with [newProblemWriter].
type problemWriter struct {
	enc *json.Encoder
	err error
}

// newProblemWriter creates a new [problemWriter] that writes to w.
func newProblemWriter(w io.Writer) *problemWriter {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	return &problemWriter{enc: enc}
}

// write writes each problem of err on a line of its own. A nil err does
// not hold a problem, so write does not write a line for it.
func (w *problemWriter) write(err error) {
	if w == nil {
		return
	}

	for problem := range niceyaml.Problems(err) {
		if w.err != nil {
			return
		}

		w.err = w.enc.Encode(problem)
	}
}

// report returns the error of a run whose errors are errs, or nil when the
// run does not have an error. The caller passed each of errs to
// [problemWriter.write] already.
//
// When every write succeeded, report returns the errors in a
// [reportedError], so stderr does not repeat them. Otherwise the output
// lacks problems, so report returns the errors with the error of the
// write, for stderr to show them all. A nil problemWriter returns the
// errors alone, because it did not write them.
func (w *problemWriter) report(errs []error) error {
	err := errors.Join(errs...)

	switch {
	case w == nil:
		return err
	case w.err != nil:
		return errors.Join(err, fmt.Errorf("write the problems: %w", w.err))
	case err != nil:
		return &reportedError{err: err}
	default:
		return nil
	}
}

// reportedError is the error of a run that wrote every problem of err to
// stdout already. [errorHandler] prints nothing for it, and [exitCode]
// returns the status of err.
type reportedError struct {
	err error
}

// Error returns the message of the reported error.
func (e *reportedError) Error() string {
	return e.err.Error()
}

// Unwrap returns the reported error.
func (e *reportedError) Unwrap() error {
	return e.err
}
