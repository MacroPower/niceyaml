# Limits

This example decodes orders that a server does not trust with [`niceyaml`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml). It caps the size, the depth, and the aliases of each upload, and it reads shared anchors from a file that the server ships. It then maps each error to an HTTP status with `niceyaml.IsInvalid`.

![The output of the limits example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/decoding/limits
```
