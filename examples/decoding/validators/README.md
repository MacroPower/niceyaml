# Validators

This example checks a document with validators of [`niceyaml`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml) before the decoder reads it. It rejects an unknown field at decode time. It then runs rules of its own with `MultiValidator`, which reports every failure, and with `ChainValidator`, which stops at the first failure.

![The output of the validators example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/decoding/validators
```
