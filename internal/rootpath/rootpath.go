// Package rootpath resolves the links of a path below an [os.Root].
//
// A Root refuses an absolute link, and a link that leaves its directory,
// even when the link leads back in. [Resolve] follows such a link and
// returns the path of the file that the link leads to. That path does not
// hold a link, so the Root can open the file. A caller that opens the path
// through the Root cannot reach a file outside the directory, even when a
// link changes after the resolve.
package rootpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// ErrOutside indicates a path that ends outside the directory of the Root,
// or a path that follows more links than [Resolve] allows.
var ErrOutside = errors.New("link leads outside the directory")

// maxLinks is the largest number of links that [Resolve] follows for one
// path.
const maxLinks = 40

// Resolve returns the path below root of the file that name leads to, with
// every link resolved. The caller passes the absolute path of root as abs,
// also with every link resolved. When name leads to the directory of root
// itself, Resolve returns an empty path, which the Root refuses to open.
//
// Resolve returns [ErrOutside] when the file lies outside root, or when
// the path follows more links than Resolve allows. When an element of the
// path does not exist, inside or outside root, the error matches
// [fs.ErrNotExist].
//
// Resolve follows each element of the path as the system does, so a ".."
// after a link climbs from the directory that the link leads to. It reads
// each element inside root through root. A link can lead outside root and
// back in, so Resolve reads each element outside root by its absolute
// path. Resolve is back inside root when it reaches the directory of root.
func Resolve(root *os.Root, abs, name string) (string, error) {
	r := &resolve{root: root, abs: abs, parts: splitPath(name)}

	for len(r.parts) > 0 {
		part := r.parts[0]
		r.parts = r.parts[1:]

		switch part {
		case "", ".":
			continue
		case "..":
			err := r.up()
			if err != nil {
				return "", err
			}

			continue
		}

		err := r.step(part)
		if err != nil {
			return "", err
		}
	}

	if r.out != "" {
		return "", ErrOutside
	}

	return filepath.Join(r.done...), nil
}

// resolve is the state of one call of [Resolve].
type resolve struct {
	root *os.Root
	// The absolute path of root with every link resolved.
	abs string
	// The details of the directory of root, or nil until [resolve.reach]
	// first needs them.
	info fs.FileInfo
	// The absolute path that the resolve has reached outside root, with
	// every link resolved. It is empty when the resolve is inside root.
	out string
	// The elements of the path that the resolve has yet to follow.
	parts []string
	// The elements of the path below root that the resolve has reached,
	// with every link resolved. The slice is empty when the resolve is
	// outside root.
	done []string
	// The number of links that the resolve has followed.
	links int
}

// splitPath returns the elements of the path p. It returns an empty
// element for a separator at the start or the end of p, and between two
// separators in a row.
func splitPath(p string) []string {
	return strings.Split(filepath.ToSlash(p), "/")
}

// up follows a ".." element from the directory that the resolve has
// reached. The path of that directory does not hold a link, so the path
// without its last element is the path of the parent.
func (r *resolve) up() error {
	switch {
	case r.out != "":
		return r.reach(filepath.Dir(r.out), nil)
	case len(r.done) > 0:
		r.done = r.done[:len(r.done)-1]

		return nil

	default:
		return r.reach(filepath.Dir(r.abs), nil)
	}
}

// step follows the element part from the directory that the resolve has
// reached. When part is a link, step puts the elements of its target
// before the elements that the resolve has yet to follow. For an absolute
// target, it first moves the resolve to the root of the volume.
func (r *resolve) step(part string) error {
	dir := r.out
	if dir == "" {
		dir = filepath.Join(r.done...)
	}

	cur := filepath.Join(dir, part)

	info, err := r.lstat(cur)
	if err != nil {
		return err
	}

	if info.Mode()&fs.ModeSymlink == 0 {
		return r.enter(part, cur, info)
	}

	r.links++
	if r.links > maxLinks {
		return ErrOutside
	}

	link, err := r.readlink(cur)
	if err != nil {
		return err
	}

	if filepath.IsAbs(link) {
		vol := filepath.VolumeName(link)

		err := r.reach(vol+string(filepath.Separator), nil)
		if err != nil {
			return err
		}

		link = link[len(vol):]
	}

	r.parts = append(splitPath(link), r.parts...)

	return nil
}

// enter moves the resolve to cur, the path of the element part, which is
// not a link. The caller passes the details of cur as info.
//
// Only a directory can have more elements after it, so enter returns an
// error that matches [syscall.ENOTDIR] for a file that another element
// follows. The system refuses such a path too. Unlike the system, enter
// accepts a file that only empty elements and "." elements follow, such as
// "a.yaml/".
func (r *resolve) enter(part, cur string, info fs.FileInfo) error {
	if !info.IsDir() && slices.ContainsFunc(r.parts, func(p string) bool { return p != "" && p != "." }) {
		return &fs.PathError{Op: "lstat", Path: cur, Err: syscall.ENOTDIR}
	}

	if r.out == "" {
		r.done = append(r.done, part)

		return nil
	}

	return r.reach(cur, info)
}

// reach moves the resolve to dir, an absolute path with every link
// resolved. The caller passes the details of dir as info, or nil to have
// reach read them. When dir names the directory of root, the resolve is
// inside root again. Even the root of a volume can be the directory of
// root.
func (r *resolve) reach(dir string, info fs.FileInfo) error {
	if info == nil {
		var err error

		info, err = os.Stat(dir)
		if err != nil {
			return err //nolint:wrapcheck // The caller names the problem.
		}
	}

	if info.IsDir() {
		if r.info == nil {
			var err error

			r.info, err = r.root.Stat(".")
			if err != nil {
				return err //nolint:wrapcheck // The caller names the problem.
			}
		}

		if os.SameFile(info, r.info) {
			r.out, r.done = "", nil

			return nil
		}
	}

	r.out, r.done = dir, nil

	return nil
}

// lstat returns the details of the file or the link at cur. The path cur
// is relative to root when the resolve is inside root, and absolute when
// the resolve is outside it.
func (r *resolve) lstat(cur string) (fs.FileInfo, error) {
	if r.out == "" {
		return r.root.Lstat(cur) //nolint:wrapcheck // The caller names the problem.
	}

	return os.Lstat(cur) //nolint:wrapcheck // The caller names the problem.
}

// readlink returns the target of the link at cur. The path cur is relative
// to root when the resolve is inside root, and absolute when the resolve
// is outside it.
func (r *resolve) readlink(cur string) (string, error) {
	if r.out == "" {
		return r.root.Readlink(cur) //nolint:wrapcheck // The caller names the problem.
	}

	return os.Readlink(cur) //nolint:wrapcheck // The caller names the problem.
}
