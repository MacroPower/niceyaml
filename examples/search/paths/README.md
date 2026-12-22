# Paths

This example reads a document through the paths of the [`paths`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/paths) package. It decodes the value at `$.restaurant.name`, highlights every node that a wildcard path selects, and finds the path at a position.

![The output of the paths example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/search/paths
```
