package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"charm.land/lipgloss/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/schema"
)

var (
	// The tenant directory holds one upload, and the private directory
	// beside it holds a schema that only the server reads.
	//
	//go:embed server
	server embed.FS

	//go:embed menu.schema.json
	menuJSON []byte

	// The schema of the program checks each document that does not name a
	// schema of its own.
	menuSchema = schema.MustCompile(menuJSON)
)

func main() {
	// Ctrl-C and a closed pipe each cancel ctx instead of ending the
	// process. The head command, for example, closes the pipe when it has
	// read enough. In both cases the program runs to the end of main, and
	// the deferred cleanup removes the temporary directory.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGPIPE)
	defer stop()

	p := printer.New()

	// An Access confines the reads from disk. A source from WithFS reads
	// the schema files that it names through its own file system, and the
	// Access does not apply to those reads. A server that keeps each
	// upload in a file system of its own, such as a zip.Reader, confines
	// the upload through that file system instead. This example confines
	// the disk, so it copies the files of a server into a temporary
	// directory. They are the upload of a tenant and a private schema
	// beside it.
	dir, err := os.MkdirTemp("", "cafe-")
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}
	defer os.RemoveAll(dir)

	err = os.CopyFS(dir, server)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	tenantDir := filepath.Join(dir, "server", "tenant")

	// The registry reads through the Root, so the program keeps the Root
	// open while it uses the registry.
	root, err := os.OpenRoot(tenantDir)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}
	defer root.Close() //nolint:errcheck // Nothing writes through the Root.

	// The Access allows the files in the tenant directory and the URLs
	// that start with one prefix. The registry that holds it checks every
	// load: the schema that a directive names, each $ref, and each
	// redirect.
	access, err := schema.NewAccess(
		schema.AllowRoot(root),
		schema.AllowURLPrefixes("https://schemas.example.com/"),
	)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// The confined registry resolves only the schemas that directives
	// name. Its limits bound the number of schemas that it keeps and the
	// bytes of each schema document that it reads.
	confined := schema.NewRegistry(
		schema.WithAccess(access),
		schema.WithCacheLimit(1024),
		schema.WithLoadLimit(1<<20),
		schema.WithResolvers(schema.Directive()),
	)

	// The registry of the program asks the confined registry first. That
	// registry declines a document without a directive, so the schema of
	// the program checks it. When the Access refuses the schema that a
	// directive names, the lookup ends with a load error. The schema of
	// the program then does not run.
	//
	// The schema that a directive names replaces the schema of the
	// program, so the author of each upload can name a looser schema.
	reg := schema.NewRegistry(schema.WithResolvers(confined, menuSchema))

	// NewSourceFromFile gives each document an absolute file path. The
	// registry resolves the relative path in a directive against the
	// directory of that file, and the Access checks the result. The name
	// from WithName keeps the temporary directory out of the output.
	source, err := niceyaml.NewSourceFromFile(filepath.Join(tenantDir, "menu.yaml"),
		niceyaml.WithName("menu.yaml"))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	docs := source.Documents()

	fmt.Println("\nValidate each document of the upload:")

	// The first document names the schema of the tenant, which allows a
	// fractional price and a vegan key. The second has no directive, so
	// the schema of the program checks it. The third names a schema
	// outside the tenant directory, and the fourth names a URL outside the
	// prefix of the Access.
	for _, doc := range docs {
		fmt.Printf("\nDocument %d:\n", doc.DocumentIndex()+1)
		report(p, doc, doc.Validate(ctx, reg))
	}

	fmt.Println("\nValidate the third document in an unrestricted registry:")

	// Under the Access from Unrestricted, a registry reads any file that a
	// directive names. The violation then tells the author the limit that
	// the private schema sets.
	unrestricted := schema.NewRegistry(
		schema.WithAccess(schema.Unrestricted()),
		schema.WithResolvers(schema.Directive()),
	)
	report(p, docs[2], docs[2].Validate(ctx, unrestricted))

	fmt.Println("\nValidate the third document in a registry without an Access:")

	// A registry built without WithAccess does not load the schema that a
	// document names. It refuses the schema before it reads anything. The
	// error matches ErrAccessNotSet, so the server knows that its own
	// registry lacks the option.
	unset := schema.NewRegistry(schema.WithResolvers(schema.Directive()))
	report(p, docs[2], docs[2].Validate(ctx, unset))
}

// report prints the result of a validation the way a server answers the
// author of an upload.
func report(p *printer.Printer, doc *niceyaml.Node, err error) {
	directive := schema.ParseDocumentDirective(doc.Tokens())
	loadFailed := errors.Is(err, schema.ErrLoad) || errors.Is(err, schema.ErrCompile)

	switch {
	case err == nil:
		fmt.Printf("%s: document %d: valid\n", doc.Source().Name(), doc.DocumentIndex()+1)

	// The examples/decoding/limits program shows why the switch asks IsInvalid
	// before it tests for ErrLoad and ErrCompile.
	case niceyaml.IsInvalid(err):
		lipgloss.Println(p.PrintError(err))

	// The registry returns a LoadError, which matches ErrLoad or
	// ErrCompile, for a schema that did not load or compile. The schema of
	// the program compiles at startup, so only a directive names a schema
	// that the registry loads. For a file, the text of the error names the
	// path that the registry tried on the server. The answer therefore
	// comes from the sentinels that the error matches, and it binds at the
	// directive, as the error of the registry does.
	case loadFailed && directive != nil:
		answer := doc.Bind(niceyaml.NewError(
			fmt.Sprintf("schema %q: %s", directive.Schema, reason(err)),
			niceyaml.AtPosition(directive.Position),
		))
		lipgloss.Println(p.PrintError(answer))

	default:
		lipgloss.Println(p.PrintError(doc.Bind(niceyaml.NewError("validation unavailable"))))
	}
}

// reason says why the schema of a directive did not load or compile,
// without the path or URL that the registry tried.
func reason(err error) string {
	switch {
	// The program built the registry without WithAccess, so the author of
	// the upload cannot fix this error.
	case errors.Is(err, schema.ErrAccessNotSet):
		return "the server does not load schemas that uploads name"

	// The registry refuses a URL outside the prefixes before it sends a
	// request, and a path outside the root before it reads the file.
	case errors.Is(err, schema.ErrURLNotAllowed):
		return "URL not allowed"
	case errors.Is(err, schema.ErrFileNotAllowed):
		return "outside the upload"

	// Every other failure gets the same answer, such as a missing file or
	// a schema that does not compile.
	default:
		return "not available"
	}
}
