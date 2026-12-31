package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	errNoDiffs = errors.New("the package has no diffs under patches")
	errNotHunk = errors.New("the line is not a part of a hunk")
	errOutput  = errors.New("the output of patch does not match the hunks of the diffs")

	// A hunk header, such as "@@ -1,6 +1,7 @@ package format". The groups
	// hold the first old line, the first new line, and the text after the
	// numbers.
	hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)$`)

	// The line that patch --verbose prints for each hunk that applies. The
	// groups hold the number of the hunk in its file and the line of the
	// patched file where the hunk starts.
	hunkApplied = regexp.MustCompile(`(?m)^Hunk #(\d+) succeeded at (\d+)`)
)

// diffFile is a diff under patches.
type diffFile struct {
	name  string
	text  string
	lines []string
	hunks []hunk
}

// hunk locates one hunk of a [diffFile].
type hunk struct {
	// The text of the header after the line numbers.
	section string
	// The index of the header in the lines of the diff.
	header int
	// The position of the hunk among the hunks of its file, from 1.
	number int
	// The 1-based lines of the old and the new file where the hunk starts.
	oldStart, newStart int
	// The number of old and new lines in the body, whatever the header says.
	oldCount, newCount int
}

// renumber corrects the line numbers and the line counts in the hunk
// headers of the diffs of pkg. It names each diff that it changes in out.
// When one diff does not apply, it leaves every diff unchanged.
func renumber(ctx context.Context, root, pkg string, up upstream, out io.Writer) error {
	diffs, err := readDiffs(ctx, filepath.Join(root, pkg, "patches"))
	if err != nil {
		return err
	}

	tmp, err := copyPackage(root, pkg)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	// Patch refuses a hunk with a wrong line count, but it finds a hunk
	// with a wrong line number by its context. So the copy gets the right
	// counts, and patch then reports the right numbers.
	err = writeDiffs(filepath.Join(tmp, pkg, "patches"), diffs, io.Discard)
	if err != nil {
		return err
	}

	output, err := runSync(ctx, filepath.Join(tmp, pkg), up, "PATCH_OUTPUT=--verbose")
	if err != nil {
		return err
	}

	err = setStarts(diffs, output)
	if err != nil {
		return err
	}

	return writeDiffs(filepath.Join(root, pkg, "patches"), diffs, out)
}

// readDiffs reads the diffs in dir in the order that sync.sh applies them.
func readDiffs(ctx context.Context, dir string) ([]*diffFile, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.diff"))
	if err != nil {
		return nil, fmt.Errorf("find diffs: %w", err)
	}

	if len(paths) == 0 {
		return nil, errNoDiffs
	}

	// Sync.sh orders the diffs with the same command.
	cmd := exec.CommandContext(ctx, "sort", "-V")
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\n") + "\n")

	sorted, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("sort diffs: %w", err)
	}

	diffs := make([]*diffFile, 0, len(paths))

	for path := range strings.Lines(string(sorted)) {
		path = strings.TrimSuffix(path, "\n")

		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read diff: %w", err)
		}

		d := &diffFile{name: filepath.Base(path), text: string(data)}

		err = d.parse()
		if err != nil {
			return nil, err
		}

		diffs = append(diffs, d)
	}

	return diffs, nil
}

// parse finds the hunks of the diff. A merge can leave a wrong count in a
// header, so parse finds the end of a hunk by the marks at the start of the
// lines. A line without a mark, such as a conflict marker, is an
// error.
func (d *diffFile) parse() error {
	d.lines = strings.Split(d.text, "\n")

	number := 0

	for i := 0; i < len(d.lines); i++ {
		line := d.lines[i]

		if d.startsFile(i) {
			number = 0
			i++

			continue
		}

		if match := hunkHeader.FindStringSubmatch(line); match != nil {
			number++

			h := hunk{section: match[3], header: i, number: number}

			var oldErr, newErr error

			h.oldStart, oldErr = strconv.Atoi(match[1])
			h.newStart, newErr = strconv.Atoi(match[2])

			err := errors.Join(oldErr, newErr)
			if err != nil {
				return fmt.Errorf("%s:%d: %w", d.name, i+1, err)
			}

			d.hunks = append(d.hunks, h)

			continue
		}

		// The final newline leaves an empty last element.
		if line == "" && i == len(d.lines)-1 {
			break
		}

		if number == 0 || line == "" {
			return fmt.Errorf("%s:%d: %w: %q", d.name, i+1, errNotHunk, line)
		}

		h := &d.hunks[len(d.hunks)-1]

		switch line[0] {
		case ' ':
			h.oldCount++
			h.newCount++

		case '-':
			h.oldCount++
		case '+':
			h.newCount++
		case '\\': // "\ No newline at end of file" is not a line of the file.
		default:
			return fmt.Errorf("%s:%d: %w: %q", d.name, i+1, errNotHunk, line)
		}
	}

	return nil
}

// startsFile reports whether the two lines at i name the file that the next
// hunks change.
func (d *diffFile) startsFile(i int) bool {
	return strings.HasPrefix(d.lines[i], "--- ") &&
		i+1 < len(d.lines) && strings.HasPrefix(d.lines[i+1], "+++ ")
}

// setStarts sets the start lines of each hunk from the output of patch
// --verbose for the diffs.
func setStarts(diffs []*diffFile, output string) error {
	applied := hunkApplied.FindAllStringSubmatch(output, -1)

	for _, d := range diffs {
		// The number of lines that the hunks before this one add to the file.
		added := 0

		for i := range d.hunks {
			h := &d.hunks[i]
			if h.number == 1 {
				added = 0
			}

			if len(applied) == 0 || applied[0][1] != strconv.Itoa(h.number) {
				return fmt.Errorf("%w: %s:%d", errOutput, d.name, h.header+1)
			}

			start, err := strconv.Atoi(applied[0][2])
			if err != nil {
				return fmt.Errorf("%w: %w", errOutput, err)
			}

			applied = applied[1:]
			h.newStart = start
			h.oldStart = start - added
			added += h.newCount - h.oldCount

			// A side without lines names the line before the hunk.
			if h.newCount == 0 {
				h.newStart--
			}

			if h.oldCount == 0 {
				h.oldStart--
			}
		}
	}

	if len(applied) > 0 {
		return fmt.Errorf("%w: patch applied %d more", errOutput, len(applied))
	}

	return nil
}

// writeDiffs writes each diff whose headers changed to dir, and names it in
// out.
func writeDiffs(dir string, diffs []*diffFile, out io.Writer) error {
	for _, d := range diffs {
		lines := slices.Clone(d.lines)
		for _, h := range d.hunks {
			lines[h.header] = h.String()
		}

		text := strings.Join(lines, "\n")
		if text == d.text {
			continue
		}

		// The file exists, so WriteFile keeps its mode.
		err := os.WriteFile(filepath.Join(dir, d.name), []byte(text), 0o600)
		if err != nil {
			return fmt.Errorf("write diff: %w", err)
		}

		_, err = fmt.Fprintf(out, "renumbered %s\n", d.name)
		if err != nil {
			return fmt.Errorf("write report: %w", err)
		}
	}

	return nil
}

// String returns the header of the hunk.
func (h hunk) String() string {
	return fmt.Sprintf("@@ -%s +%s @@%s",
		lineRange(h.oldStart, h.oldCount), lineRange(h.newStart, h.newCount), h.section)
}

// lineRange formats one side of a hunk header. A count of 1 is implicit.
func lineRange(start, count int) string {
	if count == 1 {
		return strconv.Itoa(start)
	}

	return fmt.Sprintf("%d,%d", start, count)
}
