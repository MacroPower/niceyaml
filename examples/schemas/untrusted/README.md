# Untrusted Schemas

This example validates an upload in which some `$schema` directives name a file or a URL that the server must not read. [`schema.WithAccess`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#WithAccess) sets which files the registry reads and which URLs it fetches. The registry therefore refuses a file outside the upload and a URL that the server does not allow.

The example then validates one document in two more registries. The unrestricted registry reads the private schema. The registry without an `Access` does not load any schema that an upload names.

![The output of the untrusted schemas example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/schemas/untrusted
```
