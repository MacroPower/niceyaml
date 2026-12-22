# Decoding

This example decodes the configuration of a café with [`niceyaml`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml). It starts each value that a document leaves out from the defaults of its type, and it reports every problem of a document in one error.

The example also labels each problem by the sentinel error that it matches. It decodes one value of each document of a stream, and it binds an error of its own to one value.

![The output of the decoding example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/decoding/defaults
```
