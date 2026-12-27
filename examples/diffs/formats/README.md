# Diffs

This example diffs two revisions of a menu with the [`diff`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/diff) package. It prints the diff in full, as hunks, and as plain text for a log. It then lists each run of changes from `Result.Changes` as the lines that the run deletes and inserts. Last, it encodes the result as JSON, which holds the text of those lines too.

![The output of the diffs example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/diffs/formats
```
