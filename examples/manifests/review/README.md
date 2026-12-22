# Migration Review

This example asks its user about each edit of a manifest migration with the [`yamlmigrate`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate) bubble. A [`manifest.Registry`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest#Registry) declares the edits of `v1` one time, and the walkthrough shows each edit of each manifest as a step. After the user confirms the summary, the example prints the plan. It does not write the files, because the program embeds them.

The summary blocks a file when a skipped edit leaves a document that the schema of `v1` refuses. The recording skips the removal of a color, shows the problem in the summary, and takes the skip back.

![A recording of the migration review](demo.gif)

Run the example from the root of the repository.

```sh
go run ./examples/manifests/review
```

Press `y` to accept a step, `n` to skip it, `u` to undo, `enter` to list the places of a step, `v` to change the view of the diff, and `q` to quit.
