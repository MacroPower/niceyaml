# Manifest Load

This example declares the kinds of a café app in a [`manifest.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest#Registry) and loads a directory of manifests into typed Go values. It prints the warnings of a load that passes, turns a warning into an error in strict mode, and accepts a deprecation with a filter.

The example then reports every problem of a broken directory in one error and lists the manifests that pass. Last, it checks a reference from one manifest to another.

![The output of the manifest load example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/manifests/load
```
