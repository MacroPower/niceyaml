# Schema Deprecations

This example validates a menu against a schema with the [`schema`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema) package and reports the `deprecated` keyword of the schema as a warning beside the violations. It then lists the schema path and the fix of each deprecation, and it checks data that has no source.

![The output of the schema deprecations example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/schemas/deprecations
```
