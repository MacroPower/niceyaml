# Reports

This example checks several menu files and reports the problems of every file at the end. It passes each error to [`niceyaml.Detach`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Detach), so the errors that it keeps do not hold the `Source` of each file in memory. It reports the problems as a tree with excerpts, as GitHub workflow commands, as JSON lines, and as a Markdown summary.

![The output of the reports example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/errors/reports
```
