package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"charm.land/lipgloss/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

var (
	//go:embed menus/*.yaml
	menus embed.FS

	// In the message of a workflow command, a percent sign starts an escape
	// sequence, and a carriage return or a line feed ends the command. In
	// the value of a property, a comma also ends the value, and a colon can
	// end the properties. The replacers write each of these characters as
	// an escape sequence.
	messageEscaper  = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	propertyEscaper = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")
)

func main() {
	ctx := context.Background()
	p := printer.New()

	names, err := fs.Glob(menus, "menus/*.yaml")
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("\nCheck each file:")

	// The program reports every problem at the end, so it keeps the error
	// of each file after it drops the source of the file.
	var kept []error

	for _, path := range names {
		source, err := niceyaml.NewSourceFromFS(menus, path)
		if err != nil {
			lipgloss.Println(p.PrintError(err))

			return
		}

		// Each file gets a collector of its own. Report returns every
		// warning that the collector holds, so a shared collector adds the
		// warnings of earlier files to the report of this file. A collector
		// also keeps the source of each of its warnings alive until the
		// program drops the collector.
		warnings := niceyaml.NewWarnings()
		err = source.ValidateDocuments(warnings.Context(ctx), niceyaml.ValidatorFunc(checkMenu))

		// ValidateDocuments returns the errors of the check and hands its
		// warnings to the collector. An error fails the file and a warning
		// does not, so err alone decides whether the file failed.
		//
		// Report returns one error that lists the problems of err and the
		// warnings together. For a file that passed, it returns the
		// warnings alone. The program thus calls Report even when err is
		// nil.
		failed := err != nil

		err = warnings.Report(err)
		if err != nil {
			// A bound error keeps its source alive, with every line and
			// token of it. Detach returns a copy of the error that holds
			// the lines that the excerpts show instead of the source. The
			// garbage collector can then free the source of this file.
			err = niceyaml.Detach(err, niceyaml.WithContextLines(1))
			kept = append(kept, err)
		}

		switch {
		case failed:
			fmt.Printf("%s: failed\n", path)
		case err != nil:
			fmt.Printf("%s: passed with warnings\n", path)
		default:
			fmt.Printf("%s: valid\n", path)
		}
	}

	all := errors.Join(kept...)

	fmt.Println("\nPrint every problem at the end:")

	// A detached error renders as it did with its source, with an excerpt
	// for each file under the name of the file. The call asks for 5 context
	// lines, but Detach kept 1 on either side of each problem, so each
	// excerpt shows 1 context line on either side.
	lipgloss.Println(p.PrintError(all, niceyaml.WithContextLines(5)))

	fmt.Println("\nWrite GitHub workflow commands:")

	// A step of a workflow writes each command to its output in this form:
	//
	//	::{level} file={name},line={line},col={col},title={title}::{message}
	//
	// GitHub turns each command into an annotation on the line of the file
	// that the line property names. The level is error, warning, or notice.
	// The Warning field of a problem tells a warning from an error.
	//
	// The message of a problem leaves out the text that a wrapper such as
	// fmt.Errorf added around it, and Context returns that text. The
	// message thus reads the same whichever part of the check reports the
	// problem, and the title of the command names that part. The command of
	// a problem without a wrapper does not have a title.
	//
	// Each child of a problem points at a related place, and the loop
	// writes it as a notice. The title of the notice holds the message of
	// the problem, so a reviewer who reads only the notice knows which
	// problem it explains.
	for problem := range niceyaml.Problems(all) {
		level := "error"
		if problem.Warning {
			level = "warning"
		}

		fmt.Println(workflowCommand(level, problem, problem.Context()))

		for _, detail := range problem.Children {
			fmt.Println(workflowCommand("notice", detail, problem.Message()))
		}
	}

	fmt.Println("\nWrite JSON lines:")

	// Each problem encodes as one object with fields such as its message,
	// its context, the name of its file, its document, its path, and its
	// range. The "document" field holds the index of the document in the
	// file and the lines that the document covers. The index, the lines,
	// and the columns count from 0. The object of a problem whose location
	// did not resolve leaves out the range, but its document still says
	// where to look. The "children" field holds the details of a problem.
	enc := json.NewEncoder(os.Stdout)

	for problem := range niceyaml.Problems(all) {
		err := enc.Encode(problem)
		if err != nil {
			lipgloss.Println(p.PrintError(err))

			return
		}
	}

	fmt.Println("\nWrite a Markdown summary:")

	// An ErrorReport holds the parts that PrintError draws, so a renderer
	// of another format can draw the same tree and the same excerpts. A
	// step of a workflow writes such a summary to the file that the
	// GITHUB_STEP_SUMMARY environment variable names.
	rep := niceyaml.NewErrorReport(all)
	markdownTree(rep.Tree, 0)

	for _, excerpt := range rep.Excerpts {
		// String does not end the excerpt with a line feed, so the format
		// string puts one before the closing fence.
		fmt.Printf("\n%s\n\n```text\n%s\n```\n", escape.Control(excerpt.Name), excerpt.View.String())
	}
}

