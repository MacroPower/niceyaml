# Schema Registry

This example validates a stream of documents of several kinds with a [`schema.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#Registry). The registry picks the schema of each document by a `$schema` comment or by its `kind`. The example reports every document that fails, which includes a document that does not match any schema. It then validates the stream with a registry that accepts such a document.

![The output of the schema registry example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/schemas/registry
```
