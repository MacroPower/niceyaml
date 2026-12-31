# Manifest Migration

This example loads manifests of version `v1beta1` into the Go type of `v1` with a [`manifest.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest#Registry). The edits of `v1` move each older document to `v1` in memory. The load warns about each value that an edit removes, and it checks the result of the edits against the schema of `v1`.

The example then plans the rewrite of the files to `v1`, prints the diff, and applies the plan. It rewrites a temporary copy, so the files of the repository do not change.

![The output of the manifest migration example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/manifests/migrate
```
