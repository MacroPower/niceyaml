# Manifest Migration

This example reads manifests of version `v1beta1` as the current Go type with a [`manifest.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest#Registry), then plans, diffs, and applies the rewrite to `v1`. It warns about each value that an edit removes, and it checks the result of the edits against the schema of `v1`.

![The output of the manifest migration example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/manifests/migrate
```
