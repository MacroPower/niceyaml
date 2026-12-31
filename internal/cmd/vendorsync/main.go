// Vendorsync checks the packages that hold a patched copy of go-yaml. Each
// of them has a sync.sh, which writes the copied files from go-yaml and from
// the diffs under patches.
//
// Usage, from the root of the repository:
//
//	vendorsync check [package]...
//	vendorsync renumber <package>...
//
// The check command runs sync.sh on a temporary copy of each named package,
// such as yamldecode, and prints how the result differs from the package.
// Without a name, it checks every package under internal that has a sync.sh.
//
// The renumber command corrects the line numbers and the line counts in the
// hunk headers of the diffs of a package, such as after a merge of two
// changes to one diff. It then checks the package.
//
// Both commands read go-yaml from the module cache, at the version that
// go.mod requires. Go downloads the version when the cache lacks it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
)

// The module that the packages hold copies of.
const upstreamModule = "github.com/goccy/go-yaml"

var (
	errUsage = errors.New("want the command check, or the command renumber and a package")

	errNoPackage = errors.New("no package with a sync.sh")
	errNoCommit  = errors.New("the module cache does not name the commit of the version")
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)

	err := run(ctx, ".", os.Args[1:], requiredUpstream, os.Stdout)

	stop()

	if err != nil {
		fmt.Fprintln(os.Stderr, "vendorsync:", err)
		os.Exit(1)
	}
}

// upstream is a directory that holds the files of go-yaml at one commit.
type upstream struct {
	dir    string
	commit string
}

// run executes the command that args names on the repository at root, and
// writes its report to out. It calls resolve to find go-yaml.
func run(
	ctx context.Context,
	root string,
	args []string,
	resolve func(ctx context.Context, root string) (upstream, error),
	out io.Writer,
) error {
	if len(args) == 0 {
		return errUsage
	}

	command, names := args[0], args[1:]

	switch {
	case command == "check":
	case command == "renumber" && len(names) > 0:
	default:
		return errUsage
	}

	pkgs, err := findPackages(root, names)
	if err != nil {
		return err
	}

	up, err := resolve(ctx, root)
	if err != nil {
		return fmt.Errorf("find %s: %w", upstreamModule, err)
	}

	var errs []error

	for _, pkg := range pkgs {
		if command == "renumber" {
			err = renumber(ctx, root, pkg, up, out)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", pkg, err))

				continue
			}
		}

		err = check(ctx, root, pkg, up, out)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", pkg, err))
		}
	}

	return errors.Join(errs...)
}

// findPackages returns the path below root of each named package, or of
// every package under internal that has a sync.sh when names is empty.
func findPackages(root string, names []string) ([]string, error) {
	if len(names) == 0 {
		names = []string{"*"}
	}

	var pkgs []string

	for _, name := range names {
		scripts, err := filepath.Glob(filepath.Join(root, "internal", name, "sync.sh"))
		if err != nil {
			return nil, fmt.Errorf("find sync.sh of %s: %w", name, err)
		}

		if len(scripts) == 0 {
			return nil, fmt.Errorf("%w: %s", errNoPackage, filepath.Join("internal", name))
		}

		for _, script := range scripts {
			pkgs = append(pkgs, filepath.Join("internal", filepath.Base(filepath.Dir(script))))
		}
	}

	return pkgs, nil
}

// requiredUpstream returns the directory in the module cache that holds the
// go-yaml version that the go.mod at root requires. It turns the workspace
// off, because another module of the workspace can raise the version.
func requiredUpstream(ctx context.Context, root string) (upstream, error) {
	cmd := exec.CommandContext(ctx, "go", "mod", "download", "-json", upstreamModule)
	cmd.Dir = root

	cmd.Env = append(os.Environ(), "GOWORK=off")
	cmd.Stderr = os.Stderr

	// Go reports a download that did not succeed in the Error field, and it
	// exits with a nonzero status too.
	stdout, runErr := cmd.Output()

	var module struct {
		Dir   string `json:"Dir"`
		Info  string `json:"Info"`
		Error string `json:"Error"`
	}

	err := json.Unmarshal(stdout, &module)

	switch {
	case module.Error != "":
		return upstream{}, fmt.Errorf("go mod download: %s", module.Error)
	case runErr != nil:
		return upstream{}, fmt.Errorf("go mod download: %w", runErr)
	case err != nil:
		return upstream{}, fmt.Errorf("read the output of go mod download: %w", err)
	}

	data, err := os.ReadFile(module.Info)
	if err != nil {
		return upstream{}, fmt.Errorf("read module info: %w", err)
	}

	var info struct {
		Origin struct {
			Hash string `json:"Hash"`
		} `json:"Origin"`
	}

	err = json.Unmarshal(data, &info)
	if err != nil {
		return upstream{}, fmt.Errorf("read module info %s: %w", module.Info, err)
	}

	if info.Origin.Hash == "" {
		return upstream{}, fmt.Errorf("%w: %s", errNoCommit, module.Info)
	}

	return upstream{dir: module.Dir, commit: info.Origin.Hash}, nil
}
