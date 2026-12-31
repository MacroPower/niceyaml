# Layers

This example merges `base.yaml` and `prod.yaml` into one document with [`niceyaml.NewSourceFromLayers`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#NewSourceFromLayers) and traces each value to the file that set it. By default, the menu of `prod.yaml` replaces the menu of `base.yaml`. A second merge appends it instead.

The example then validates the merged document, and the error names the line of `prod.yaml` that holds the invalid value. The next merge adds a third layer, which stands for the environment of a program and overrides that value. The last merge skips an optional file that does not exist, and the example decodes the result into a value that already holds defaults.

![The output of the layers example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/decoding/layers
```
