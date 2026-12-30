# Schema Resolvers

This example orders the resolvers of a [`schema.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#Registry). The resolvers run in order, and the first one that does not decline picks the schema. The example tries the directive of a file first, then the path of the file, and then the `kind` of the document.

A directive can name a subschema of a schema file, or it can turn validation off. When no resolver picks a schema, the error lists the reasons that the resolvers gave.

![The output of the schema resolvers example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/schemas/resolvers
```
