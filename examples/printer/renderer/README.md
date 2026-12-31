# Renderer

This example renders a [`line.View`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/line#View) as HTML. Views do not depend on the printer, so a program can render one in any format. The renderer of this example reads the segments, flags, and annotations of a view. The example prints a view as plain text, renders the same view as HTML, and then renders a diff with the same function.

![The output of the renderer example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/printer/renderer
```
