# Custom Theme

This example decodes a theme from `fika.yaml` into a [`theme.Palette`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/style/theme#Palette), which checks the mode, each color, and each style string. It builds the theme with `Palette.Theme`, prints the file with that theme, and lists the kinds that the theme derives.

The example then rejects a broken theme file with every problem in one error. It also rejects a theme file without a name and a mode.

![The output of the custom theme example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/themes/custom
```
