# Manifest Load

This example declares the kinds of a café app in a [`manifest.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest#Registry) and loads a directory of manifests into typed Go values. It prints the warnings of a load that passes, fails on a warning in strict mode, and accepts a deprecation with a filter.

The example then reports every problem of a broken directory in one error, keeps the manifests that pass, and checks a reference from one manifest to another.

![The output of the manifest load example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/manifests/load
```
