# Layers

This example merges `base.yaml` and `prod.yaml` into one document with [`niceyaml.NewSourceFromLayers`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#NewSourceFromLayers) and traces each value to the file that set it. It appends the menu of one file to the menu of the other. It then validates the merged document, overrides a value from the environment, skips a missing optional file, and decodes the result over defaults.

![The output of the layers example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/decoding/layers
```
