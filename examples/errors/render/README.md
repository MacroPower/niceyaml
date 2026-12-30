# Errors

This example prints a syntax error. It then builds errors that each name a path, and it binds them to a [`niceyaml.Source`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Source). It renders the bound errors as a styled excerpt, as plain text for a log, and as marks on the whole document. It then lists each problem as one row.

![The output of the errors example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/errors/render
```
