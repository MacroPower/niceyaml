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
// The copy does not hold the comments, the quotes, or the style of the
// value, as [Node.MarshalYAML] describes. [ErrValue] lists the values that
// a Set refuses.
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
// [Node.Decode] at the alias reads the anchor. A path below such an alias
// fails with an error that matches
// [go.jacobcolvin.com/niceyaml/paths.ErrReferenceAlias] and binds at the
// alias. So does a path through a name that a `<<` merge key of such an
// alias brings in. A Func reads that value with a Decode of the alias, or
// of the mapping that holds the merge key.
//
// The reference document of such a merge key decides which names its
// mapping reads. So a rename or a removal of an entry that the mapping
// writes itself fails with an error that matches ErrReferenceAlias too. So
// does a move of the entry to another path. The error of each such call
// binds at the entry. A Set of the value of that entry passes.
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
// below it creates the mappings and the sequences above the value, as Set
// describes. Remove, SetKey, and Move at the root fail, as they fail at
// the root of any document.
//
// A Set writes the first value at the end of the text of the document,
// after its comment lines. After the first value, the Doc edits the
// document like any other. A `$` path of [WithProtected] protects the
// root, so an Apply of `$` then selects nothing, unless the Apply runs
// with [WithoutProtection].
//
// # Supported YAML
//
// The engine edits a subset of YAML 1.2, and the doc of each [Construct]
// constant describes a construct outside it. [New] refuses a document that
// holds one of these constructs, with an error that matches
// [ErrUnsupported]:
//
//   - [ConstructAliasProperties]
//   - [ConstructConvertingTag]
//   - [ConstructTagKind]
//   - [ConstructReusedAnchor]
//   - [ConstructRecursiveAlias]
//   - [ConstructKeyProperties]
//   - [ConstructAnchoredEmpty]
//   - [ConstructLineBreaks]
//
// New also refuses a byte order mark inside the document, with a problem
// that does not match ErrUnsupported.
//
// New takes a document that holds another construct, and every read passes
// there. A call that edits the document fails with ErrUnsupported when it
// reaches or makes one of these constructs:
//
//   - [ConstructKeyText]
//   - [ConstructMergeForm]
//   - [ConstructMergeKeys]
//   - [ConstructRepeatedKey]
//   - [ConstructExplicitKey]
//   - [ConstructBlockScalar]
//   - [ConstructFlowLayout]
//   - [ConstructAliasCopy]
//
// A call reaches a construct when it edits inside the construct, changes
// the keys around it, or steps through it on its path. A Remove or a Set
// that takes the whole construct does not reach it, but a Move of the
// construct does.
//
// The YAML of a value that a Set writes must not hold an anchor or an
// alias, as [ConstructValueAlias] names it. It also must not hold a merge
// key, an explicit key, or a construct that New refuses. A construct of
// ConstructKeyText or ConstructFlowLayout in it fails the Set too.
//
// The error of a refusal is an [*UnsupportedError]. It names the
// construct, says what to write instead, and holds the paths of the other
// sites of the construct.
//
// An anchored value and its aliases are one shared value. A call at the
// anchored node, through an alias, or through a `<<` merge key edits the
// shared value, so every alias and every mapping that merges it reads the
// change. [Node.Own] tells whether a node reads its place that way. A call
// at an alias itself acts on the alias, so a Set there replaces the alias,
// and a Remove there removes it.
//
// A call that takes an anchor away from its aliases fails, and the Related
// field of its error lists every alias and every merge key that reads the
// anchor. To remove an anchored value that aliases still read, a Func
// first sets each alias to the value that it reads.
//
// Reads return the values that the decode of go.jacobcolvin.com/niceyaml
// reads. That reading differs from the core schema of YAML 1.2 for some
// plain scalars, such as 010, which it reads as 8.
//
// # Transactions
//
// Each call of Apply is one transaction. The calls of its Func see the
// edits of the calls before them. Apply returns the first problem and
// stops there. A failed Apply leaves the Doc as it found it, so the Doc
// does not keep any of the edits of that Apply.
//
// A method of Node returns to the Func each problem that it finds before
// it writes. Such problems include a key that the mapping holds, a
// protected value, and a construct that the engine does not edit. The
// method leaves the Doc as it found it. The Apply fails with such a
// problem only when the Func returns it or when it matches [ErrEngine]. So
// the Func can skip the edit, make another edit instead, or make the edit
// again after it changes the text.
//
// Apply parses and checks the text that each call leaves. The method of
// the call returns nil for a problem of that check, so the problem fails
// the Apply whatever the Func returns. The problem names the call that
// made it. The reads and the calls after that call find the text before
// it.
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
// [Node.At], [Node.Nodes], [Node.Exists], [Node.Decode],
// [Node.DecodeInto], [Node.Scalar], [Node.Kind], [Node.Len],
// [Node.HeadComment], and [Node.LineComment] are reads. Nodes, Exists,
// Decode, and DecodeInto return the problem of a read that cannot answer
// to the Func. Scalar, Kind, Len, HeadComment, and LineComment answer as
// they do for a place that does not hold a value. A Func that must tell
// the two apart calls Exists first.
//
// Apply checks that the text holds the values that its calls ask for. A
// difference shows a bug in the engine or a misread of go-yaml, and it
// fails the Apply with an error that matches [ErrEngine].
//
// The whole document must also decode after the last call. A text that did
// not decode before the Apply fails the Apply unless the edits repair it.
// That error does not match ErrEngine.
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
// [go.jacobcolvin.com/niceyaml.WithDepthLimit] set. The text between two
// calls can pass them. An Apply whose last text breaks a limit fails with
// an error that matches [go.jacobcolvin.com/niceyaml.ErrLimit] and holds
// the [*go.jacobcolvin.com/niceyaml.LimitError] that names the limit.
//
// # Errors
//
// Every problem that Apply finds in the document binds in the user's text,
// the text of the document that New took. So does every error bound in the
// document that Doc.Node returns, such as a schema error. A problem that
// the engine finds shows the path that its place has in the user's text.
//
// Text that an edit writes stands for the user's text that it replaces. So
// a problem at a value that a Set wrote binds at the old value. A problem
// at a key that a rename or a Move wrote binds at the old key. The user's
// text does not hold some places, such as a value that an edit created or
// a field that the text lacks. A problem there binds at the nearest value
// above it that the user wrote and the edits kept. Its message names the
// place that the call asked for. So in "o: 0\na: 1", a Set of $.a.b.c
// fails at the 1 under $.a with "the edit sets $.a.b.c, but a holds a
// scalar".
//
// An error that a caller binds by a path keeps that path as the caller
// gave it. Such errors include an error that a [Func] returns, an error of
// a decode through [Node.Decode] or Doc.Node, and a schema error that
// Doc.Node binds. So after a rename of spec to q, an error at $.q.price
// binds where the user wrote the price under spec.
//
// The details of a problem name the call that runs and the call that wrote
// the value where the problem binds, as in "v2 sets $.spec". [WithLabel]
// gives the name of the edits, such as the version of a migration. Without
// a label, a message names "the edit".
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
// Each Apply protects the node of the text that each path of WithProtected
// reaches when the Apply starts, also through an alias or a `<<` merge
// key. A call fails when it changes the text of a protected value, removes
// it, renames its key, writes inside it, or sets its comments, through any
// path. A set, a move, or a removal of a value that holds a protected
// value fails too, but a rename of such a value passes. When a path does
// not hold a value at the start of the Apply, a call fails when it creates
// a value there. The error of each such call matches [ErrProtected].
//
// No edit reaches a value of a reference document. For a path into such a
// document, WithProtected instead protects the alias or the mapping that
// reads the document.
package edit
