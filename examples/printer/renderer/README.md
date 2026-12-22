# Renderer

This example writes an HTML renderer from the segments, flags, and annotations of a [`line.View`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/line#View), because views do not depend on the printer. It prints a view as plain text, renders the same view as HTML, and renders a diff with the same function.

![The output of the renderer example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/printer/renderer
```
