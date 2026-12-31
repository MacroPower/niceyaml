// Package paths locates nodes and tokens in a YAML document.
//
// A [Path] is a sequence of selectors that starts at `$` or `@`, as in
// `$.metadata.name` or `$.items[0]`. The syntax is close to the YAMLPath
// syntax of goccy/go-yaml, but each of the two reads text that the other
// rejects.
//
// A path selects a node, and for a mapping entry that node is the value.
// Error highlighting and precise editing often need the key of an entry
// rather than its value. [Path.Key] appends a `~` selector that picks the
// key instead, and a [Resolver] reads from the path which of the two to
// select:
//
//	p := paths.Doc().Child("metadata", "name")
//	r := paths.NewResolver(doc)
//	node, err := r.Node(p)            // the value node
//	value, err := r.Token(p)          // the token of the value
//	key, err := r.Token(p.Key())      // the key token "name"
//
// [Resolver.Token] gives the one token a path points at, and an error at
// the path binds to that token. A scalar is its own token, and a value
// that holds a tag alone, as in "a: !!null", points at its tag. A mapping
// or a sequence spans many lines, so its path points at the token that
// introduces it. The value of a mapping entry points at the key of the
// entry, and an element of a block sequence points at its "-". Any other
// flow mapping or flow sequence points at its own "{" or "[". A block
// mapping or a block sequence at the root points at its first key or its
// first element:
//
//	spec:            # $.spec points at "spec"
//	  ports:         # $.spec.ports points at "ports"
//	    - name: web  # $.spec.ports[0] points at "-"
//	      port: 80   # $.spec.ports[0].port points at "80"
//
// A `~` selects a key or nothing. A sequence element and the root do not
// have a key. The path `$..*~` thus selects the key of each entry that
// `..*` selects and none of the sequence elements. [Path.RecursiveAll]
// names the entries that `..*` leaves out, such as the entry of a `<<`
// merge key. A path that ends in a `~` after an element or the root still
// points where the path before the `~` does. An error at that path thus
// has a place in the source. No selector after a `~` selects anything.
//
// A path holds at most one `~` in a row. [Path.Key] returns a path that
// ends in `~` as it is, and [Parse] rejects `~~`. [Path.IsKey] reports
// whether a path ends in `~`, and [Path.Value] drops that `~`. A caller
// that gets the path of a key from the library, such as the path of a
// position in a key, reads the name of its entry from Path.Value:
//
//	if p.IsKey() { // $.jobs.build~
//		sel, _ := p.Value().Last()      // .build
//		holder, _ := p.Value().Parent() // $.jobs
//	}
//
// A Resolver resolves within a single document, so a caller with a
// multi-document file must pick the document first. A Resolver walks the
// document at most once to bind its aliases, however many paths it
// resolves. A caller should thus create one Resolver for a document and
// resolve each of its paths through it:
//
//	r := paths.NewResolver(doc)
//	for _, p := range fields {
//		tk, err := r.Token(p)
//		// ...
//	}
//
// A caller that walks down a document can resolve each step from the node
// above it with [Resolver.NodeFrom]. Each path then holds only the
// selectors of one step, however deep the node lies.
//
// A caller that visits every value of a document does not need a walk of
// its own. [go.jacobcolvin.com/niceyaml.Node.Nodes] with
// `paths.Doc().RecursiveAll()` lists each value with its path. A caller
// that holds one node, such as one that [Resolver.MergeSources] returns,
// gets its path from [go.jacobcolvin.com/niceyaml.Node.PathOf].
//
// The position of the token of a node can give the path of another node.
// The parser gives a block mapping the token of its first entry, such as
// its ":", and a block sequence the "-" of its first element. The path at
// that position thus names the first entry or element.
//
// A [go.jacobcolvin.com/niceyaml.Node] holds a Resolver for its document,
// and its Resolver method returns it. A caller with a Node can use that
// Resolver rather than create one.
//
// # Starting Points
//
// A path starts at one of two points, as in RFC 9535 JSONPath. A `$` path
// reads from the document root, wherever it resolves. An `@` path reads
// from the current node: the node that resolves the path, binds an error
// that carries it, or rebases it. [Doc] starts a path at `$`, and
// [Current] at `@`:
//
//	paths.Doc().Child("spec", "replicas") // $.spec.replicas
//	paths.Current().Child("replicas")     // @.replicas
//
// A check written for a type reports `@` paths, which read from the value
// it checked. The check thus reports the right place wherever the value
// sits in a document. The [go.jacobcolvin.com/niceyaml.Node] of that value
// resolves an `@` path from itself and a `$` path from the root of its
// document. Every path that the niceyaml packages return starts at `$`,
// including the path of a Node and the path of a bound error. Any Node of
// the document resolves such a path to the same node.
//
// An `@` path needs a current node to read from. [Resolver.NodeFrom] and
// [Resolver.MatchesFrom] take that node. The other [Resolver] methods that
// resolve a path start at the document root. For an `@` path,
// [Resolver.Nearest] reports false, and the others return an error
// wrapping [ErrNoCurrentNode]. To resolve an `@` path below a node with
// them, join the `$` path of the node with it:
//
//	spec := paths.Doc().Child("spec")
//	tk, err := r.Token(spec.Join(paths.Current().Child("replicas")))
//
// [Doc] joined with an `@` path reads it from the root, and the join
// leaves a `$` path as it is. The paths that [Resolver.Matches] returns
// start at `$`, and those of MatchesFrom start at `@` for an `@` path.
//
// # Resolution
//
// Selectors apply to the content of a node. An anchor (`&name`) on a value
// is transparent, and an alias (`*name`) resolves to the anchor it names.
// A tag is transparent when the decoder reads the collection under it as a
// collection, as it does for a local tag such as `!t` and for `!!map`. A
// tag that converts a collection, such as `!!str`, `!!null`, or `!!int`,
// holds a scalar. A selector thus selects nothing below it.
// [Resolver.Content] gives the node that selectors apply to, for a caller
// that walks the document itself.
//
// A child selector matches a key by its content, so `*k` after `&k name`
// matches `.name`. [Resolver.KeyName] gives the text that a child selector
// matches a key node by. A child selector never matches a key that does
// not have such a text.
//
// A key lookup sees the entries that `<<` merge keys bring in. The entry
// of the mapping wins over a merged one. An earlier merge source wins over
// a later one, as YAML's merge spec and the decoder of niceyaml read them.
// Where [go.jacobcolvin.com/niceyaml.WithAllowDuplicateKeys] lets a mapping
// define one key twice, a path selects the later entry, whose value the
// decoder keeps.
//
// The `.'<<'` selector selects the entry of a real key with the text `<<`,
// such as a quoted key, in the mapping or in one that it merges. When the
// lookup does not find such a key, the selector selects the entry of the
// last `<<` merge key in the mapping.
//
// An alias refers to the last anchor of its name before it, as the decoder
// of niceyaml reads it. After an anchor whose value holds an anchor of the
// same name, an alias thus refers to the inner anchor. The decodes of
// go.jacobcolvin.com/niceyaml and the edits of
// go.jacobcolvin.com/niceyaml/edit read each alias at that anchor too.
//
// The decoder of goccy/go-yaml binds some aliases of reused anchor names
// differently. When that decoder fills a struct, it also resolves aliases
// in the order of the struct's fields, and a path does not follow that
// order.
//
// A token that a path reaches through an alias or a merge key sits where
// the document writes it, such as in the content of the anchor. An error
// there thus points at the offending text.
//
// An alias does not resolve when it leads back to itself or when the
// document does not define an anchor of its name before it. A resolve
// through such an alias returns an [*AliasError] wrapping [ErrAlias],
// which reads as in "resolve $.a.b: alias does not resolve: *x forms a
// cycle". The error wraps the reason too, [ErrAliasCycle] or
// [ErrAnchorMissing], and [AliasError.Position] gives the position of the
// alias. A path that ends at the alias still selects it, and
// [Resolver.Token] finds its token.
//
// A document can read the anchors of reference documents that the Resolver
// does not hold, such as those of
// [go.jacobcolvin.com/niceyaml.WithReferences]. [WithReferenceAnchors]
// gives those anchors. A path that ends at an alias that reads one selects
// the alias. A path through such an alias, or through a key whose value a
// merge brings in from a reference document, returns an error that wraps
// [ErrReferenceAlias] as well as ErrAlias.
//
// A `.*` selector selects every entry of a mapping, as `[*]` selects every
// element of a sequence. One path thus reaches each job of a workflow or
// each service of a Compose file. The `.*` selector selects the entries
// that a `.name` selector resolves in that mapping, one for each name,
// including those that a `<<` merge key brings in. It leaves out the merge
// key itself.
//
// The path of each match spells the key as the source does. The entry
// under the key `0x10` thus lies at `$.ports.0x10`, but a decoded map
// holds it at the key 16.
//
// A `..*` selector selects every node below the one it starts from, at any
// depth. One path thus reaches each entry and each element of a document.
// The `..*` selector visits what a `..name` selector visits, so it lists
// each node once, where the source writes it, and does not follow aliases.
// It leaves out the entry of a `<<` merge key, but it lists the entries of
// a mapping written inline there.
//
// The wildcard selectors `.*`, `[*]`, `..name`, and `..*` select any
// number of nodes, so [Resolver.Token] and [Resolver.Node] reject them
// with [ErrWildcard]. [Path.HasWildcard] reports whether a path holds one.
// Use [Resolver.Nodes] to list every match. [ErrNotFound] means that the
// document does not hold a node at the path. [ErrAlias] means an alias on
// the path forms a cycle or does not have an anchor of its name before it.
// [ErrReferenceAlias] means that the value at the path lies in a reference
// document.
//
// When the document does not have content to resolve in, Resolver.Token
// and Resolver.Node return an error for a `$` path that wraps both
// [ErrNoDocument] and ErrNotFound. Resolver.Nodes returns that error only
// for a nil document. In any other document without content, it returns an
// empty result, as it does for a path that does not select any node. A
// document under a "---" header is an exception. The root path `$` selects
// the null at the header there, and Resolver.Token also gives the token of
// the header for `$~`. For an `@` path, each of these methods returns an
// error wrapping [ErrNoCurrentNode] instead, whatever the document holds.
//
// Nested aliases and chains of merge keys can make a path read many times
// the number of nodes in the document. A resolve stops with
// [ErrExcessiveAliasing] when aliases make up too large a share of what
// one selector reaches. It stops with [ErrExcessiveMerging] when key
// lookups read too many nodes under merge keys. [WithAliasLimit] set to
// false turns off both limits for a document that the program trusts.
//
// # Error Highlighting
//
// Pass a [Path] to [go.jacobcolvin.com/niceyaml.AtPath], which highlights
// the value at the path, or the key of the entry for a path from
// [Path.Key]. The error carries the path, and
// [go.jacobcolvin.com/niceyaml.Node.Bind] resolves it against the
// document. Bind reads an `@` path from the Node that binds the error:
//
//	err := niceyaml.NewError(
//		"invalid value",
//		niceyaml.AtPath(paths.Current().Child("replicas")),
//	)
//	fmt.Printf("%+v\n", specNode.Bind(err)) // $.spec.replicas
//
// # Parsing Path Expressions
//
// Use [Parse] to read a path expression:
//
//	p, err := paths.Parse("$.metadata.name")
//
// [MustParse] panics on invalid input, so it suits package-level
// variables:
//
//	var namePath = paths.MustParse("$.items[0].name")
//
// An expression starts with `$` or `@`, so "@.name" parses to a path that
// starts at the current node, as [Current] does.
//
// [Path.String] returns the expression, so Parse(p.String()) yields an
// equal path.
//
// Parse reads a name without quotes only when Path.String writes that name
// without quotes. A name with whitespace, `:`, or a quote character thus
// needs single quotes, and the error for an unquoted one shows the
// selector to write:
//
//	_, err := paths.Parse("$.spec.name ")
//	// parse path "$.spec.name ": invalid path: whitespace in unquoted
//	// selector "name "; write .'name ' to keep it
//
// An expression that a program reads from a rule file or a flag can hold a
// space at its end or the quotes of another path syntax. Such an
// expression returns an error. It does not parse into a path that selects
// nothing.
//
// # go-yaml Syntax
//
// A path expression and a goccy/go-yaml YAMLPath read most text the same
// way. Only a path expression has the `@`, `~`, `.*`, and `..*` selectors
// and a quoted empty name. It requires quotes around a name that holds
// whitespace, a control character, a bidirectional embedding, override, or
// isolate, `:`, a quote, or `\`. Inside quotes, it reads the escapes that
// [Parse] describes. The string of one syntax is thus not always an
// expression of the other. Convert a Path with [Path.YAMLPath], not with
// [yaml.PathString] on the text of Path.String. [Parse] does not read
// every string that go-yaml prints for a path, such as the path of a key
// with a space that a go-yaml comment map writes.
//
// # Building Paths
//
// Use [Doc] to start at the document root, or [Current] to start at the
// current node, and chain selectors:
//
//	paths.Doc().Child("items").Index(0).Child("name")  // $.items[0].name
//	paths.Doc().Child("spec").IndexAll()               // $.spec[*]
//	paths.Doc().Child("jobs").ChildAll()               // $.jobs.*
//	paths.Doc().Recursive("name")                      // $..name
//	paths.Doc().RecursiveAll()                         // $..*
//	paths.Doc().Child("spec").Key()                    // $.spec~
//	paths.Current().Child("name")                      // @.name
//
// [Path.Index] panics on a negative index, such as the -1 that a search
// returns when it does not find a match.
//
// A Path is a value that never changes, so callers can share a common
// prefix safely:
//
//	spec := paths.Doc().Child("spec")
//	replicas := spec.Child("replicas") // $.spec.replicas
//	image := spec.Child("image")       // $.spec.image
//
// [Path.Join] appends one or more paths to another. Appending an `@` path
// written from a node of the document to the path of that node gives a
// path that resolves from the root. Checks on decoded values report such
// `@` paths. A `$` path reads from the root already, so joining one
// replaces the path before it:
//
//	spec.Join(paths.Current().Child("replicas")) // $.spec.replicas
//	spec.Join(paths.Doc().Child("kind"))         // $.kind
//
// [Path.Parent] drops the last selector, so a caller can walk from a path
// up to its `$` or `@`. [Path.CutPrefix] drops the selectors of a prefix
// and returns the rest as an `@` path:
//
//	replicas.Parent()        // $.spec, true
//	replicas.CutPrefix(spec) // @.replicas, true
//
// # Reading Selectors
//
// [Path.Selectors] yields each selector of a path as a [Selector]. A
// caller can read the kind, name, and index of each without parsing
// [Path.String]. From them, a caller can build another form of the path,
// such as a JSON Pointer or a breadcrumb. [Path.Last] gives the last
// selector alone. For a match of `.*` or `[*]`, that selector names the
// matched entry or element:
//
//	for _, m := range matches { // $.jobs.*
//		sel, _ := m.Path.Last()
//		fmt.Println(sel.Name) // build, test, ...
//	}
//
// [Path.Append] builds a path from selectors, so a caller can change some
// selectors of a path and build it again. [Path.Prefix] keeps the first
// selectors of a path, and [Path.CutPrefix] gives the rest:
//
//	sels := slices.Collect(p.Selectors()) // $.items[3].name
//	sels[1] = paths.Selector{Kind: paths.SelectorIndexAll}
//	p.Prefix(0).Append(sels...)           // $.items[*].name
//	p.Prefix(2)                           // $.items[3]
//
// The name of a selector is the text that it matches a key by. In a path
// that the library resolves, the name is the text that [Resolver.KeyName]
// gives the key. The entry under the key `0x10` thus has the name 0x10,
// but a decoded map and the JSON form of the document hold the key 16.
//
// # Comparing and Encoding
//
// A Path holds its selectors in a slice, so the `==` operator does not
// compile for it and it cannot key a map. [Path.Equal] compares where two
// paths start and their selectors one by one, and [Path.String] gives the
// key for a map:
//
//	if p.Equal(replicas) {
//		// ...
//	}
//
//	seen := map[string]bool{p.String(): true}
//
// A Path implements [encoding.TextMarshaler] and
// [encoding.TextUnmarshaler] with the same expression. A report in JSON
// thus writes a path as a string, and a struct field of type Path decodes
// from one:
//
//	type Rule struct {
//		Path paths.Path `json:"path"`
//	}
//
// For the goccy/go-yaml API, [Path.YAMLPath] converts the selectors to a
// [*yaml.Path]. That syntax does not support `@`, so YAMLPath writes `$`
// in its place. It does not support the `~`, `.*`, or `..*` selectors
// either, so YAMLPath returns an error wrapping [ErrNoYAMLPath] for a path
// that holds one. A caller with the path of a key converts [Path.Value] to
// name the value of the entry.
package paths
