# Schema Resolvers

This example orders the resolvers of a [`schema.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#Registry). The resolvers run in order, and the first one that does not decline picks the schema. The example puts a directive in the file ahead of a match on the path of the file and a match on its `kind`.

A directive names a subschema of a file, or it turns validation off. When no resolver picks a schema, the error lists the reasons that the resolvers gave.

![The output of the schema resolvers example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/schemas/resolvers
```