// workflowCommand formats node as a GitHub Actions workflow command of the
// given level. The command has a title only when title is not empty.
func workflowCommand(level string, node niceyaml.ErrorTree, title string) string {
	var props []string

	// A node that is not bound to a source does not have a name or a
	// position. The command then leaves out the file and the line, and
	// GitHub uses the default of each, which is .github for the file and 1
	// for the line.
	if name := node.Name(); name != "" {
		props = append(props, "file="+propertyEscaper.Replace(name))
	}

	// A position counts from 0, and a workflow command counts from 1. A
	// node whose location did not resolve does not have a position. A
	// problem bound to a whole document, such as a document that no schema
	// matches, does not have one either. The command then gives the first
	// line of the document that the node is bound to, and no column.
	if pos, ok := node.Position(); ok {
		props = append(props, fmt.Sprintf("line=%d", pos.Line+1), fmt.Sprintf("col=%d", pos.Col+1))
	} else if span, ok := node.DocumentSpan(); ok {
		props = append(props, fmt.Sprintf("line=%d", span.Start+1))
	}

	if title != "" {
		props = append(props, "title="+propertyEscaper.Replace(title))
	}

	command := "::" + level
	if len(props) > 0 {
		command += " " + strings.Join(props, ",")
	}

	return command + "::" + messageEscaper.Replace(node.Message())
}

// markdownTree prints the tree of node as a nested Markdown list, with the
// item of node at depth. A node without a label, such as a join, does not
// add an item, and its children take its place.
func markdownTree(node niceyaml.ErrorTree, depth int) {
	if label := node.Label(); label != "" {
		// A label holds the message as the check wrote it and the name of
		// the source as the program gave it. Each might hold a control
		// character, so Control replaces those characters.
		fmt.Printf("%s- %s\n", strings.Repeat("  ", depth), escape.Control(label))

		depth++
	}

	for _, child := range node.Children {
		markdownTree(child, depth)
	}
}

// checkMenu returns an error for each item that the menu already lists. It
// warns about each item that sets its price under the old "pris" key.
func checkMenu(ctx context.Context, n *niceyaml.Node) error {
	items, err := n.Nodes(paths.Current().Child("menu").IndexAll())
	if err != nil {
		return fmt.Errorf("select items: %w", err)
	}

	var errs []error

	first := map[string]paths.Path{}

	for _, item := range items {
		itemPath := item.Path().Child("item")

		name, err := item.DecodeAt[string](ctx, paths.Current().Child("item"))
		if err != nil {
			return fmt.Errorf("decode item: %w", err)
		}

		if seen, ok := first[name]; ok {
			errs = append(errs, niceyaml.NewError("item is listed twice", niceyaml.AtPath(itemPath),
				niceyaml.WithDetails(niceyaml.NewError("first listed here", niceyaml.AtPath(seen)))))
		} else {
			first[name] = itemPath
		}

		// Nodes returns an empty slice for an item without the old key, so
		// the loop warns only where "pris" appears. The path that Key
		// returns selects the key of the entry rather than its value. A
		// warning without a location binds at the Node that reports it, so
		// the excerpt marks the key that the message names. Warn hands the
		// warning to the collector of ctx, and the warning does not fail
		// the check.
		legacy, err := item.Nodes(paths.Current().Child("pris").Key())
		if err != nil {
			return fmt.Errorf("select old price key: %w", err)
		}

		for _, key := range legacy {
			key.Warn(ctx, niceyaml.NewWarning(`"pris" is the old name of "price"`))
		}
	}

	return errors.Join(errs...)
}
