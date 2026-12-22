# Edit Rewrite

This example edits the file of a café with an [`edit.Doc`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/edit#Doc) and prints what the edits changed. It lists each removal with its reason and each change as a range of the text. It then validates the edited document, and each error points at the line that the owner of the file wrote.

![The output of the edit rewrite example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/edits/rewrite
```
