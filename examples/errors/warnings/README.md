# Warnings

This example collects the problems that do not fail a decode with [`niceyaml.Warnings`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Warnings). It prints the warnings of a decode that passes, reports the warnings beside the errors, and turns every warning into an error for a strict mode. It then lists each problem with its severity.

![The output of the warnings example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/errors/warnings
```
