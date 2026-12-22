# Reports

This example checks several menu files and keeps each error after [`niceyaml.Detach`](https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Detach) frees its `Source`. At the end, it reports every problem as an excerpt, as GitHub workflow commands, as JSON lines, and as Markdown.

![The output of the reports example](demo.png)

Run the example from the root of the repository.

```sh
go run ./examples/errors/reports
```
