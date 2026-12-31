package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/escape"
)

// errTooFewFiles is the error of a diff command whose arguments name fewer
// than two files after the glob patterns expand.
var errTooFewFiles = errors.New("diff needs at least two files")

// hunkContext is the number of unchanged lines that the printed diff shows
// around each change.
const hunkContext = 3

func diffCmd() *cobra.Command {
	var (
		flags  *viewerFlags
		output *outputFormat
	)

	cmd := &cobra.Command{
		Use:   "diff before.yaml after.yaml [file.yaml...]",
		Short: "Diff YAML files with syntax highlighting",
		Long: "Compare YAML files in the order given, each with the file before it.\n\n" +
			"On a terminal, diff opens an interactive viewer on the diff of the " +
			"last two files. Tab and shift+tab step through the files, each " +
			"shown as a diff against the file before it, and m switches the " +
			"diff to the first file or turns it off.\n\n" +
			"When stdout is not a terminal, or with --print or --output, diff " +
			"prints the changes of each pair of adjacent files to stdout and " +
			"exits.\n\n" +
			"With --output text, the default, the \"---\" line of a pair names " +
			"the earlier file, the \"+++\" line names the later one, and the " +
			"hunks below them show 3 lines of context around each change. A " +
			"pair of files with the same lines prints nothing. The colors fit " +
			"the terminal, and a pipe or a file gets plain text.\n\n" +
			"With --output json, each pair of adjacent files gets one JSON " +
			"object on a line of its own. Its \"before\" and \"after\" name the " +
			"files, and its \"diff\" holds the \"changes\". A pair of files with " +
			"the same lines has \"changes\":[]. Each change holds the text of its " +
			"\"deleted\" and \"inserted\" lines, and its \"before\" and \"after\" " +
			"hold the span of those lines in each file. The spans are half-open " +
			"and count lines from 0.\n\n" +
			"The exit status does not depend on whether the files differ.\n\n" +
			"Supports glob patterns like *.yaml. A file that the arguments " +
			"name twice counts once, so diff needs at least two files after " +
			"the patterns expand.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths, sources, err := loadFiles(args)
			if err != nil {
				return err
			}

			// A glob pattern can name several files, so this check counts
			// the files after the expansion.
			if len(sources) < 2 {
				return fmt.Errorf("%w, got %d", errTooFewFiles, len(sources))
			}

			out := cmd.OutOrStdout()

			if *output == outputJSON {
				return encodeDiffs(cmd.Context(), out, paths, sources)
			}

			// The default of --output is text, so its value does not tell
			// whether the user asked for printed text.
			printed := flags.print || cmd.Flags().Changed("output")

			tty, isTerm := terminal(out)
			if printed || !isTerm {
				return printDiffs(cmd.Context(), out, flags.lineNumbers, paths, sources)
			}

			m := newModel(&modelOptions{
				lineNumbers: flags.lineNumbers,
				search:      flags.search,
				sources:     sources,
				diff:        true,
			})

			return runViewer(cmd.Context(), tty, m)
		},
	}

	flags = addViewerFlags(cmd)
	output = addOutputFlag(cmd)

	return cmd
}

// printDiffs writes the hunks of the diff of each pair of adjacent sources
// to w, with [hunkContext] lines of context. Two lines above the hunks
// name the files of the pair. The "---" line names the earlier file, and
// the "+++" line names the later one. A blank line separates the pairs.
// The path at the index of a source in paths names its file. A pair
// without changes prints nothing.
//
// When ctx ends, printDiffs stops and returns an error that wraps the
// error of ctx.
func printDiffs(ctx context.Context, w io.Writer, lineNumbers bool, paths []string, sources []*niceyaml.Source) error {
	out, p := newPrintOutput(w, lineNumbers)

	printed := false

	for i := 1; i < len(sources); i++ {
		before, after := escape.Line(paths[i-1]), escape.Line(paths[i])

		result, err := diff.Diff(ctx, sources[i-1].View(), sources[i].View())
		if err != nil {
			return fmt.Errorf("diff %s and %s: %w", before, after, err)
		}

		if !result.Stats().Changed() {
			continue
		}

		var sb strings.Builder

		if printed {
			sb.WriteString("\n")
		}

		fmt.Fprintf(&sb, "--- %s\n+++ %s\n", before, after)
		sb.WriteString(p.Print(result.Hunks(hunkContext)) + "\n")

		_, err = out.WriteString(sb.String())
		if err != nil {
			return fmt.Errorf("write the diff of %s and %s: %w", before, after, err)
		}

		printed = true
	}

	return nil
}

// pairJSON holds the fields of the line that [encodeDiffs] writes for a
// pair of files.
type pairJSON struct {
	// The type is an interface so that the build fails against a niceyaml
	// version whose [*diff.Result] does not encode itself. A field of type
	// *diff.Result compiles against that version and encodes every diff as
	// {}.
	Diff   json.Marshaler `json:"diff"`
	Before string         `json:"before"`
	After  string         `json:"after"`
}

// encodeDiffs writes the diff of each pair of adjacent sources to w as
// JSON Lines, one [pairJSON] object for each pair. A pair without changes
// gets a line too, so a script can tell it from a pair that the run did
// not reach. The path at the index of a source in paths names its file.
//
// A line holds that path without [escape.Line], so a script reads the name
// that the file has. The JSON encoding escapes a line feed in the path, so
// each object takes one line. It writes U+FFFD for a byte that is not
// valid UTF-8.
//
// The function writes each line when the diff of its pair is done. When
// ctx ends or a write fails, it stops and returns an error that wraps the
// cause. The lines that it wrote before remain in w.
func encodeDiffs(ctx context.Context, w io.Writer, paths []string, sources []*niceyaml.Source) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	for i := 1; i < len(sources); i++ {
		before, after := paths[i-1], paths[i]

		result, err := diff.Diff(ctx, sources[i-1].View(), sources[i].View())
		if err != nil {
			return fmt.Errorf("diff %s and %s: %w", escape.Line(before), escape.Line(after), err)
		}

		err = enc.Encode(pairJSON{Diff: result, Before: before, After: after})
		if err != nil {
			return fmt.Errorf("write the diff of %s and %s: %w", escape.Line(before), escape.Line(after), err)
		}
	}

	return nil
}
