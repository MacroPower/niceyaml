# Validators

This example uses [`niceyaml`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml) to decode a menu that has several faults. In the first decode, the decoder rejects a misspelled key as an unknown field. The other decodes add validators that hold the rules of the example, and the validators run before the decoder reads the document. `MultiValidator` reports every failure, and `ChainValidator` stops at the first failure.

![The output of the validators example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/decoding/validators
```
