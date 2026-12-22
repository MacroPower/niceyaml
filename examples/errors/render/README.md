# Errors

This example prints a syntax error, then builds errors that name a path and binds them to a [`niceyaml.Source`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Source). It renders those errors as a styled excerpt, as plain text for a log, as marks on the whole document, and as one row for each problem.

![The output of the errors example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/errors/render
```
