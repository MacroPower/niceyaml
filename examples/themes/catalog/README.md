# Theme Catalog

This example picks a [theme](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/style/theme) by name with a `-theme` flag and a color profile with a `-color` flag. It prints a document with the theme, first in a box on the surface of the theme and then on the terminal's own background. It then prints the document with the default styles for that background.

![The output of the theme catalog example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/themes/catalog
go run ./examples/themes/catalog -theme catppuccin-latte -color 256
```

Pass `-theme list` to print the name of every theme. The `-color` flag takes `auto`, `always`, `256`, `16`, or `never`.

With `-theme catppuccin-latte -color 256`, the example prints a light theme in 256 colors. The terminal of the screenshot is dark, so the example reports that the background of the terminal does not suit the theme.

![The output of the theme catalog example with a light theme](light.png)
