# Diff Review

This example reviews a change to one document of a file with the [`diff`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/diff) package, so the gutter keeps the line numbers of the file. It sets a line key, so the diff ignores the padding that a formatter removed.

The example carries the validation errors of each revision onto the diff. It prints the hunks around the changes and the errors, and it prints the two revisions side by side. It also maps each error to its row of the diff and each changed row to its line.

![The output of the diff review example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/diffs/review
```
