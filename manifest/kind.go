package manifest

import (
	"context"
	"reflect"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/matcher"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/schema"
)

// Kind is one type of manifest, such as a MenuItem. It has one Go type,
// for its current version, and lists its versions oldest first, so the
// last version is the current one. [WithKinds] adds kinds to a registry.
//
// A Kind is a value of its own and never changes, so one Kind can join
// several registries.
//
// Create instances with [NewKind].
type Kind struct {
	// The Go type of the current version.
	typ reflect.Type
	// The function that decodes a document into a value of typ, as
	// [niceyaml.Node.Decode] does.
	decode func(ctx context.Context, n *niceyaml.Node, opts []niceyaml.DecodeOption) (any, error)
	name   string
	cfg    kindConfig
}

// NewKind creates a new [Kind] named name, whose current version decodes
// into a value of type T. The name is the name of the current version, the
// one that messages give the kind, as in "missing Cafe".
//
// Several kinds of a registry can share T. [Set.All] then yields the
// manifests of each of them, and [Set.One] and [Set.Get] panic on T.
//
// [NewRegistry] checks the kind, so a kind that contradicts itself, such
// as one that lists a version twice, fails there.
func NewKind[T any](name string, opts ...KindOption) *Kind {
	k := &Kind{
		typ:  reflect.TypeFor[T](),
		name: name,
		decode: func(ctx context.Context, n *niceyaml.Node, opts []niceyaml.DecodeOption) (any, error) {
			return n.Decode[T](ctx, opts...)
		},
	}

	for _, opt := range opts {
		opt(&k.cfg)
	}

	return k
}

// KindOption declares a part of a [Kind], such as a version.
//
// Available options:
//   - [Version]
//   - [Unversioned]
//   - [NameField]
//   - [Claim]
//   - [Required]
//   - [Singleton]
//   - [DeprecatedKind]
//   - [DecodeOptions]
type KindOption func(*kindConfig)

// kindConfig holds the parts that each [KindOption] declares.
type kindConfig struct {
	claims        []matcher.Matcher
	versions      []*versionConfig
	decodeOptions []niceyaml.DecodeOption
	// The details of [DeprecatedKind].
	details      []string
	nameField    paths.Path
	hasNameField bool
	required     bool
	singleton    bool
	deprecated   bool
}

// Version is a [KindOption] that adds the version named name to the kind,
// after the versions before it. The name is the text that the version
// field of a document holds, such as "cafe.jacobcolvin.com/v1", or "2"
// under [WithVersionOnly]. Versions compare by their place in the list,
// never by their text.
func Version(name string, opts ...VersionOption) KindOption {
	return func(c *kindConfig) {
		v := &versionConfig{name: name}

		for _, opt := range opts {
			opt(v)
		}

		c.versions = append(c.versions, v)
	}
}

// Unversioned is a [KindOption] that adds the unversioned layout of the
// kind. The layout reads the documents of the kind without a version
// field, with or without a kind field, as the Routing section of the
// package documentation describes. A format that does not version its
// kinds lists Unversioned alone on each kind.
//
// The layout takes the place of the oldest version, so it must come first
// among the versions. Unversioned takes the options of [Version] except
// [KindName] and [Migrate]. A document of the layout that writes the kind
// field thus writes the name of the kind.
func Unversioned(opts ...VersionOption) KindOption {
	return func(c *kindConfig) {
		v := &versionConfig{unversioned: true}

		for _, opt := range opts {
			opt(v)
		}

		c.versions = append(c.versions, v)
	}
}

// NameField is a [KindOption] that gives each manifest of the kind a name,
// read from the `$` path p, such as `$.metadata.name`. The path names the
// field as the current version spells it. Each manifest of the kind must
// hold a non-empty string there, and two manifests of the kind must not
// share a name. [Set.Get] finds a manifest of the kind by its name.
//
// A kind without NameField does not have names. The [Object.Name] of each
// of its manifests is empty, and a load does not check names for the kind.
// A plain settings file that an app adopts through [Unversioned] can thus
// sit beside named kinds.
//
// Kinds that keep their names at one path can share one option:
//
//	named := manifest.NameField(paths.Doc().Child("metadata", "name"))
//
//	manifest.WithKinds(
//		manifest.NewKind[Settings]("Settings", manifest.Singleton(), manifest.Unversioned()),
//		manifest.NewKind[Plugin]("Plugin", named, manifest.Version("v1")),
//		manifest.NewKind[Hook]("Hook", named, manifest.Version("v1")),
//	)
//
// The manifests of a kind might take their identity from more than one
// field. Such a kind leaves NameField off. A function of [WithCheck] then
// checks that the manifests do not repeat that identity.
func NameField(p paths.Path) KindOption {
	return func(c *kindConfig) {
		c.nameField, c.hasNameField = p, true
	}
}

