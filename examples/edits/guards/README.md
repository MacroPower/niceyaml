# Edit Guards

This example shows the checks that keep an edit of the [`edit`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/edit) package from damaging a file. When an `Apply` fails, it drops every edit that it made. The example protects the values of `apiVersion` and `kind`. Wildcards skip the protected values, and only an `Apply` with `edit.WithoutProtection` changes them.

The example also edits an anchored value through its aliases and then replaces the value. The package refuses the removal of an anchored value that aliases still read. So the example sets each alias to the value that it reads, then removes the anchored value in the same `Apply`.

![The output of the edit guards example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/edits/guards
```
