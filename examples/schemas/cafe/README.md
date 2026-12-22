# Cafe Schema

This example declares the constraints of a café configuration with `jsonschema` struct tags. `go generate` turns them into [cafe.v1.json](cafe.v1.json) with the `gen` tool of [go.jacobcolvin.com/x/jsonschema](https://pkg.go.dev/go.jacobcolvin.com/x/jsonschema).

The demo validates the default configuration and a broken one against that schema, and it prints each violation at the value that caused it. The tests call [`schema.CheckFields`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#CheckFields) and [`schema.CheckType`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#CheckType), which report where the schema and the Go type disagree.

![The output of the cafe schema example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/schemas/cafe/demo
```
