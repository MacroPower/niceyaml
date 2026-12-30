# Warnings

This example uses [`niceyaml.Warnings`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Warnings) to collect the problems that do not make a decode fail. It prints the warnings of a decode that passes, and it reports the warnings beside the errors of a decode that fails. For a strict mode, it turns every warning into an error. It then lists each problem with its severity.

![The output of the warnings example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/errors/warnings
```