// Claim is a [KindOption] that loads each document as the kind when the
// document does not have a kind field and m accepts it. A load asks the
// claims of the kinds in the order of [WithKinds], and the first that
// accepts the document wins. A matcher that returns an error fails the
// document with that error.
//
// Each Claim adds a matcher, and the kind claims each document that one of
// its matchers accepts. A load asks the matchers of a kind in the order
// given. [NewRegistry] rejects a nil matcher.
func Claim(m matcher.Matcher) KindOption {
	return func(c *kindConfig) {
		c.claims = append(c.claims, m)
	}
}

// Required is a [KindOption] that fails a load whose set does not hold a
// manifest of the kind.
func Required() KindOption {
	return func(c *kindConfig) {
		c.required = true
	}
}

// Singleton is a [KindOption] that fails a load whose set holds more than
// one manifest of the kind. [Set.One] reads the manifest of such a kind.
func Singleton() KindOption {
	return func(c *kindConfig) {
		c.singleton = true
	}
}

// DeprecatedKind is a [KindOption] that marks the whole kind deprecated. A
// load warns about each document of the kind, whatever version it
// declares, with details after the headline that niceyaml writes. The mark
// belongs to the kind, so it also covers each version that the author adds
// later. A rewrite does not clear the warning, so [NewRegistry] rejects
// the mark on a [Required] kind.
func DeprecatedKind(details ...string) KindOption {
	return func(c *kindConfig) {
		c.deprecated, c.details = true, details
	}
}

// DecodeOptions is a [KindOption] that adds options to each decode of a
// manifest of the kind. They apply after those of [WithDecodeOptions].
func DecodeOptions(opts ...niceyaml.DecodeOption) KindOption {
	return func(c *kindConfig) {
		c.decodeOptions = append(c.decodeOptions, opts...)
	}
}

// VersionOption declares a part of a version, such as its schema.
//
// Available options:
//   - [Schema]
//   - [SchemaTypeFields]
//   - [Migrate]
//   - [Deprecated]
//   - [KindName]
//   - [Written]
//   - [Loosened]
type VersionOption func(*versionConfig)

// versionConfig holds the parts that each [VersionOption] declares.
type versionConfig struct {
	schema      schema.Ref
	name        string
	kindName    string
	details     []string
	edits       []versionEdit
	unversioned bool
	hasSchema   bool
	// Whether [SchemaTypeFields] states the answer, and the answer.
	hasTypeFields     bool
	typeFieldsVisible bool
	deprecated        bool
	hasKindName       bool
	written           bool
	loosened          bool
}

// Schema is a [VersionOption] that gives the version the schema that ref
// names. A load checks each document that declares the version, or that
// passes through it on the way to the current version, against the schema.
// A version without a schema skips the check.
func Schema(ref schema.Ref) VersionOption {
	return func(c *versionConfig) {
		c.schema, c.hasSchema = ref, true
	}
}

// SchemaTypeFields is a [VersionOption] that states whether the schema of
// the version reads the type fields. With true, the check of the schema
// sees every type field as the document writes it, with the names of the
// version. With false, the check does not see any type field.
//
// Without the option, the registry reads the answer for each type field
// from the schema, as the Checks section of the package documentation
// describes. When the schema does not give the answer, a load fails each
// document that it checks against the schema, with an error that matches
// [ErrSchemaTypeField]. The option replaces that reading for the version.
// It suits a schema that reads a type field only inside a branch or behind
// a $ref to another document. It also suits a schema that the author
// cannot edit.
//
// On the layout of [Unversioned], the option states the answer for the
// kind field of each document that writes one.
//
// [NewRegistry] rejects the option on a version without [Schema].
func SchemaTypeFields(visible bool) VersionOption {
	return func(c *versionConfig) {
		c.hasTypeFields, c.typeFieldsVisible = true, visible
	}
}

// versionEdit is one edit of a version, which [Migrate] adds.
type versionEdit struct {
	fn   edit.Func
	path paths.Path
}

