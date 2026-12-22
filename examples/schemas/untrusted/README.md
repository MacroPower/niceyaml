# Untrusted Schemas

This example validates an upload whose `$schema` directives name files and URLs that the server must not read. [`schema.WithAccess`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#WithAccess) states which files and URLs a document can name, so the registry refuses a file outside the upload and a URL that the server does not allow.

The example then validates one document in an unrestricted registry, which reads the private schema. A registry without an `Access` does not load any schema that an upload names.

![The output of the untrusted schemas example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/schemas/untrusted
```
