// Package input finds the YAML files that a program reads and builds a
// [niceyaml.Source] for each. The files come from disk, an [io/fs.FS],
// standard input, an [io.Reader], or Sources that the program built. The
// package does not know what the documents mean, so a linter, a schema
// check, or an editor reads a tree of files with it.
// [go.jacobcolvin.com/niceyaml/manifest.Registry] reads the manifests of
// the same inputs.
//
// # Inputs
//
// An [Input] names where the files come from, and [Input.Files] reads
// them:
//
//	files, err := input.Path(dir, input.WithRecursive(true)).Files(ctx)
//	if err != nil {
//		return err // A bad pattern, a missing dir, or the end of ctx.
//	}
//
//	var errs []error
//
//	for _, f := range files {
//		if f.Err != nil {
//			errs = append(errs, f.Err)
//
//			continue
//		}
//
//		errs = append(errs, f.Source.ValidateDocuments(ctx, v))
//	}
//
//	return errors.Join(errs...)
//
// These functions build an Input:
//
//   - [Path] reads a file or a directory, so a --config flag takes either.
//   - [FS] reads a file or a directory of an [io/fs.FS].
//   - [Stdin] reads standard input.
//   - [Reader] reads an [io.Reader].
//   - [Sources] reads Sources that the program built.
//   - [Join] reads several inputs in order.
//
// Path reads only the file system, so a CLI whose --config flag takes "-"
// for standard input picks Stdin itself. The first read of a Stdin or
// Reader input reads its text, and every later one reuses that text. One
// Input thus serves
// [go.jacobcolvin.com/niceyaml/manifest.Registry.PlanMigration] and the
// load after it.
//
// Each [File] holds the Source of one file, or the problem that kept the
// read from taking the file in, so the problem of one file does not hide
// the others. Files returns an error for a pattern that a directory input
// rejects and for an input path that the system cannot look up. It also
// returns an error when ctx ends before or during the read.
//
// # Selection
//
// A directory input reads the files that match "*.yaml" or "*.yml", and
// skips each entry whose name starts with ".". [WithRecursive],
// [WithInclude], and [WithExclude] change the selection. [WithHidden]
// keeps the entries whose names start with ".", such as ".github", so the
// patterns select among them too.
//
// A read takes the inputs in order, and the files of a directory sorted by
// path. It takes each file on disk once, however many [Path] inputs and
// paths reach the file. It takes each path of one file system once, however
// many [FS] inputs reach the path. Two inputs share a file system when ==
// finds their [io/fs.FS] values equal or when both hold the same map. A
// read takes a file twice when a Path input and an FS input both reach the
// file. It takes each Source, and the text of each Stdin or Reader input,
// once.
//
// The Links section describes the links of an FS input that also make a
// read take a file twice.
//
// # Links
//
// A walk skips each symbolic link whose own path the patterns do not
// select. It reads the file that a selected link names only when the link
// leads inside the input directory to a file whose path an include pattern
// also matches. The walk does not check that path against the exclude
// patterns. [WithOutsideLinks] also lets a link lead outside. Any other
// selected link to a regular file fails with an error that matches
// [ErrOutsideLink].
//
// The walk of an [FS] input applies that rule to each link that the file
// system reports through [fs.ReadLinkFS], as [FS] describes. The walk
// cannot check the target of a link that leaves the file system. So that
// link fails with an error that matches ErrOutsideLink even when it leads
// to a directory, with or without WithOutsideLinks.
//
// A directory listing can name a link that the file system does not
// report. The walk follows that link only under WithOutsideLinks. It then
// reads what Open returns for the link. So it reads a file twice when it
// reaches the file through that link and at its own path.
//
// A listing can also describe a link as a regular file or as a directory.
// The walk then reads the entry as that file, and a recursive walk enters
// the entry as that directory. With or without WithOutsideLinks, the walk
// reads a file once for each path that reaches it through one of those
// entries. So it reads a file twice when it reaches the file through one
// entry and at its own path.
//
// The walk of a [Path] input lists each directory and opens each file
// inside it through an [os.Root] of the input directory. Without
// WithOutsideLinks, the walk thus refuses a link that leads outside even
// when another process changes the directory during the read. The refusal
// covers symbolic links only, so the walk reads a file that a hard link
// names. An [FS] input that reads "." of the FS of an [os.Root] opened on
// the directory keeps the same refusal.
//
// # Sources
//
// Each Source that a read builds takes the options of [WithSourceOptions],
// such as the limits of [niceyaml.WithByteLimit],
// [niceyaml.WithDocumentByteLimit], [niceyaml.WithDepthLimit], and
// [niceyaml.WithAliasLimit]. A file longer than the byte limit gets a
// [File] with an error that matches [niceyaml.ErrLimit].
//
// A Path or FS input names each Source by the path of its file. A Path
// input also gives the Source the absolute path of the file, as
// [niceyaml.WithFilePath] does. Both paths name the file that the read
// opened. When a ".." in the path of a Path input follows a symbolic link,
// it steps up from the directory that the link leads to, as the OS steps.
// The read cleans every other path as [path/filepath.Clean] does, and it
// leaves the links in that path unresolved.
//
// An FS input gives the Source the file system, as [niceyaml.WithFS] does,
// and the path of the file in it. A validator that picks a schema by file
// path thus finds the file.
package input
