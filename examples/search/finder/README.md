# Finder

This example searches a document with the [`finder`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/finder) package and highlights each match. By default, a search ignores case and diacritics, so `cafe` finds `Café`. The example then searches with `finder.Exact`, which makes a search match characters exactly. It also searches with `finder.WithDiacriticFold(false)`, which makes a search ignore case but not diacritics.

![The output of the finder example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/search/finder
```
