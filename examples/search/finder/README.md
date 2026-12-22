# Finder

This example searches a document with the [`finder`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/finder) package and highlights each match. A finder ignores case and diacritics by default, so `cafe` finds `Café`. The example then matches characters exactly with `finder.Exact`, and it folds case but keeps diacritics with `finder.WithDiacriticFold(false)`.

![The output of the finder example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/search/finder
```
