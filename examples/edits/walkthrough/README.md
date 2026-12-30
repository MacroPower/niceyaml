# Migration Walkthrough

This example walks its user through the migration of a menu file from v1 to v2 with the [`yamlmigrate`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate) bubble. Each step shows the diff of one edit, and the user accepts or skips it. After the user confirms the summary, the example prints what the accepted steps changed, the outcome of each step, and what the plan removes.

The recording accepts the steps. On the way, it turns one place of a step off and on, changes the view of a diff, and undoes a skip.

![A recording of the migration walkthrough](demo.gif)

Run the example from the root of the repository.

```sh
go run ./examples/edits/walkthrough
```

Press `y` to accept a step, `n` to skip it, and `u` to undo the last decision. Press `enter` to list the places of a step, `v` to change the view of the diff, and `q` to quit.
