# Diff Review

This example uses the [`diff`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/diff) package to review a change to one document of a file. The diff covers only that document, and its gutter prints the line numbers of the file. The example sets a line key that ignores the amount of whitespace after the indentation of a line. The diff thus ignores the padding that a formatter removed.

The example carries the validation errors of each revision onto the diff. It prints the hunks around the changes and the errors, and it prints the two revisions side by side. It also maps each error to its row of the diff, and it maps each changed row to the line that the row shows.

![The output of the diff review example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/diffs/review
```