// Migrate is a [VersionOption] that adds an edit to the version, after the
// edits before it. The edits of a version bring a document from the
// version before it, so the oldest version must not take an edit. The edit
// calls fn once for each place that p selects, in document order, and zero
// times when p selects zero places. The path must start at `$` and must
// not hold a `~`. The Versions section of the package documentation
// describes the calls.
//
// Fn names the edit and says why the version makes it, for a program that
// reviews a rewrite with its user. [edit.Node.SetEditTitle] and
// [edit.Node.SetEditReason] set the title and the reason from the node of
// a call, so both can name what the document holds:
//
//	manifest.Migrate(spec.Child("cost"), func(_ context.Context, n *edit.Node) error {
//		n.SetEditTitle("Rename cost to price")
//		n.SetEditReason("v1 reads the price of each item from price")
//
//		return n.SetKey("price")
//	})
//
// A value that the edit removes without a reason of its own takes the
// reason of the edit. The warning about the value shows that reason.
// [Plan.Edits] returns the title and the reason of each edit that a plan
// runs. An edit that does not call fn does not have a title or a reason.
// Such an edit is one that the plan left out, one whose every place the
// plan left out, or one whose path did not select a place.
//
// The load protects the type fields with [edit.WithProtected], so an edit
// cannot change them. A path that selects more than one value, such as
// `.*` or `..name`, passes over each type field. [NewRegistry] refuses an
// edit whose path of names and indexes names a type field or a place
// inside one. Such a path can still reach a type field through an alias or
// a `<<` merge key of a document. The edit then runs there, and each
// change that fn makes there fails with an error that matches
// [edit.ErrProtected]. An edit that returns that error fails the document.
//
// A call of fn through an alias or a `<<` merge key changes the anchored
// value, for every place of the document that reads it.
// [edit.Node.Own] returns the path of the place in that value. It differs
// from [edit.Node.Path] when the path of the node leads through an alias
// or a merge key. The two paths are equal at a place in the anchored value
// itself, where every reader still reads the change.
//
// The edit runs as one [edit.Doc.Apply], whose messages name the version.
// [edit.Node.Decode] and [edit.Node.DecodeInto] in fn apply the rules of
// [WithTypeRules], the defaults among them included. Those defaults reach
// the value that Decode returns and each value that DecodeInto creates
// inside its v. The v of DecodeInto keeps what it holds, as
// [edit.Node.DecodeInto] describes. Both decodes leave out the decode
// options of the registry and the kind, which describe the current
// version. Fn should pass the ctx that it got to each decode, so the
// warnings of the decode join the warnings of the load.
func Migrate(p paths.Path, fn edit.Func) VersionOption {
	return func(c *versionConfig) {
		c.edits = append(c.edits, versionEdit{path: p, fn: fn})
	}
}

// Deprecated is a [VersionOption] that marks an older version deprecated.
// A load warns about each document that declares it, with details after
// the headline that niceyaml writes. A rewrite moves such a document off
// the version and clears the warning. [NewRegistry] rejects the mark on
// the current version, because no rewrite moves a document off it.
// [DeprecatedKind] marks the whole kind deprecated instead.
func Deprecated(details ...string) VersionOption {
	return func(c *versionConfig) {
		c.deprecated, c.details = true, details
	}
}

// KindName is a [VersionOption] that gives the name that the version used
// for its kind, where it differs from the name of the kind. A document of
// the version writes that name in its kind field.
func KindName(name string) VersionOption {
	return func(c *versionConfig) {
		c.kindName, c.hasKindName = name, true
	}
}

// Written is a [VersionOption] that marks an older version as the version
// that a rewrite writes. Without the mark, a rewrite writes the current
// version, the last version of the kind. An author marks an older version
// while users might go back to a release that does not read the current
// one. A rewrite then writes files that the older release reads. The mark
// remains on its version when the author adds a newer one. [NewRegistry]
// rejects the mark on the current version, which a rewrite writes without
// it.
func Written() VersionOption {
	return func(c *versionConfig) {
		c.written = true
	}
}

// Loosened is a [VersionOption] that marks a version whose schema admits
// more than its release did, because an edit stopped removing a value.
// [NewRegistry] rejects [Written] on such a version. It also rejects
// Loosened on the current version of a kind whose versions do not carry
// Written, when the kind lists an older version. A rewrite of such a kind
// moves each document of the older version to the current one.
func Loosened() VersionOption {
	return func(c *versionConfig) {
		c.loosened = true
	}
}
