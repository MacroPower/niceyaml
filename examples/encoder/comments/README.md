# Encoder

This example writes a Go value as YAML with [`encoder.Marshal`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/encoder#Marshal) and prints the result with syntax highlighting. `encoder.Pretty` selects the layout that prettier writes. The example then writes the same value again, and `encoder.WithYAMLComments` puts a comment at each YAML path that the example names.

![The output of the encoder example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/encoder/comments
```
