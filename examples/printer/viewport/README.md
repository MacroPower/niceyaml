# Viewport

This example draws the window of a viewer with the [`printer`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer) package. `Printer.Render` returns the rows of a view with the `printer.Layout` that measures them. The example counts the rows of a wrapped view and scrolls to a search match. It then scrolls sideways to another match with `printer.Cut` and maps a click in the window to a path.

The [`yamlviewport`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlviewport) bubble builds a complete viewer on the same API, and [cmd/nyaml](../../../cmd/nyaml) is a program that uses it.

![The output of the viewport example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/printer/viewport
```
