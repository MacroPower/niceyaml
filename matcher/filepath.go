package matcher

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/filepaths"
)

var (
	// ErrInvalidPattern reports a glob pattern that [FilePath] cannot use.
	// The pattern is one of these:
	//
	//   - An empty pattern, or one whose braces expand only to empty
	//     patterns.
	//   - A pattern whose syntax does not parse.
	//   - A pattern whose braces expand to more patterns, or take more
	//     work to expand, than the limits of brace expansion allow.
	//   - A pattern that keeps a ".." after a glob element such as "*",
	//     which cannot match any cleaned path.
	ErrInvalidPattern = filepaths.ErrInvalidPattern

	// ErrUnresolvedBase reports a [FilePath] matcher whose base directory
	// does not resolve to an absolute path, so the matcher cannot decide.
	// In a process without a working directory, a relative base does not
	// resolve to an absolute path. Pass [WithBaseDir] an absolute path to
	// avoid it.
	ErrUnresolvedBase = errors.New("file path pattern base directory does not resolve")
)

// FilePathOption configures [FilePath].
//
// Available options:
//   - [WithBaseDir]
type FilePathOption func(*filePathConfig)

// filePathConfig holds the settings that [FilePathOption] functions
// configure.
type filePathConfig struct {
	baseDir string
}

// WithBaseDir is a [FilePathOption] that sets the base directory of a
// [FilePath] matcher, which its relative patterns apply under. Without
// this option, the base is the working directory.
//
// Pass the root of a project, or the directory of the configuration file
// that lists the patterns, so the patterns apply wherever the program
// runs:
//
//	m, err := matcher.FilePath("configs/*.yaml", matcher.WithBaseDir(projectRoot))
//
// A relative dir resolves against the working directory when [FilePath]
// runs. A ".." in dir steps up from the directory that a symbolic link
// before it leads to, as [niceyaml.NewSourceFromFile] describes for the
// file path that it sets. When a caller passes WithBaseDir more than once,
// the last one wins.
//
// WithBaseDir panics if dir is empty.
func WithBaseDir(dir string) FilePathOption {
	if dir == "" {
		panic("matcher.WithBaseDir: dir is empty")
	}

	return func(c *filePathConfig) {
		c.baseDir = dir
	}
}

// filePathMatcher matches documents by file path glob pattern.
type filePathMatcher struct {
	// The baseErr field holds the error from the resolution of the base
	// directory to an absolute path. Match reports it only when it needs
	// the directory.
	baseErr error
	// The baseDir field holds the base directory as an absolute path.
	baseDir string
	// The raw field holds the pattern as the caller wrote it, with its
	// braces, for the description.
	raw     string
	pattern filepaths.Pattern
}

// FilePath creates a new [Matcher] that matches documents based on a file
// path glob pattern.
//
// Match tests the file path of the document, which is
// [niceyaml.Node.FilePath], against the pattern using doublestar glob
// syntax. A document without a file path does not match any pattern.
// FilePath returns [ErrInvalidPattern] for the patterns that it lists,
// such as one that does not parse or one that cannot match any path. Use
// [MustFilePath] for patterns that you know are valid at compile time.
//
//	// Matches any YAML file at any depth under the base directory.
//	m, err := matcher.FilePath("**/*.yaml")
//
//	// Matches any YAML file in a k8s directory under the base directory.
//	m, err := matcher.FilePath("**/k8s/*.yaml")
//
//	// Matches YAML files only in the base directory.
//	m, err := matcher.FilePath("*.yaml")
//
//	// Matches any YAML file in a k8s directory, in any location.
//	m, err := matcher.FilePath("/**/k8s/*.yaml")
//
// A relative pattern matches an absolute file path, such as one that
// [niceyaml.NewSourceFromFile] sets, only under a base directory. Under
// the base "/repo", "configs/*.yaml" matches "/repo/configs/app.yaml".
// There "**/k8s/*.yaml" matches "/repo/deploy/k8s/app.yaml" and does not
// match "/other/k8s/app.yaml". Wildcards never match a "..", so a relative
// pattern reaches a file outside the base only through the ".." elements
// that it writes, as in "../shared/*.yaml".
//
// The base directory is the working directory at the time FilePath runs. A
// later change of directory does not move it. [WithBaseDir] names another
// base. Match returns [ErrUnresolvedBase] when it needs a base that does
// not resolve to an absolute path.
//
// A rooted pattern opens with "/" and matches an absolute file path as
// written, whatever the base directory is. Write a pattern for any
// location rooted, such as "/**/k8s/*.yaml". On Windows, an absolute file
// path opens with a volume name, so a rooted pattern there opens with one
// too, as in "C:/**/k8s/*.yaml".
//
// A relative file path matches as written. Documents that
// [niceyaml.NewSourceFromFS] reads carry the relative path of their file,
// and [niceyaml.WithFilePath] can set one. So "configs/*.yaml" matches a
// document that NewSourceFromFS read from "configs/app.yaml".
//
// Match compares paths as text and does not follow symbolic links. When a
// ".." in the path of a file follows a symbolic link, NewSourceFromFile
// sets a file path with that link resolved. To match such a file, pass
// [WithBaseDir] a base with its links resolved.
//
// The Matcher describes itself through [Describer] as `file path matches
// "configs/*.yaml"`.
func FilePath(pattern string, opts ...FilePathOption) (Matcher, error) {
	p, err := filepaths.NewPattern(pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: %q", err, pattern)
	}

	cfg := filePathConfig{baseDir: "."}
	for _, opt := range opts {
		opt(&cfg)
	}

	m := &filePathMatcher{pattern: p, raw: pattern}

	// The schema.File function also resolves a relative path when it runs.
	// So a pattern and the schema that schema.When pairs with it resolve
	// against one directory.
	m.baseDir, m.baseErr = filepaths.Abs(cfg.baseDir)

	return m, nil
}

// MustFilePath is like [FilePath] but panics on a pattern that [FilePath]
// reports as [ErrInvalidPattern].
//
// Use it for patterns that you know are valid at compile time:
//
//	matcher.MustFilePath("**/k8s/*.yaml")
//
// Package-level variables initialize before main runs. A MustFilePath call
// in one takes the directory that the program started in as its base,
// unless [WithBaseDir] names another.
func MustFilePath(pattern string, opts ...FilePathOption) Matcher {
	m, err := FilePath(pattern, opts...)
	if err != nil {
		panic("matcher.MustFilePath: " + err.Error())
	}

	return m
}

// Describe implements [Describer].
func (m *filePathMatcher) Describe() string {
	return fmt.Sprintf("file path matches %q", m.raw)
}

// Match implements [Matcher].
func (m *filePathMatcher) Match(_ context.Context, doc *niceyaml.Node) (bool, error) {
	path := doc.FilePath()

	// Match does not know the directory that a relative path leads from,
	// so that path matches as written.
	if !filepath.IsAbs(path) {
		return m.pattern.Match(path), nil
	}

	// A rooted pattern names its own directory, so it does not need the
	// base.
	if m.pattern.MatchRooted(path) {
		return true, nil
	}

	if !m.pattern.Relative() {
		return false, nil
	}

	if m.baseErr != nil {
		return false, fmt.Errorf("%w: %w", ErrUnresolvedBase, m.baseErr)
	}

	// Rel fails for a path with no route from the base, such as one on
	// another Windows volume, and no relative pattern matches that path.
	rel, err := filepath.Rel(m.baseDir, path)
	if err != nil {
		return false, nil //nolint:nilerr // A path outside the base is a plain no.
	}

	return m.pattern.MatchRelative(rel), nil
}
