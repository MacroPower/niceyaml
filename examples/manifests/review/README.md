# Migration Review

This example asks its user about each edit of a manifest migration with the [`yamlmigrate`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate) bubble. It declares the edits of `v1` one time in a [`manifest.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest#Registry), and the walkthrough shows each edit that changes a manifest as a step. After the user confirms the summary, the example prints the plan. It does not write the files, because the program embeds them.

The plan blocks a file when one of its documents fails a check of a load. The Go type of `v1` does not declare a color, so a document that keeps its color fails to decode. The recording skips the removal of a color, shows the problem in the summary, and undoes the skip.

![A recording of the migration review](demo.gif)

Run the example from the root of the repository.

```sh
go run ./examples/manifests/review
```

Press `y` to accept a step, `n` to skip it, and `u` to undo the last decision. Press `enter` to list the places of a step, `v` to change the view of the diff, and `q` to quit.
