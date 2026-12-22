# Annotations

This example annotates lines and marks ranges of a [`line.View`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/line#View). It prints the view with the [`printer`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer) package as it is, wrapped to 48 columns, and with a gutter of its own.

![The output of the annotations example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/printer/annotations
```
