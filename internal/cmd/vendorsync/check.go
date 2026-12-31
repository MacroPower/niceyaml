package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var (
	errCommit = errors.New("UPSTREAM_COMMIT does not name the commit that go.mod requires")
	errDiffer = errors.New("sync.sh does not reproduce the package")
	errSync   = errors.New("sync.sh stopped")
)

// check runs the sync.sh of pkg on a copy of the package and compares the
// copy with the package. It writes the differences to out as a diff from the
// package to what sync.sh writes, and returns [errDiffer] when it finds one.
func check(ctx context.Context, root, pkg string, up upstream, out io.Writer) error {
	// The sync.sh of yamlscan needs the history of go-yaml to move to
	// another commit, and the module cache does not hold it.
	commit, err := os.ReadFile(filepath.Join(root, pkg, "UPSTREAM_COMMIT"))
	if err != nil {
		return fmt.Errorf("read commit: %w", err)
	}

	if got := strings.TrimSpace(string(commit)); got != up.commit {
		return fmt.Errorf("%w: got %s, want %s: run sync.sh with a checkout of go-yaml at that commit",
			errCommit, got, up.commit)
	}

	tmp, err := copyPackage(root, pkg)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	_, err = runSync(ctx, filepath.Join(tmp, pkg), up)
	if err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, "diff", "-ruN", pkg, filepath.Join(tmp, pkg))
	cmd.Dir = root
	cmd.Stdout = out
	cmd.Stderr = out

	err = cmd.Run()

	// The status 1 of diff means that the inputs differ, and 2 that diff
	// did not compare them.
	var exit *exec.ExitError

	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return fmt.Errorf("%w: the added lines above are what sync.sh writes", errDiffer)
	}

	if err != nil {
		return fmt.Errorf("compare: %w", err)
	}

	_, err = fmt.Fprintf(out, "%s: sync.sh reproduces the package\n", pkg)
	if err != nil {
		return fmt.Errorf("write report: %w", err)
	}

	return nil
}

// copyPackage copies pkg from root to the same path below a new temporary
// directory, and returns that directory. The caller removes it.
func copyPackage(root, pkg string) (string, error) {
	tmp, err := os.MkdirTemp("", "vendorsync-")
	if err != nil {
		return "", fmt.Errorf("create temporary directory: %w", err)
	}

	err = os.CopyFS(filepath.Join(tmp, pkg), os.DirFS(filepath.Join(root, pkg)))
	if err != nil {
		os.RemoveAll(tmp)

		return "", fmt.Errorf("copy package: %w", err)
	}

	return tmp, nil
}

// runSync runs the sync.sh in dir with env added to its environment, and
// returns what the script prints. The error of a script that stops holds the
// output too.
func runSync(ctx context.Context, dir string, up upstream, env ...string) (string, error) {
	//nolint:gosec // The script is part of this repository.
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(dir, "sync.sh"), up.dir, up.commit)

	cmd.Env = append(os.Environ(), env...)

	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %w\n%s", errSync, err, output)
	}

	return string(output), nil
}
