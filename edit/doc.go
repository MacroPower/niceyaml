// Package edit changes the text of one YAML document. It keeps every byte
// that an edit does not target: the comments, the blank lines, the key
// order, the quoting, and the line endings. A line ends at a "\n" or a
// "\r\n". A line that an edit adds ends with the line break of the line
// above it. When that line does not have one, the new line takes the line
// break of another line of the file, or "\n" in a file without line
// breaks. An error in the new text binds at the line that the user wrote.
//
// The engine edits a subset of YAML, and it refuses the rest with
// [ErrUnsupported], as the Supported YAML section describes.
//
// # Edits
//
// [New] takes a document of a [go.jacobcolvin.com/niceyaml.Source] and
// returns a [Doc]. [Doc.Apply] runs a [Func] on each place that a path
// selects, and the Func edits the document through the [Node] that it
// gets:
//
//	d, err := edit.New(source.Documents()[0])
//	if err != nil {
//		return err
//	}
//
//	err = d.Apply(ctx, paths.MustParse("$.spec.extras.*"), func(ctx context.Context, n *edit.Node) error {
//		return n.At(paths.Current().Child("cost")).SetKey("price")
//	})
//	if err != nil {
//		return err
//	}
//
//	text, err := edit.FileText(source, d)
//	if err != nil {
//		return err
//	}
//
//	fmt.Print(text)
//
// [Node.SetKey] does not change an extra without a cost. In the same way,
// [Node.Remove] and [Node.Move] do not change a place that does not hold a
// value. A Func that reads a value checks [Node.Exists] first. Exists
// tells a place without a value from a node that cannot read its place:
//
//	ok, err := n.At(paths.Current().Child("cost")).Exists()
//	if err != nil || !ok {
//		return err
//	}
//
// A Node renames a key, sets or creates a value, inserts or appends an
// item, moves a value to another path, or removes an entry or an item. A
// move to an index that holds an item puts the value before that item. A
// move to the path of its own entry with [First], [Before], or [After]
// puts the entry where the option places it in the same mapping.
//
// Renames, sets, and moves keep the comments of the entry that they
// change, but a move into a flow collection drops them. Removals delete
// them with the entry. A Func reads those comments with [Node.HeadComment]
// and [Node.LineComment], and it writes them with [Node.SetHeadComment]
// and [Node.SetLineComment]. A Func that adds a note only once thus tests
// the comment first:
//
//	if len(n.HeadComment()) == 0 {
//		return n.SetHeadComment("moved from spec.wait by v2")
//	}
//
// That test does not hold at the first entry or item of the document,
// whose head comment belongs to the document, as [Node.SetHeadComment]
// describes.
//
// An edit writes a new entry after the last entry of its mapping, or where
// [First], [Before], or [After] places it. Comment lines after an entry or
// an item belong to it when the user indented them past its key or its
// "-". An edit thus writes a new entry or item after them. Each value that
// an edit writes takes the indent step of the mapping that holds it. A Set
// writes a mapping or a sequence on block lines. It writes one in flow
// style inside a flow collection, over a flow collection that holds an
// entry or an item, and with [Flow]. Go strings keep the quotes of the
// scalars that they replace. [Node.Set] gives the rules of the style.
//
// The value of a Set can be a Node. A Node encodes as the value that it
// decodes to, so a Func copies the value of one place to another:
//
//	return root.At(to).Set(ctx, root.At(from))
//
// The copy is the decoded value, so it does not hold the comments, the
// quotes, the style, or most tags of the value, as [Node.MarshalYAML]
// describes. [Node.Set] lists the values that a Set refuses.
//
// A Set replaces its value whole, so it drops the comments inside the old
// value. [Node.Update] writes a value as a Set does, but it rewrites only
// the text that must change. A Func thus decodes a section, changes a
// field, and writes the section back with its comments:
//
//	cfg, err := n.Decode[Config](ctx)
//	if err != nil {
//		return err
//	}
//
//	cfg.Port = 9090
//
//	return n.Update(ctx, cfg)
//
// A Set over a mapping pairs the entries of the old mapping with the
// entries of its value by key. [Doc.Removals] lists each entry of the
// user's text that the value drops. A Func that renames, moves, or drops a
// field on purpose calls SetKey, Move, or Remove with [WithReason] before
// the Set.
//
// A Set writes a value of a type by the MarshalYAML or MarshalText method
// of the type, and otherwise field by field. [WithMarshalers] gives the
// types of the program a function or their MarshalJSON methods instead, so
// that a Set writes a value in the form that the document holds:
//
//	d, err := edit.New(doc, edit.WithMarshalers(cidr, encoder.JSONMarshalers(true)))
//
// A path selects each node of the text once. A wildcard or a recursive
// descent selects a node at its first path in the order of the text. Each
// path that reaches the node through an alias or a `<<` merge key selects
// the same node, as [Doc.Apply] describes. [Node.Own] returns the same
// path for each Node of one node of the text.
//
// A path that ends at an alias of a reference document of
// [go.jacobcolvin.com/niceyaml.WithReferences] selects the alias. An edit
// there changes the alias, not the anchor in the reference document, and
// [Node.Decode] at the alias reads the anchor. A path does not enter such
// an alias. A path below the alias fails with an error that matches
// [go.jacobcolvin.com/niceyaml/paths.ErrReferenceAlias] and binds at the
// alias. A path through a name that a `<<` merge key of such an alias
// decides fails in the same way. Each edit through such a path fails, and
// [Node.Decode] and [Node.Exists] there return the error of the path.
// [go.jacobcolvin.com/niceyaml.IsInvalid] reports true for it. A Func
// reads the value through the alias, or through the mapping that holds the
// merge key, as the References section of the go.jacobcolvin.com/niceyaml
// package describes.
//
// After the edits, a program reads the text of the document with
// [Doc.Text], the text of the whole file with [FileText], or a document to
// decode or validate with [Doc.Node]. [Doc.Changes] returns the edits as
// replacements of ranges of the user's text, which a program hands to an
// editor or a review as text edits.
//
// A Doc holds the lines of [go.jacobcolvin.com/niceyaml.Node.Span] of its
// document. The comment lines above a "---" header thus belong to the
// document below the header. FileText writes the text of each Doc in place
// of exactly those lines, and it does not change the text of the other
// documents. FileText also keeps each byte order mark in the prefix of a
// document. [Doc.Node] reads the text as a parse of the text of FileText
// reads the document.
//
// # Review
//
// A program that shows its edits to its user gives each Apply a title and
// a reason. The Func sets both from the node that it gets, so they can
// name what the document holds:
//
//	err = d.Apply(ctx, paths.MustParse("$.menu.*[*].cost"), func(_ context.Context, n *edit.Node) error {
//		n.SetEditTitle("Rename " + n.Key() + " to price")
//		n.SetEditReason("v2 reads the price of each item from price")
//
//		return n.SetKey("price")
//	})
//
// A program thus describes an edit one time, in the Func that makes it.
// Each package that runs the Func reads the same facts. A version of a
// registry of [go.jacobcolvin.com/niceyaml/manifest] reports them in its
// plan, and a review asks the user about each edit.
//
// [Doc.LastApply] returns the record of the last Apply, an [Applied]. It
// holds the title and the reason of the edit, each place that the path
// selected, each call that changed the text, and each value that the
// Apply removed. An [Op] holds what its call did and the path of its
// value in the text before the Apply and in the text after it. A call
// that edits a value takes [WithReason] for a reason of its own. A review
// thus shows the user what each edit did and why, without a second
// description of the edit:
//
//	last := d.LastApply()
//
//	for _, op := range last.Ops {
//		fmt.Printf("%s %s: %s\n", op.Kind, op.From, cmp.Or(op.Reason, last.Reason))
//	}
//
// An Op holds the index of the place of its call, and [WithoutPlaces]
// takes that index. So a program that lets its user reject one place of an
// edit runs the Apply again without that place.
//
// # Empty Documents
//
// [New] takes an empty document, as
// [go.jacobcolvin.com/niceyaml.Node.IsEmpty] reports it, such as a file
// that does not exist yet or a template of comments alone. Its root does
// not hold a value. An Apply of `$` calls its Func once there, and the
// Func writes the first value with [Node.Set]:
//
//	err = d.Apply(ctx, paths.Doc(), func(ctx context.Context, n *edit.Node) error {
//		return n.At(paths.Doc().Child("server", "port")).Set(ctx, 8080)
//	})
//
// At the root, [Node.Exists] reports false with a nil error, and
// [Node.Kind] returns [go.jacobcolvin.com/niceyaml.NodeNone].
// [Node.Decode] returns the defaults of its type, and [Node.DecodeInto]
// does not change its value. A Set of `$` writes the root. A Set of a path
// below it writes the mappings and the sequences that its names and its
// indexes give, with the value inside them. Each such sequence takes the
// index 0 alone. Remove, SetKey, and Move at the root fail, as they fail
// at the root of any document.
//
// A Set writes the first value on block lines at the end of the text of
// the document, after its comment lines and before a "..." marker. Those
// lines take the line break of the file. A `$` path of [WithProtected]
// protects the root, so an Apply of `$` then selects nothing, unless the
// Apply runs with [WithoutProtection]. After the first value, the Doc
// edits the document like any other, and a Set of `$` fails because it
// replaces the root.
//
// # Supported YAML
//
// The engine edits a subset of YAML 1.2. [New] refuses a document that
// holds any of these constructs, with an error that matches
// [ErrUnsupported]:
//
//   - [ConstructAliasProperties]: a tag or an anchor on an alias
//   - [ConstructConvertingTag]: a tag that converts a collection
//   - [ConstructTagKind]: the tag "!", or one of the tags !!set, !!omap,
//     and !!pairs
//   - [ConstructReusedAnchor]: an anchor name that the document defines
//     twice, or that a reference document defines too
//   - [ConstructRecursiveAlias]: an alias inside the value of the anchor
//     that it reads
//   - [ConstructKeyProperties]: an alias as a mapping key or inside one, or
//     an anchor or a tag on a key other than !!merge on a `<<` key
//   - [ConstructAnchoredEmpty]: an anchor on an empty value or an empty
//     item
//   - [ConstructLineBreaks]: both "\n" and "\r\n" line breaks in the file,
//     or a "\r" alone
//
// New also refuses a byte order mark inside the document, with a problem
// that does not match ErrUnsupported. The error of New holds a problem for
// each instance, and [go.jacobcolvin.com/niceyaml.Problems] yields them in
// the order of the text.
//
// New takes a document with the other constructs that the engine does not
// edit, and every read passes there. A call fails with ErrUnsupported when
// it reaches one of them:
//
//   - [ConstructKeyText]: a key that a decode reads as another value than
//     its text, such as 0x10, True, ~, or null, except in a Remove of its
//     entry
//   - [ConstructMergeForm]: a `<<` merge key in another form than one
//     alias of a mapping of the document without a merge key of its own
//   - [ConstructMergeKeys]: a change to the keys of a mapping that hides
//     or reveals an entry that its merge key brings in
//   - [ConstructRepeatedKey]: an entry whose key its mapping repeats
//   - [ConstructExplicitKey]: an entry with an explicit key, except in a
//     Remove of the entry
//   - [ConstructBlockScalar]: a change to the string of a block scalar of
//     the user's text
//   - [ConstructFlowLayout]: a comment inside a flow collection, a pair
//     without braces in a flow sequence, or a Move of a block value into a
//     flow collection
//   - [ConstructAliasCopy]: a Remove or a Set that takes an anchor away
//     from an alias, or a Move after which an alias comes before its
//     anchor
//
// A Move also fails with ErrUnsupported when it leaves a construct that
// New refuses in the user's text. A Set fails with it when the YAML of its
// value holds a construct that New refuses, or an anchor or an alias, as
// [ConstructValueAlias] names it. A Set also fails with it when that YAML
// holds a merge key, an explicit key, a key that reads as another value
// than its text, or a construct of [ConstructFlowLayout]. The problem of a
// construct in that YAML has its InValue field set.
//
// A call reaches a construct when it edits inside the construct, changes
// the keys around it, or steps through it on its path. A Remove or a Set
// that takes the whole construct does not reach it, but a Move of the
// construct does, because the Move writes it again.
//
// A path selects the entry of a key that reads as another value than its
// text by the text of the key, as in $.python.'3.10'. The detail of the
// error says to quote the key, which makes the key a string that a call
// edits.
//
// The error of a refusal is an [*UnsupportedError]. Its Construct field
// names the construct, its Fix field says what to write instead, and its
// Related field holds the paths of the other sites of the construct. It
// binds at the first token of the construct in the user's text.
//
// An anchored value and its aliases are one shared value. A call at the
// anchored node, through an alias, or through a `<<` merge key edits the
// shared value, so every alias and every mapping that merges it reads the
// change. A call at an alias itself acts on the alias, so a Set there
// replaces the alias, and a Remove there removes it. The engine does not
// write an anchor or an alias of its own. [Node.Own] returns the path of a
// place in the anchored value. A Func compares it with [Node.Path] to tell
// whether its node reads the place through an alias or a merge key.
//
// A call that takes an anchor away from its aliases fails, and the Related
// field of its error lists every alias and every merge key that reads the
// anchor. To remove an anchored value that aliases still read, a Func
// first sets each alias to the value that it reads.
//
// Reads return go-yaml's reading of the document, as the Source parses it
// and the decode of go.jacobcolvin.com/niceyaml reads it. That reading
// differs from the core schema of YAML 1.2 for some plain scalars, such as
// 010, which go-yaml reads as 8. The decode reads `<<` merge keys in the
// order of YAML's merge spec. So an own key of a mapping wins over a
// merged key, and an earlier merge source wins over a later one. A text
// that the Source does not parse fails New with the error of the parse,
// and so does a reference document that does not parse.
//
// # Transactions
//
// Each call of Apply is one transaction. The calls of its Func see the
// edits of the calls before them. Apply fails with the error that the Func
// returns. A problem of a call that matches [ErrEngine] fails the Apply
// too, whatever the Func returns, and so does a problem that the check of
// the text after a write finds. A panic that leaves a call of the Func
// fails the Apply with an error that holds a
// [*go.jacobcolvin.com/niceyaml.PanicError], as [Doc.Apply] describes.
//
// A Func of the Doc cannot call Apply, so one transaction runs one Apply.
// To edit the places of several paths in one transaction, apply at `$` and
// select them with [Node.Nodes], which takes paths with wildcards and
// recursive descents. [Node.Append] appends an item to a sequence, and
// creates the sequence where the document lacks it:
//
//	err = d.Apply(ctx, paths.Doc(), func(ctx context.Context, root *edit.Node) error {
//		legacy, err := root.Nodes(paths.MustParse("$.legacy[*]"))
//		if err != nil {
//			return err
//		}
//
//		for _, n := range legacy {
//			err := n.Remove()
//			if err != nil {
//				return err
//			}
//		}
//
//		return root.At(paths.MustParse("$.env")).Append(ctx, "two")
//	})
//
// The two edits pass or fail together. Each node follows the removals
// before it, so the loop removes each item.
//
// A method of Node returns to the Func each problem that it finds before
// it writes. Such problems include a key that the mapping holds, a
// protected value, and a construct that the engine does not edit. The
// method leaves the Doc as it found it. A problem that matches [ErrEngine]
// fails the Apply. Any other such problem fails it only when the Func
// returns it. The Func can skip the edit, make another edit instead, or
// make the edit again after it changes the text. For example, a Remove of
// an anchored value that an alias reads fails with an [*UnsupportedError]
// whose Related field names each alias. The Func can set each alias to the
// value that it reads, and the Remove then passes in the same Apply.
//
// Apply parses and checks the text after the write of each call. A problem
// of that check fails the Apply, whatever the Func returns, and names the
// call that made it. The method of that call returns nil, so the Func
// cannot recover from such a problem. Some Sets wait, so that Apply parses
// and checks the text once for many of them, as [Doc.Apply] describes.
//
// [Node.At], [Node.Nodes], [Node.Exists], [Node.Decode],
// [Node.DecodeInto], [Node.Scalar], [Node.Kind], [Node.Len],
// [Node.HeadComment], and [Node.LineComment] are reads. Nodes, Exists,
// Decode, and DecodeInto return the problem of a read that cannot answer
// to the Func. Scalar, Kind, Len, HeadComment, and LineComment answer as
// they do for a place that does not hold a value. A Func that must tell
// the two apart calls Exists first. The decode of a place that does not
// hold a value has a problem that matches
// [go.jacobcolvin.com/niceyaml/paths.ErrNotFound].
//
// Apply checks the whole document against a model of its calls. Each call
// changes the model as its method describes. After each call, the text
// must hold the values of the model, and each alias must read the value of
// its anchor there. A difference shows a bug in the engine or a misread of
// go-yaml. The first difference fails the Apply with an error that matches
// [ErrEngine], and the call that made it leaves the text as it found it.
// The message says what go-yaml reads at the value, and it names the call
// that made the difference.
//
// When a mapping already holds the key that a call writes there, the call
// fails before it writes, as a rename of b to "a" beside a does. The
// problem binds at the key that the call wrote, and it does not match
// [ErrEngine]. Under [go.jacobcolvin.com/niceyaml.WithAllowDuplicateKeys],
// such a rename fails with [ConstructRepeatedKey].
//
// A block scalar of the user's text keeps its bytes. A call fails with
// [ErrUnsupported] when it changes the string of such a scalar, as
// [ConstructBlockScalar] names it. A line that a call adds after a scalar
// that ends a file without a final newline is such a change. To make such
// a call, a program first sets the scalar to the string that it needs. A
// block scalar that a call writes keeps the string of that call through
// the later calls.
//
// An Apply on a text whose aliases expand past the alias limit, which
// [go.jacobcolvin.com/niceyaml.WithAliasLimit] sets, fails before its
// calls run, with the error that a decode of the text gives. With the
// alias limit off, the checks of an Apply grow with the square of the
// length of a chain of `<<` merge keys, in which each mapping merges the
// one before it. On a chain of 800 such mappings, 27 KiB of text, one Set
// took 0.25 s and allocated 418 MiB. A program that edits untrusted input
// should keep the limit on.
//
// The text after the last call must also keep the limits of the Source of
// the user's text, which [go.jacobcolvin.com/niceyaml.WithByteLimit],
// [go.jacobcolvin.com/niceyaml.WithDocumentByteLimit], and
// [go.jacobcolvin.com/niceyaml.WithDepthLimit] set. The calls read the
// text without the limits, so a later call can bring the text back within
// a limit that an earlier call passed. An Apply whose last text breaks a
// limit fails with an error that matches
// [go.jacobcolvin.com/niceyaml.ErrLimit] and holds the
// [*go.jacobcolvin.com/niceyaml.LimitError] that names the limit.
//
// Apply also decodes the whole document after the last call. A text that
// the user wrote might not decode, such as one with a `<<` merge key of a
// scalar. When the edits of an Apply do not repair such a text, the Apply
// fails with the error of that decode, which does not match ErrEngine.
// Apply also parses the edited text with the parser of niceyaml and
// decodes it with go-yaml's decoder alone, as [yaml.Unmarshal] does. When
// either refuses the edited text, or go-yaml's decoder reads it otherwise
// than it read the text that the Apply found, the Apply fails with
// ErrEngine.
//
// The edited text must hold only the characters that YAML 1.2 allows in a
// text. A Set writes a Go string with another character as an escape in
// double quotes, as [Node.Set] describes. A Set or an Insert of a Go
// string that is not UTF-8 fails with [ErrValue]. A call that writes
// another character that YAML does not allow, such as a byte that is not
// UTF-8 in a key, fails with ErrEngine.
//
// Apply returns the first problem and stops there. A failed Apply leaves
// the Doc as it found it, so the Doc does not keep any of the edits of
// that Apply. A Node works only during the Apply that gave it. After that
// Apply returns, each method of the node that edits or decodes returns
// [ErrEnded], and so do [Node.Exists] and [Node.Nodes].
//
// # Errors
//
// Every problem that Apply finds in the document binds in the user's text,
// the text of the document that New took. So does every error bound in the
// document that Doc.Node returns, such as a schema error. A problem at a
// token binds at the first byte of the token in the user's text, under the
// path of the value that holds the token there. A byte order mark or a
// line break of the user's text is not a token, so a problem there binds
// at the byte.
//
// The site of a value is where a problem at the value binds. A collection
// binds at its key or its "-", and a scalar or an alias binds at its first
// token. An empty value binds past the ":" of its key or past its "-". A
// problem at a value that a call reaches through an alias or a `<<` merge
// key shows the path of that value in the user's text. No path names a
// `<<` merge entry, so a problem inside one binds under the path of the
// mapping that holds the outermost such entry.
//
// Text that an edit writes in place of the user's text stands for that
// text, so a problem there binds where a problem at the user's text binds.
// A value that a Set writes stands for the value that it replaces, and a
// renamed key stands for the old key. The key or the "-" that a Move
// writes stands for the one that held the value. The user's text does not
// hold a token for some places. A problem at such a place binds at the
// site of the nearest value above it whose token the user wrote and the
// edits kept. Such places include a value that an edit created, a field
// that the text lacks, and a place below a scalar. Its message names the
// place that the call asked for. So in "o: 0\na: 1", a Set of $.a.b.c
// fails at the 1 under $.a with "the edit sets $.a.b.c, but a holds a
// scalar".
//
// A node can lose its place to an earlier call, as a node at $.m.a does
// when a call removes $.m. A node also loses its place when an earlier
// call makes its path read another value, as [Node] describes. A call
// through such a node fails with a problem that matches [ErrDisplaced]. A
// new node from [Node.At] reads and edits that place again.
//
// An error that a caller binds by a path keeps that path as the caller
// gave it. Such errors include an error that a [Func] returns, an error of
// a decode through [Node.Decode] or Doc.Node, and a schema error that
// Doc.Node binds. The error binds at the site of the value that the path
// selects in the current text, or at the nearest value above it that the
// current text holds. So after a rename of spec to q, an error at
// $.q.price binds where the user wrote the price under spec. Where an
// alias of a reference document stops the path, the error binds at that
// alias.
//
// The details of a problem name calls, as in "v2 sets $.spec" or "v2 moves
// $.a to $.n.x". A detail names a call by the label of its Apply, what the
// call does, and the paths that the program gave the call. A problem names
// the call that wrote the token where it binds, and the call that runs. A
// detail says "from this value" where the problem binds at the site of a
// value that its call replaced. The checks after the last call do not name
// a call, but a difference from the model names the call after which the
// text first differed.
//
// [WithLabel] gives the edits of one Apply a name for its messages, such
// as the version of a migration. Without a label, a message names
// "the edit". [WithReason] gives a call a reason. [Doc.Removals] lists each
// removal with its label and its reason, and [Doc.LastApply] returns the
// label of the last Apply with each call that changed the text.
//
// The document is at fault for a refusal that its values decide, so
// [go.jacobcolvin.com/niceyaml.IsInvalid] reports true for it. Such
// refusals include a construct of the user's text that the engine does not
// edit, a Set below a scalar, and a rename to a key that exists already.
// The program is at fault for a refusal that its arguments decide, so
// IsInvalid reports false for it. Such a refusal matches [ErrUsage] for an
// argument that the method does not take. It matches [ErrValue] for a Go
// value that the engine cannot write, and [ErrProtected] for an edit of a
// protected value. A construct in the YAML of a value that a Set writes
// comes from the program too, so its [*UnsupportedError] has its InValue
// field set, and IsInvalid reports false. IsInvalid also reports false for
// a problem that matches [ErrEngine] or
// [go.jacobcolvin.com/niceyaml.ErrLimit].
//
// # Protected Values
//
// [WithProtected] protects values, such as the type fields of a manifest,
// from the Func of each Apply. A path of Apply that selects more than one
// value, such as `.*` or `..name`, passes over each protected value and
// each value inside one. A sweep of the document thus leaves the type
// fields out. A path of names and indexes alone selects a protected place,
// or a place inside one, when the place holds a value. The Func then reads
// the value, and each edit there fails. So a mistake in such a path shows
// as an error rather than as an Apply that calls its Func zero times.
//
// [WithoutProtection] lifts the protection for one Apply. A framework that
// runs the Funcs of others protects its type fields from them, and then
// writes those fields in an Apply of its own with WithoutProtection. A
// Func gets only a [Node], and an Apply that a Func calls fails with
// [ErrNested], so only the owner of the Doc can lift the protection.
//
// A protected value is a node of the text, not a path. Each Apply protects
// the node that each path reaches when the Apply starts, through any alias
// or `<<` merge key. A call fails when it changes the text of a protected
// value, removes it, renames its key, writes inside it, or sets its
// comments, through any path. A set, a move, or a removal of a value that
// holds a protected value fails too, but a rename of such a value passes.
// The error of such a call matches [ErrProtected]. A call that sets,
// renames, or removes an alias or a merge key that only reads a protected
// value leaves the value in the text, so it passes.
//
// When a path of WithProtected does not hold a value at the start of the
// Apply, the Apply protects the place that the path names then. A call
// fails when it creates a value there, through any path. No edit reaches a
// value of a reference document, so WithProtected does not guard one. For
// a path that a reference document decides, WithProtected instead protects
// the alias or the mapping whose lookup reads that document.
package edit
