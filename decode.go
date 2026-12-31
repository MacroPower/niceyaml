package niceyaml

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/datapath"
	"go.jacobcolvin.com/niceyaml/internal/decodetree"
	"go.jacobcolvin.com/niceyaml/internal/lineend"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/internal/multierr"
	"go.jacobcolvin.com/niceyaml/internal/pathindex"
	"go.jacobcolvin.com/niceyaml/internal/rejection"
	"go.jacobcolvin.com/niceyaml/internal/taggedscalar"
	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
)

// DecodeOption configures [Node.Decode], [Node.DecodeInto],
// [Node.DecodeAt], and [Node.DecodeIfPresent]. It also configures
// [Source.Decode] and [Source.DecodeInto], which decode the one document of
// a Source. [Node.SelfValidate], [Source.SelfValidate], and
// [SelfValidateValue] take the options too. Each of these three reads only
// the functions of [WithValueCheck] and [WithNodeCheck], the types that
// [WithSelfValidationOf] turns off, and the options that say how a value
// decodes. The comments of Node.SelfValidate and SelfValidateValue list the
// options that each of them reads.
//
// Available options:
//   - [WithValidator]
//   - [WithSelfValidation]
//   - [WithSelfValidationOf]
//   - [WithValueCheck]
//   - [WithNodeCheck]
//   - [WithUnknownFields]
//   - [WithAllowedFieldPrefixes]
//   - [WithAllowedFields]
//   - [OverrideTypeRules]
//   - [WithYAMLOrderedMaps]
//   - [DecodeOptions]
//
// An option reaches only the call that gets it, so a [Validator] that
// decodes the [Node] it gets passes options of its own. A setting that
// describes the documents, such as [WithReferences] or [WithAliasLimit],
// belongs to the [Source], as the Decoding section of the package
// documentation describes. A Source also gives every decode of its
// documents the rules of [WithTypeRules], and those of [OverrideTypeRules]
// in the call apply over them.
type DecodeOption func(*decodeConfig)

// decodeConfig holds the settings a [DecodeOption] configures. Its zero
// value holds the defaults.
type decodeConfig struct {
	// The function that [TypeDefaults] gives each type.
	defaults             defaultFuncs
	validators           []Validator
	allowedFieldPrefixes []string
	// The functions from [WithValueCheck] and [WithNodeCheck], in the
	// order given.
	checks []valueCheck
	// The paths of the keys that [WithAllowedFields] admits.
	knownKeys []paths.Path
	// The types whose Validate and ValidateContext methods
	// [WithSelfValidationOf] turns off.
	methodsOff []reflect.Type
	// The types that the options give an unmarshaler, which the go-yaml
	// decoder does not call on its own.
	unmarshalers       unmarshaler.Options
	unknownFields      UnknownFieldsMode
	skipSelfValidation bool
	orderedMaps        bool
}

// valueCheck is a function from [WithValueCheck] or [WithNodeCheck] for
// the values of one type. Its run function takes the [*Node] of the value
// and a pointer to the value. A function from WithValueCheck does not read
// the Node, so node is false for it, and the walk passes it nil.
type valueCheck struct {
	typ  reflect.Type
	run  func(ctx context.Context, n *Node, v reflect.Value) error
	node bool
}

// newDecodeConfig returns the settings of a decode of a document of s. It
// starts from the defaults, applies the rules of [WithTypeRules] on s over
// them, and then applies opts, each in order. A nil s stands for a value
// without a document, and it does not add a rule. The result does not
// share anything with another decode.
func newDecodeConfig(s *Source, opts []DecodeOption) decodeConfig {
	var cfg decodeConfig

	if s != nil {
		for _, r := range s.typeRules {
			r.applyTo(&cfg)
		}
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	return cfg
}

// WithValidator is a [DecodeOption] that validates the document with dv
// before the decode. A validation error ends the decode before the decoder
// runs. The decode then does not call any Validate or ValidateContext
// method. So the warnings of those methods do not reach the [Warnings]
// collector of the context.
//
// Each WithValidator option adds a validator. The decode runs them as
// [ChainValidator] runs them, so it runs them in the order given and stops
// at the first that fails. A caller that wants every failure of several
// validators gives one option a [MultiValidator]. The decode presumes the
// document at fault for each error of a validator that does not declare
// anything, as [Validator] describes.
//
// The decode runs the check of [Node.CheckAliasLimit] before the
// validators, and the validators do not run when that check fails. In a
// decode into a type that reads text, the count of the text that the
// aliases write out runs after the validators, as the Decoding section of
// the package documentation describes.
//
// A [go.jacobcolvin.com/niceyaml/schema.Schema] checks the document
// against one JSON schema, and a
// [go.jacobcolvin.com/niceyaml/schema.Registry] against the schema it
// picks for the document:
//
//	config, err := doc.Decode[Config](ctx, niceyaml.WithValidator(reg))
//
// WithValidator panics if dv is nil, including a dv that holds a nil
// pointer or func, such as the nil schema that a dropped error leaves
// behind. A program that loads a schema only on some condition passes the
// Validator from [NoValidator] where it does not have one.
//
// An empty document validates as any other does. Wrap a validator in
// [SkipEmpty] to pass an empty document, so the decode returns the zero
// value.
//
// [Node.SelfValidate], [Source.SelfValidate], and [SelfValidateValue] do
// not run validators, so they ignore WithValidator.
func WithValidator(dv Validator) DecodeOption {
	mustValidator("WithValidator", dv)

	return func(c *decodeConfig) {
		c.validators = append(c.validators, dv)
	}
}

// WithSelfValidation is a [DecodeOption] that sets whether the decode runs
// the self-validation walk on the decoded value. The walk calls the
// Validate method of each [SelfValidator] in the value, the
// ValidateContext method of each [SelfValidatorContext], and the functions
// from [WithValueCheck] and [WithNodeCheck]. The default is true.
// Validators given with [WithValidator] run either way.
// [Node.SelfValidate] and [Source.SelfValidate] run the walk whatever the
// option says, so a caller that turns it off for the decode validates the
// value later. That later call runs only the functions of WithValueCheck
// and WithNodeCheck it gets, so the caller passes them again.
// [WithSelfValidationOf] turns off the methods of one type and keeps the
// rest of the walk.
func WithSelfValidation(enabled bool) DecodeOption {
	return func(c *decodeConfig) {
		c.skipSelfValidation = !enabled
	}
}

// WithSelfValidationOf is a [DecodeOption] that sets whether the
// self-validation walk calls the Validate method of [SelfValidator] and
// the ValidateContext method of [SelfValidatorContext] on each value of
// type T. The default is true. The walk calls those methods on every type
// that declares one, including a type of another module. The method of
// such a type can serve another purpose, such as a check that must run
// after the program provisions the value. A caller turns such a type off:
//
//	cfg, err := src.Decode[Config](ctx, niceyaml.WithSelfValidationOf[vendor.Client](false))
//
// With false, the walk still validates the values below each value of type
// T. It also still runs the functions of [WithValueCheck] and
// [WithNodeCheck] for T. A caller thus replaces the method with a function
// of its own. That function can call the method itself and wrap its error
// in [Unchecked]. The error then does not count as a fault of the
// document:
//
//	client := niceyaml.WithValueCheck(func(ctx context.Context, c *vendor.Client) error {
//		c.Provision()
//
//		err := c.Validate()
//		if err != nil {
//			return niceyaml.Unchecked(err)
//		}
//
//		return nil
//	})
//
// T matches by its exact type, as it does for WithValueCheck. So the
// option covers a value of type T and a value that a field of type *T
// points to. The last WithSelfValidationOf for T in the call sets the
// value. [WithSelfValidation] set to false turns the whole walk off,
// whatever this option says. [Node.SelfValidate], [Source.SelfValidate],
// and [SelfValidateValue] read this option too.
//
// WithSelfValidationOf panics for a pointer or interface T, because the
// walk never validates a value of such a type.
func WithSelfValidationOf[T any](enabled bool) DecodeOption {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
		panic(fmt.Sprintf(
			"niceyaml.WithSelfValidationOf: %v is a pointer or interface type, which the walk never validates", t,
		))
	}

	return func(c *decodeConfig) {
		off := slices.DeleteFunc(slices.Clone(c.methodsOff), func(o reflect.Type) bool {
			return o == t
		})

		if !enabled {
			off = append(off, t)
		}

		c.methodsOff = off
	}
}

// WithValueCheck is a [DecodeOption] that checks every value of type T in
// the decoded value with fn. It suits a rule that applies to one call, and
// a check of a type the program cannot give a Validate method, such as one
// of another package. A type that the program owns and whose check needs
// the context of the call implements [SelfValidatorContext] instead, so
// every decode runs that check:
//
//	allowed := niceyaml.WithValueCheck(func(ctx context.Context, p *netip.Prefix) error {
//		ok, err := tenant.Allows(ctx, *p)
//		if err != nil {
//			return niceyaml.Unchecked(err)
//		}
//
//		if !ok {
//			return niceyaml.NewError("prefix not allowed")
//		}
//
//		return nil
//	})
//
// The self-validation walk calls fn on a value after the values below it
// and after its own Validate or ValidateContext method, whatever they
// return. The Validation section of the package documentation describes
// that order. Each WithValueCheck adds a function. For one value, the walk
// runs every function for its type in the order given and reports the
// failure of each. A linter thus gives each independent rule its own
// WithValueCheck.
//
// An fn that reads state that another check guarantees guards it itself.
// For example, it returns nil when a field it depends on is empty. It can
// also call the Validate method of the value first and return nil when
// [HasErrors] reports an error in the result. The result of a Validate that
// only warns is not nil. A guard that tests it against nil thus skips fn on
// every value that only warns. For a type that implements
// [SelfValidatorContext], the guard calls ValidateContext with the ctx of
// fn in place of Validate.
//
// T matches by its exact type, so a check of string skips a value of a type
// such as `type Name string`. A field of type *T reaches fn through the
// value it points to, and a nil pointer skips fn.
//
// The `@` paths of an error from fn read from the value. The walk puts
// them under the path of the value, as it does for a Validate method. It
// places each warning that fn hands to its context the same way, such as
// one from [SelfValidateValue] or
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue]. The walk also
// presumes the document at fault for an error from fn that does not
// declare a fault, a plain I/O error included, as it does for a Validate
// method. A check thus keeps its faults when it moves from a Validate
// method to fn. A check that can fail for reasons outside the document
// returns the error of such a failure inside [Unchecked], as the lookup in
// the example does.
//
// Only the context of the call stops the walk. An fn that holds a deadline
// of its own can return an error that matches [context.DeadlineExceeded]
// when the context of the call is still live. The walk reports that error
// at the value and checks the values that remain. The Cancellation section
// of the package documentation describes both cases.
//
// The walk does not presume the document at fault for a result of fn that
// matches [context.Canceled] or [context.DeadlineExceeded]. A join with
// one such branch matches as a whole, so the walk does not presume a fault
// for any problem of that join. An fn that returns other problems beside a
// timeout should declare each of them with [NewError] or [Invalid].
//
// A struct field the document leaves out reaches fn as its zero value. A
// map key, a map value, and a value inside an interface reach fn as a
// pointer to a copy, so fn must not change v.
//
// The walk runs the functions one at a time, and only after the validators
// and the decoder accept the document. A program that wants to run the I/O
// of its checks in parallel thus runs those checks itself after Decode
// returns. A decode with [WithSelfValidation] off does not run any
// function, and a later [Node.SelfValidate] runs only the functions it
// gets. A call that gets one [DecodeOptions] value twice runs each of its
// functions twice.
//
// The walk returns a panic in fn as an error that holds a [PanicError],
// bound at the value. WithValueCheck panics for a pointer or interface T,
// because the walk never checks a value of such a type. It also panics if
// fn is nil.
func WithValueCheck[T any](fn func(ctx context.Context, v *T) error) DecodeOption {
	if fn == nil {
		return addCheck[T]("WithValueCheck", false, nil)
	}

	return addCheck("WithValueCheck", false, func(ctx context.Context, _ *Node, v *T) error {
		return fn(ctx, v)
	})
}

// WithNodeCheck is a [DecodeOption] that checks every value of type T in
// the decoded value with fn, as [WithValueCheck] does. It hands fn the
// [*Node] of the value beside the value. A check that needs to know which
// file or which layer set a value reads it from n. For example, a path
// that resolves beside the file that sets it reads the directory from the
// origin of its Node. Each value of a merged [Source] then resolves in the
// directory of its own layer. The origin names a file in its [Node.FS]
// when it has a file system, and a file on disk when it does not. The
// check skips a value that a reference document sets, because that value
// does not have a layer:
//
//	exists := niceyaml.WithNodeCheck(func(ctx context.Context, n *niceyaml.Node, f *File) error {
//		if n == nil || *f == "" {
//			return nil
//		}
//
//		origin, err := n.Origin()
//		if errors.Is(err, paths.ErrAlias) {
//			return nil
//		}
//
//		if err != nil {
//			return err
//		}
//
//		if fsys := origin.FS(); fsys != nil {
//			_, err = fs.Stat(fsys, path.Join(path.Dir(origin.FilePath()), string(*f)))
//		} else {
//			_, err = os.Stat(filepath.Join(filepath.Dir(origin.FilePath()), string(*f)))
//		}
//
//		if err != nil {
//			return niceyaml.Unchecked(err)
//		}
//
//		return nil
//	})
//
// The functions of WithNodeCheck and WithValueCheck share one list. The
// walk runs every function for the type of a value in the order given,
// whichever option added it. Everything else that WithValueCheck describes
// holds for fn too. For example, T matches by its exact type, and the walk
// places the errors and the warnings of fn under the path of the value.
// The rules that the package documentation gives for the order, the type
// match, the errors, and the warnings of the functions of WithValueCheck
// cover the functions of WithNodeCheck too.
//
// The Node n is the one that [Node.At] gives for the path of the value
// below the Node that the walk validates. A map key gets the Node at the
// path of its entry with a `~` after it. A value that a field tagged
// `yaml:",inline,alias"` read from an anchor gets the Node of the value in
// the anchor. On a merged Source, n reads the merged document, so fn calls
// [Node.Origin] to learn the layer that set the value.
//
// A layer can read a value through an alias to a reference document of
// [WithReferences], or bring one in with a `<<` merge key from such a
// document. The merged document holds that value, so fn gets a Node for
// it. The value does not come from the file of any layer, so Origin
// returns an error that wraps [go.jacobcolvin.com/niceyaml/paths.ErrAlias]
// for it. A function that returns that error fails the decode of a valid
// document. A function that does not need a layer for such a value returns
// nil for it, as the example does.
//
// The walk passes a nil n when the document does not hold the value at its
// path, so fn must handle a nil n. The walk passes a nil n in these cases:
//
//   - The walk runs under [SelfValidateValue], which does not have a
//     document.
//   - The value is a struct field that the document leaves out, such as
//     one that a function of [TypeDefaults] fills.
//   - The value lies below a value that decodes itself, through its own
//     unmarshaler method or a [CustomUnmarshaler] function. The value that
//     decodes itself gets its Node.
//   - The value lies below a map entry whose path names the entries of
//     several keys, as [ErrAmbiguousPath] describes.
//   - Node.At fails for the path of the value, such as a path below an
//     alias to a reference document in a Source that is not merged. It
//     fails for every path of a document that did not parse.
//
// The walk returns a panic in fn as an error that holds a [PanicError],
// bound at the value. WithNodeCheck panics for a pointer or interface T,
// because the walk never checks a value of such a type. It also panics if
// fn is nil.
func WithNodeCheck[T any](fn func(ctx context.Context, n *Node, v *T) error) DecodeOption {
	return addCheck("WithNodeCheck", true, fn)
}

// addCheck returns the [DecodeOption] that the function name returns for
// fn, which reads its [*Node] when node is true. It panics for a pointer
// or interface T and for a nil fn.
func addCheck[T any](name string, node bool, fn func(ctx context.Context, n *Node, v *T) error) DecodeOption {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
		panic(fmt.Sprintf("niceyaml.%s: %v is a pointer or interface type, which the walk never checks", name, t))
	}

	if fn == nil {
		panic(fmt.Sprintf("niceyaml.%s: fn is nil", name))
	}

	return func(c *decodeConfig) {
		run := func(ctx context.Context, n *Node, p reflect.Value) error {
			v, _ := reflect.TypeAssert[*T](p)

			return fn(ctx, n, v)
		}

		c.checks = append(c.checks, valueCheck{typ: t, node: node, run: run})
	}
}

// UnknownFieldsMode sets what a decode does with each unknown field, which
// is a mapping key that does not have a field in the target struct.
// [WithUnknownFields] takes one. Its text is "ignore", "warn", or
// "reject", so a program reads a flag into one with [flag.TextVar]. A
// decode under "warn" fails without a [Warnings] collector on its context,
// so the program puts one there and prints what it collects:
//
//	mode := niceyaml.UnknownFieldsReject
//	flag.TextVar(&mode, "unknown-fields", mode, "ignore, warn, or reject unknown fields")
//	flag.Parse()
//
//	warnings := niceyaml.NewWarnings()
//
//	cfg, err := src.Decode[Config](warnings.Context(ctx), niceyaml.WithUnknownFields(mode))
//	if err != nil {
//		return warnings.Report(err)
//	}
//
//	if w := warnings.Err(); w != nil {
//		log.Print(niceyaml.FormatError(w))
//	}
type UnknownFieldsMode int

const (
	// UnknownFieldsIgnore skips each unknown field. It is the default.
	UnknownFieldsIgnore UnknownFieldsMode = iota
	// UnknownFieldsWarn decodes as [UnknownFieldsIgnore] does, and it
	// hands each unknown field to the [Warnings] collector of the context
	// as a warning. A decode whose context does not carry a collector
	// fails with an error that wraps [ErrNoWarnings].
	UnknownFieldsWarn
	// UnknownFieldsReject fails the decode with an error for each unknown
	// field.
	UnknownFieldsReject
)

// String returns the name of m: "ignore", "warn", or "reject". For a value
// that is not one of the [UnknownFieldsMode] constants, it returns the
// value in the form "UnknownFieldsMode(3)".
func (m UnknownFieldsMode) String() string {
	switch m {
	case UnknownFieldsIgnore:
		return "ignore"
	case UnknownFieldsWarn:
		return "warn"
	case UnknownFieldsReject:
		return "reject"
	default:
		return "UnknownFieldsMode(" + strconv.Itoa(int(m)) + ")"
	}
}

// MarshalText implements [encoding.TextMarshaler]. The text is the name
// that [UnknownFieldsMode.String] returns. For a value that is not one of
// the UnknownFieldsMode constants, MarshalText returns an error that wraps
// [ErrUnknownFieldsMode].
func (m UnknownFieldsMode) MarshalText() ([]byte, error) {
	if m < UnknownFieldsIgnore || m > UnknownFieldsReject {
		return nil, fmt.Errorf("%w: %v", ErrUnknownFieldsMode, m)
	}

	return []byte(m.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler]. It reads the name
// of a mode, "ignore", "warn", or "reject", as [UnknownFieldsMode.String]
// writes it. For any other text, it returns an error that wraps
// [ErrUnknownFieldsMode] and leaves m as it was.
func (m *UnknownFieldsMode) UnmarshalText(text []byte) error {
	for mode := UnknownFieldsIgnore; mode <= UnknownFieldsReject; mode++ {
		if string(text) == mode.String() {
			*m = mode

			return nil
		}
	}

	return fmt.Errorf("%w: %q, want ignore, warn, or reject", ErrUnknownFieldsMode, text)
}

// WithUnknownFields is a [DecodeOption] that sets what the decode does
// with each unknown field, as [UnknownFieldsMode] describes. The default
// is [UnknownFieldsIgnore]. WithUnknownFields panics for a mode that is
// not one of the UnknownFieldsMode constants.
//
// Under [UnknownFieldsReject], a decode that fails reports every unknown
// field that the document holds, in the order of the source. Each one sits
// at the path of its key and matches [ErrUnknownField] beside [ErrDecode]:
//
//	cfg.yaml: 2 unknown fields
//	cfg.yaml:3:1: $.replicsa~: unknown field "replicsa"
//	cfg.yaml:7:5: $.servers[0].prot~: unknown field "prot"
//
// The fields join the other problems of the decode, as the Decoding
// section of the package documentation describes, and [errors.As] finds
// the [yaml.UnknownFieldError] of each.
//
// A key inside an anchor that several aliases or `<<` merge keys read is
// an unknown field once for each use. Each error or warning for that key
// has the path of its use, at the position of the key in the anchor. Under
// both modes, a key that three aliases read thus gives three errors or
// warnings.
//
// A field tagged `yaml:",inline,alias"` reads the anchor that a `<<` merge
// key names, so the type of the field decides which keys of that anchor are
// unknown fields. The field does not read the keys of the mapping that
// holds the merge key. Such a key is an unknown field when no field beside
// the inline field declares it.
//
// Under [UnknownFieldsWarn], the decoder fills the value as it does under
// UnknownFieldsIgnore. The decode then hands the same fields to the
// [Warnings] collector of ctx, whether the decoder accepts the document or
// not. The self-validation walk still runs. Each warning matches
// ErrUnknownField and ErrDecode, as each error under UnknownFieldsReject
// does:
//
//	warnings := niceyaml.NewWarnings()
//
//	cfg, err := doc.Decode[Config](warnings.Context(ctx), niceyaml.WithUnknownFields(niceyaml.UnknownFieldsWarn))
//
// Under UnknownFieldsWarn, a decode whose context does not carry a
// [Warnings] collector returns an error that wraps [ErrNoWarnings] before
// anything runs. The error comes inside [Unchecked], because the mistake
// lies in the program and not in the document. A hook of a call, such as a
// [Validator], gets a context that carries a collector, so a decode inside
// it passes the check.
//
// Under UnknownFieldsReject, the decoder rejects each unknown field. Under
// UnknownFieldsWarn, the decoder finds the same fields as it decodes and
// hands them to the collector in place of failing, even when the rest of
// the document fails. The decode thus calls each unmarshaler the same
// number of times in both modes. A callback of an unmarshaler does not
// fail for an unknown field under UnknownFieldsWarn, and the decoder warns
// of each such field. When a call of the callback fails for another reason,
// the decoder warns of the fields of that call only when the unmarshaler
// returns one of two errors. One is the error of that call, unchanged. The
// other is the go-yaml error of the one problem in it, as [errors.As] finds
// it. An unmarshaler that drops the error might read the value another way.
//
// UnknownFieldsWarn and UnknownFieldsReject differ beyond the severity of
// the fields. Under UnknownFieldsReject, a decode with an unknown field
// fails, so the Validate and ValidateContext methods of the value do not
// run. Under UnknownFieldsWarn, they run when the decoder accepts the rest
// of the document.
//
// The decoder checks the fields of a value that decodes itself only where
// the unmarshaler of that value decodes them through the callback of the
// decoder. One such unmarshaler is an UnmarshalYAML method or a function of
// [CustomUnmarshaler] that decodes into a second type with the same fields.
// An unmarshaler can call the callback several times, and each call checks
// the fields of its own target. So an unmarshaler that first decodes into a
// struct with only one of the keys gives an unknown field for each other
// key. An unmarshaler that reads one key ahead of the full decode decodes
// into a map[string]any instead, because a map does not have unknown
// fields.
//
// A key of a reference document binds at the alias or the `<<` merge key
// that led the decoder to the key, as the References section of the
// package documentation describes. The decoder reads the last entry of a
// key that a mapping writes itself, and that entry wins over every key
// that a merge key brings in. Of the keys that merge keys bring in, the
// one of the earliest merge key and of its earliest source wins. So
// neither mode reports an entry that another entry of its key replaces,
// such as one that a merge key brings in beside an entry of the mapping.
//
// A decode that a [Validator] fails does not reach the decoder, so it does
// not report any unknown field. Neither UnknownFieldsWarn nor
// UnknownFieldsReject reports these keys:
//
//   - A key under a prefix that [WithAllowedFieldPrefixes] allows.
//   - A key at a path that [WithAllowedFields] admits.
//   - A key below a field of an interface type.
//   - A key in a mapping whose `<<` merge key the decoder refuses.
//
// A field reads only a key that reads as a string. A key of another kind,
// such as an integer, a boolean, or a null, is thus an unknown field, even
// where a field has the text of the key as its name. The other keys of the
// mapping set their fields as they do without such a key. An entry of the
// mapping does not replace a merged entry with an equal key when the keys
// are collections, binary data, NaNs, or `!!timestamp` values with a zone
// offset. Both modes then report both entries.
//
// A map that a struct holds inline takes every key of the mapping,
// including the keys that other fields of the struct read. The struct thus
// does not have an unknown field. A struct that decodes itself still
// decides for its own fields, because its UnmarshalYAML method might not
// read the map. The decoder checks the fields of each member of an inline
// map, as it checks those of any other value.
//
// A struct that decodes itself decides for its own fields. When an
// UnmarshalYAML method or a function of [CustomUnmarshaler] decodes into a
// second type with the same fields, the decoder checks those fields. When a
// method parses the text itself, the decoder does not check them.
//
// A field tagged `yaml:",inline"` whose type decodes itself reads the
// mapping of the struct that holds it. So the unmarshaler, or the function
// of a [CustomUnmarshaler], decides which keys of that mapping the field
// reads. When it decodes into a struct through the callback, a key that
// neither that struct nor another field declares is an unknown field, even
// when the unmarshaler also decodes into a map. The callback does not fail
// for such a key, because the decoder checks the keys after the
// unmarshaler returns. When the unmarshaler decodes into more than one
// struct, the field reads each key that one of those structs declares.
// When it does not decode into a struct, such as when it decodes only into
// a map or parses the text itself, the field reads every key. The mapping
// then does not have an unknown field.
//
// A decode does not call a function from [yaml.RegisterCustomUnmarshaler].
// So it checks the fields of a type that such a function decodes, as it
// checks those of any other type. Give the function to [CustomUnmarshaler]
// instead.
func WithUnknownFields(mode UnknownFieldsMode) DecodeOption {
	if mode < UnknownFieldsIgnore || mode > UnknownFieldsReject {
		panic(fmt.Sprintf("niceyaml.WithUnknownFields: %v is not one of the UnknownFieldsMode constants", mode))
	}

	return func(c *decodeConfig) {
		c.unknownFields = mode
	}
}

// WithAllowedFieldPrefixes is a [DecodeOption] that lets a mapping hold a
// key without a field when the key starts with one of prefixes, even under
// [UnknownFieldsReject] or [UnknownFieldsWarn]. Such keys include the `x-`
// keys that a format reserves for extensions:
//
//	spec, err := doc.Decode[Spec](ctx,
//		niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
//		niceyaml.WithAllowedFieldPrefixes("x-"),
//	)
//
// Each WithAllowedFieldPrefixes adds to the prefixes given before it. An
// empty prefix allows every key. The option does not change a decode under
// [UnknownFieldsIgnore].
func WithAllowedFieldPrefixes(prefixes ...string) DecodeOption {
	return func(c *decodeConfig) {
		c.allowedFieldPrefixes = append(c.allowedFieldPrefixes, prefixes...)
	}
}

// WithAllowedFields is a [DecodeOption] that lets the document hold the
// key at each of keys, even under [UnknownFieldsReject] or
// [UnknownFieldsWarn]. A loader that picks the Go type from a field such
// as "type" or "kind" admits that field. The decode still rejects a key of
// the same name that a nested mapping writes:
//
//	s3, err := doc.Decode[S3](ctx,
//		niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
//		niceyaml.WithAllowedFields(paths.Current().Child("type")),
//	)
//
// Each key names an entry by the path of its value, such as `$.type`, or
// by the path of its key, such as `$.type~`. A `$` path reads from the
// root of the document. An `@` path reads from the node that the decode
// reads, so it suits a decode with [Node.DecodeAt] or on a [Node] from
// [Node.At]. A path with a `[*]`, `.*`, `..name`, or `..*` selector admits
// the key of every entry that it selects. A path admits a key only when it
// selects an entry below the node that the decode reads.
// [WithAllowedFieldPrefixes] instead admits a name at any depth.
//
// The decode admits each key where the document writes it. A path that
// reaches its entry through an alias or a `<<` merge key finds the key in
// the anchored mapping. The decode admits that key at the anchor and at
// every alias and merge key that reads the anchor. With `$.nested.type`
// admitted, the decode thus also accepts the key at `$.base.type` here:
//
//	base: &b
//	  type: x
//	nested: *b
//
// A path whose mapping writes the key itself finds that key, so a `<<`
// merge key in that mapping does not admit the key of its anchor. The
// decode does not admit a key of a reference document from
// [WithReferences], even one that an alias of the document reads.
//
// The decode reads each admitted key where the document writes it. A field
// of a struct, a map, or an interface that takes the key gets its value,
// and each other read of the key accepts it. In the document shown, a type
// of base with a type field thus gets the value of the key, and a type of
// nested without one accepts the key.
//
// A struct can hold inline a field of a type other than a struct, such as
// a map, directly or through inline structs. That field takes every key of
// the mapping, so it holds an admitted key under every
// [UnknownFieldsMode]. An inline field that reads an anchor, as a
// `yaml:",inline,alias"` tag sets, does not take the keys of the mapping.
//
// A value that decodes itself, such as one with an UnmarshalYAML method,
// sees each admitted key below it. The callback of such a method admits the
// key too, and so does the decode function that a [CustomUnmarshaler]
// function gets. A value of a node type of the go-yaml ast package gets the
// node of the document with the key in it. A [Validator] of the decode sees
// each key too.
//
// Each WithAllowedFields adds to the keys given before it. The option does
// not change a decode under [UnknownFieldsIgnore].
func WithAllowedFields(keys ...paths.Path) DecodeOption {
	keys = slices.Clone(keys)

	return func(c *decodeConfig) {
		c.knownKeys = append(c.knownKeys, keys...)
	}
}

// TypeRule sets how a decode reads the values of a type of the program.
// [CustomUnmarshaler] gives one type a function that reads its YAML.
// [TypeDefaults] gives one type a function that sets the value a decode
// starts from. [JSONUnmarshalers] turns the UnmarshalJSON methods of the
// types on or off.
//
// A program gives its rules to the [Source] with [WithTypeRules], so every
// decode of the documents applies them. A call applies its own over them
// with [OverrideTypeRules]. A Source from [NewSourceFromLayers] takes them
// with [MergeTypeRules]. Each place takes the same value. In the example,
// a Source takes cidr with WithTypeRules, and one call on a document of
// another Source takes it with OverrideTypeRules:
//
//	cidr := niceyaml.CustomUnmarshaler(decodeCIDR)
//
//	source, err := niceyaml.NewSourceFromFile(path, niceyaml.WithTypeRules(cidr))
//	nets, err := doc.Decode[[]net.IPNet](ctx, niceyaml.OverrideTypeRules(cidr))
//
// A decode applies its rules in order, those of the Source first. A
// function for a type replaces the function of the same kind that an
// earlier TypeRule gave that type, and a nil function removes it. The last
// JSONUnmarshalers applies. The zero TypeRule does not change anything.
//
// Create instances with [CustomUnmarshaler], [TypeDefaults], or
// [JSONUnmarshalers].
type TypeRule struct {
	// Sets the rule in the settings of a decode, or nil for the zero
	// TypeRule.
	apply func(*decodeConfig)
}

// applyTo sets the rule of r in c.
func (r TypeRule) applyTo(c *decodeConfig) {
	if r.apply != nil {
		r.apply(c)
	}
}

// typeRulesConfig returns the settings that rules give a decode when it
// applies them, in order, to the zero settings.
func typeRulesConfig(rules []TypeRule) decodeConfig {
	var cfg decodeConfig

	for _, r := range rules {
		r.applyTo(&cfg)
	}

	return cfg
}

// CustomUnmarshaler creates a new [TypeRule] that decodes every value of
// type T with fn, for a type the program cannot give an UnmarshalYAML
// method, such as one of another package. The decoder calls fn in place of
// decoding the fields, elements, or entries of T, and ahead of any
// unmarshaler method T has. A field of type *T decodes through fn too. The
// cidr TypeRule decodes a [net.IPNet] from its CIDR text:
//
//	cidr := niceyaml.CustomUnmarshaler(func(ctx context.Context, n *net.IPNet, decode func(any) error) error {
//		var s string
//		if err := decode(&s); err != nil {
//			return err
//		}
//
//		_, parsed, err := net.ParseCIDR(s)
//		if err != nil {
//			return err
//		}
//
//		*n = *parsed
//
//		return nil
//	})
//
// The decoder calls fn at a null under an anchor or a tag, and for a null
// key of type T in a map. A tag without a value, such as "!t", is such a
// null. An alias of an anchored null gets the value that fn sets too,
// whichever other places read the anchor. A tag that refuses a null, such
// as "!!int", fails the decode before fn runs. The decoder does not call fn
// at any other null, such as an alias inside its own anchor. A *T is nil
// there, and the Decoding section of the package documentation describes
// the value of a T. These rules hold at the root of a decode and at each
// place below it. The decoder calls an unmarshaler method of a type, such
// as UnmarshalYAML, at the same nulls.
//
// The function gets the context of the decode and a decode function. The
// decode function is the callback that an UnmarshalYAML method gets, so it
// reads the value as such a method does. It decodes the value with the type
// rules of the [Source], defaults included, and the options of the decode.
// It does not run a [Validator]. It reads an alias as the content of its
// anchor, and the rules for a null hold at each place below the value too.
// For a field tagged `yaml:",inline"`, the value is the whole mapping of
// the struct that holds the field, as [WithUnknownFields] describes.
//
// A decode into a pointer to T calls fn again, so the decode function
// returns an error for such a target. A function that decodes T by its
// fields decodes into a second type with those fields, such as
// `type fields T`. A function that needs the YAML text of the value decodes
// into a [yaml.RawMessage]. The Limits section of the package documentation
// describes the bounds on that text. A function that reads one key ahead of
// the full decode reads it into a map[string]any, because a map does not
// have unknown fields. The [WithUnknownFields] option otherwise reports
// each key that a smaller struct does not declare.
//
// The decode function shares the state of the decoder. So fn must not call
// it from several goroutines, or after fn returns. The value that it
// decodes can share maps, slices, and pointer targets with other places of
// the document, as the Defaults section of the package documentation
// describes. So fn copies what it changes in place.
//
// The error of the decode function matches [ErrDecode] and the label of its
// problem, such as [ErrWrongKind]. A function can thus decode into a second
// type after ErrWrongKind. The exception is the error of a bound on the text
// of aliases, which matches [ErrLimit] and not ErrDecode. The decode then
// fails at that bound also when fn does not return the error.
//
// The decode reads T as a type that decodes itself. An error that fn
// returns thus binds at the value, as the Decoding and Validation sections
// of the package documentation describe. An error from the decode function
// binds at its own place in the document, also inside an error that fn
// wraps around it. An fn that reads the value from elsewhere, such as from
// a secret store, wraps the error of a failed lookup in [Unchecked], so
// [IsInvalid] does not report it.
//
// A program gives the TypeRule to the Source with [WithTypeRules], so
// every decode of the documents applies it, the decode inside a
// [Validator] included. A nil fn removes the function that an earlier
// TypeRule or the Source gave the type. A library that gets a Source from
// its caller can thus read T by the methods of the type alone, when it
// passes CustomUnmarshaler[T](nil) to [OverrideTypeRules].
//
// A decode does not call a function from [yaml.RegisterCustomUnmarshaler],
// so it reads the type of such a function as it reads a type without one.
// Give the function to CustomUnmarshaler instead.
//
// CustomUnmarshaler panics for a pointer type T. The decoder reads a *T
// through T, so the function for T already decodes a pointer to T.
func CustomUnmarshaler[T any](fn func(ctx context.Context, v *T, decode func(any) error) error) TypeRule {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Pointer {
		panic(fmt.Sprintf("niceyaml.CustomUnmarshaler: %v is a pointer type, "+
			"which the decoder reads through the type it points to", t))
	}

	if fn == nil {
		return TypeRule{apply: func(c *decodeConfig) {
			c.unmarshalers = c.unmarshalers.Without(t)
		}}
	}

	opt := yamldecode.CallbackUnmarshaler(func(ctx context.Context, v *T, decode func(any) error) error {
		return fn(ctx, v, func(dst any) error {
			// A decode into T calls fn again for the same value, so the
			// recursion never ends.
			if dt := reflect.TypeOf(dst); dt != nil && unmarshaler.Base(dt) == t {
				return fmt.Errorf("decode target is the type the function decodes: got %T", dst)
			}

			err := checkTarget(dst, ErrDecodeTarget, true)
			if err != nil {
				return err
			}

			err = decode(dst)
			if x, ok := err.(*callbackError); ok { //nolint:errorlint // The callback returns it unwrapped.
				x.listed = true
			}

			return err
		})
	})

	return TypeRule{apply: func(c *decodeConfig) {
		c.unmarshalers = c.unmarshalers.With(t, opt)
	}}
}

// JSONUnmarshalers creates a new [TypeRule] that sets whether a type with
// an UnmarshalJSON method decodes through that method. Without
// JSONUnmarshalers(true), a decode reads such a type by its fields,
// elements, or entries, as it reads a type without the method.
//
// With the methods on, the decoder converts the node to JSON, with each
// alias in the node written out in full, and hands the JSON to the method.
// It calls an UnmarshalYAML method of the type in place of UnmarshalJSON,
// and an UnmarshalText method for a node that reads as a string.
//
// The decode then reads such a type as one that decodes itself. The error
// that its method returns thus binds at the value. The values below it
// validate, as the Decoding and Validation sections of the package
// documentation describe. A struct that gets the method from an embedded
// field decodes the document into that field. So the field validates at
// the path of the struct.
//
// A program whose types read their documents through UnmarshalJSON gives
// JSONUnmarshalers(true) to the [Source] with [WithTypeRules], so every
// decode of the documents applies it, the decode inside a [Validator]
// included. A call that gets JSONUnmarshalers(false) through
// [OverrideTypeRules] turns the methods off for that call alone.
func JSONUnmarshalers(enabled bool) TypeRule {
	return TypeRule{apply: func(c *decodeConfig) {
		c.unmarshalers.JSON = enabled
	}}
}

// OverrideTypeRules is a [DecodeOption] that applies rules to the decode,
// in order, over the rules that [WithTypeRules] gives the [Source]. A call
// can thus replace or remove a function that the Source gives a type, or
// turn the JSON methods off for itself alone:
//
//	cfg, err := doc.Decode[Config](ctx, niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(false)))
//
// A step that must see the document without the defaults that the Source
// gives its types removes the function of each type that its value holds,
// for its own call:
//
//	raw, err := n.Decode[Item](ctx, niceyaml.OverrideTypeRules(
//		niceyaml.TypeDefaults[Item](nil),
//		niceyaml.TypeDefaults[Printer](nil),
//	))
//
// A program that reads every document of a Source with the same rules
// gives them to the Source instead. A decode that this option does not
// reach, such as one inside a [Validator], then applies them too.
// OverrideTypeRules copies the slice rules, so the option keeps its rules
// when the caller changes the slice it passed.
func OverrideTypeRules(rules ...TypeRule) DecodeOption {
	rules = slices.Clone(rules)

	return func(c *decodeConfig) {
		for _, r := range rules {
			r.applyTo(c)
		}
	}
}

// WithYAMLOrderedMaps is a [DecodeOption] that sets whether a mapping that
// decodes into an any value becomes a [yaml.MapSlice]. A MapSlice holds
// the entries in the order of the document. A key that a `<<` merge key
// brings in appears once, at the first place that sets it, with the value
// that wins under YAML's merge spec. An entry of the mapping after the
// merge key takes that place. A merged mapping that repeats a key, as
// [WithAllowDuplicateKeys] allows, gives an item for each of its entries.
// An entry of a mapping that wins over that source takes the place of the
// first such item and drops the others. The default is false, and such a
// mapping then becomes a map[string]any. The option carries the YAML
// prefix because the decoded value holds a go-yaml type.
//
//	data, err := doc.Decode[any](ctx, niceyaml.WithYAMLOrderedMaps(true))
//
// A target of a typed map or a struct decodes as it does without the
// option. A [go.jacobcolvin.com/niceyaml/schema.Schema] reads a MapSlice
// as the mapping it holds, so
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue] checks the
// decoded value as it is.
func WithYAMLOrderedMaps(enabled bool) DecodeOption {
	return func(c *decodeConfig) {
		c.orderedMaps = enabled
	}
}

// DecodeOptions is a [DecodeOption] that applies opts in order, so a
// program that decodes many documents names its settings in one place. A
// call applies the result as it applies opts written in its place:
//
//	settings := niceyaml.DecodeOptions(niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
//	strict := niceyaml.DecodeOptions(niceyaml.WithValidator(reg), settings)
//
//	manifest, err := doc.Decode[Manifest](ctx, strict)
//	kind, err := doc.DecodeAt[string](ctx, kindPath, settings)
//
// A validator among opts checks the node each call decodes. For
// [Node.DecodeAt], [Node.DecodeIfPresent], and a [Node] from [Node.At] or
// [Node.Nodes], that node is one value inside the document. Those calls
// thus take the settings without the schema of the whole document.
//
// When every decode of the documents must apply a [TypeRule], the program
// gives the rule to the [Source] with [WithTypeRules] and not to such a
// bundle. A decode that a bundle does not reach, such as one inside a
// [Validator], then applies it too. When only the decodes of the bundle
// apply a rule, such as defaults that a [Validator] must not see, the
// program adds the rule to the bundle with [OverrideTypeRules].
//
// [WithValidator], [WithValueCheck], [WithNodeCheck],
// [WithAllowedFieldPrefixes], and [WithAllowedFields] add to what the
// options before them gave, and [OverrideTypeRules] applies its rules over
// the earlier ones, as [TypeRule] describes. Every other option replaces
// what an earlier one of its kind set. A call that gets the same
// DecodeOptions twice thus runs each of its validators and each of its
// value checks twice.
//
// DecodeOptions copies opts, so the result keeps its options when the
// caller changes the slice it passed. A nil DecodeOption among opts panics
// in the call that applies the result.
func DecodeOptions(opts ...DecodeOption) DecodeOption {
	opts = slices.Clone(opts)

	return func(c *decodeConfig) {
		for _, opt := range opts {
			opt(c)
		}
	}
}

// DecodeInto validates the node, decodes it into v, and validates the
// result. The node is the whole document for the root Node of a document.
// A program that decodes many nodes with the same options states them once
// with [DecodeOptions].
//
// The decode runs the steps the Decoding section of the package
// documentation lists, and the first that fails ends it. For a v that is
// nil, a nil pointer, or not a pointer, DecodeInto returns an error that
// wraps [ErrDecodeTarget] before anything runs. A decode under
// [UnknownFieldsWarn] whose ctx does not carry a [Warnings] collector also
// fails before anything runs, with an error that wraps [ErrNoWarnings].
//
// When the value that the decode reads holds an alias, the decode counts
// what a decode of the whole document reads, with each alias reading its
// content in full. A Node can lie at a local alias that does not have a tag
// and that stands outside the content of its anchor. For such a Node, that
// value is the content of the anchor. When aliases make up too much of that
// count, DecodeInto returns an error that matches [ErrExcessiveAliasing],
// bound at the alias of the document that repeats the most.
//
// The go-yaml decoder counts the text that it writes for aliases where a
// value of v reads text. The document byte limit and the depth limit of the
// [Source] set bounds on that text. When the text passes one of them,
// DecodeInto returns an error that matches ErrExcessiveAliasing and
// [ErrLimit]. The error binds at the outermost alias that the decoder was
// writing. Where a value of v can read text, DecodeInto also returns an
// error that matches ErrLimit when the document passes its byte limit with
// each tag prefix written out. The Limits section of the package
// documentation describes both bounds.
//
// A step that fails before the go-yaml decoder runs leaves v as it is. A
// decode that fails at the bounds on the text of aliases can leave v
// partly filled. A field the document leaves out keeps its value. The
// Decoding section describes how a mapping, a null, and an alias fill v.
// The Defaults section describes the value that each value the decode
// creates starts from.
//
// A decode into a v that [Source.Defaults] or [Source.DefaultsInto] filled
// under the same options returns what [Node.Decode] returns. A caller whose
// type is a runtime value, such as a [reflect.Type], fills v with
// Source.DefaultsInto. A v that points to a nil pointer starts from the
// defaults too. An empty document leaves that pointer nil. So does a null
// document, unless an unmarshaler of the type reads the null or the pointer
// gets the node of the null. The Decoding section describes both cases.
//
// Every error comes back bound to the source as a [SourceError]. An error
// of the decoder matches [ErrDecode] and carries the `$` path of the value
// it rejected. A decode that fails reports every problem it finds in one
// error. A panic in the decoder or in an unmarshaler comes back as an
// error that holds a [PanicError] and does not match ErrDecode. The
// Decoding section describes the messages, the sentinels of each problem,
// and where each error binds.
func (n *Node) DecodeInto(ctx context.Context, v any, opts ...DecodeOption) error {
	return n.decodeInto(enterCall(ctx), v, newDecodeConfig(n.source, opts))
}

// decodeInto is [Node.DecodeInto] with its settings resolved.
func (n *Node) decodeInto(ctx context.Context, v any, cfg decodeConfig) error {
	err := checkDecode(ctx, v, cfg)
	if err != nil {
		return n.bindOwn(err)
	}

	err = n.treeError()
	if err != nil {
		return err
	}

	// The alias check runs before the validators, so a validator that
	// walks the aliases of the document does not run past the limit.
	err = n.CheckAliasLimit()
	if err != nil {
		return err
	}

	err = n.validate(ctx, cfg.validators)
	if err != nil {
		return err
	}

	// The text check depends on the type of v, so it runs after the
	// validators.
	if aliasing.DecodesTextWith(reflect.TypeOf(v).Elem(), cfg.unmarshalers) {
		err = aliasing.CheckDecodeText(decodedValue{n})
		if err != nil {
			return n.aliasingError(err)
		}

		err = n.checkTagText()
		if err != nil {
			return err
		}
	}

	err = n.decodeUnbound(ctx, n.valueNode(), v, cfg)
	if expansion, ok := errors.AsType[*aliasing.ExpansionError](err); ok {
		return n.aliasingError(expansion)
	}

	// The decoder step reports each problem as an error, whatever it
	// wraps, because the value of each problem does not decode.
	err = n.bindOwn(AsErrors(err))
	if err != nil {
		return err
	}

	if cfg.skipSelfValidation {
		return nil
	}

	return n.selfValidate(ctx, v, cfg)
}

// aliasingError returns err, the error of an alias check of n, bound to n
// with the document at fault. An [*aliasing.ExpansionError] binds at the
// alias whose text passed a bound of the Source. When that alias lies
// outside the document of n, such as in a reference document, the error
// binds at the first token of n that is not a comment. An
// [*aliasing.RatioError] binds at the alias that repeats the most. The
// bound error does not keep a node of the document, so [Detach] can
// release the parse. Any other error binds at the first token of n that is
// not a comment.
func (n *Node) aliasingError(err error) error {
	expansion, ok := errors.AsType[*aliasing.ExpansionError](err)
	if ok {
		at := astnode.StartToken(n.AST())
		if expansion.Alias != nil && n.holdsToken(expansion.Alias.GetToken()) {
			at = expansion.Alias.GetToken()
		}

		return n.Bind(Invalid(aliasLimitError(expansion), AtToken(at)))
	}

	ratio, ok := errors.AsType[*aliasing.RatioError](err)
	if ok && ratio.Alias != nil {
		excessive := &markedError{err: errors.New(ratio.Error()), marks: []error{ErrExcessiveAliasing}}

		return n.Bind(Invalid(excessive, AtToken(ratio.Alias.GetToken())))
	}

	return n.Bind(Invalid(err, AtToken(astnode.StartToken(n.AST()))))
}

// aliasLimitError returns err as the [*LimitError] of the limit that sets
// the bound that err passed. The result does not hold a node of the
// document.
func aliasLimitError(err *aliasing.ExpansionError) *LimitError {
	limit := &LimitError{Kind: LimitDocumentBytes, Max: err.Limit, Aliases: true}
	if err.Depth {
		limit.Kind = LimitDepth
	}

	return limit
}

// treeError returns the error that fails every decode of n before it reads
// a value, or nil. A reference document that does not parse, or one past a
// limit, fails every decode with the error of its parse.
func (n *Node) treeError() error {
	if n.source.referenceErr != nil {
		return n.Bind(n.source.referenceErr)
	}

	return nil
}

// checkDecode returns the error of a decode into v with cfg that cannot
// start, or nil. For a v that [checkTarget] rejects, the error wraps
// [ErrDecodeTarget]. For a decode under [UnknownFieldsWarn] whose ctx does
// not carry a collector, it wraps [ErrNoWarnings]. A decode inside a
// decode that niceyaml runs again with a context from [withoutWarnings]
// drops its warnings on purpose, so it passes the check. Each error is a
// mistake of the caller, so it comes inside [Unchecked].
func checkDecode(ctx context.Context, v any, cfg decodeConfig) error {
	err := checkTarget(v, ErrDecodeTarget, true)
	if err != nil {
		return err
	}

	if cfg.unknownFields == UnknownFieldsWarn && !takesWarnings(ctx) {
		return Unchecked(fmt.Errorf("unknown fields mode %q: %w", UnknownFieldsWarn, ErrNoWarnings))
	}

	return nil
}

// checkTarget returns an error wrapping sentinel when v is nil or a nil
// pointer, or, with needPointer set, when v is not a pointer. The go-yaml
// decoder panics on such a target or ignores it. The target is a mistake
// of the caller and not a fault of the document, so the error comes inside
// [Unchecked]. A check that returns it as it is thus does not report a
// fault.
func checkTarget(v any, sentinel error, needPointer bool) error {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		if needPointer {
			return Unchecked(fmt.Errorf("%w: got nil", sentinel))
		}

		return Unchecked(sentinel)
	}

	if needPointer && rv.Kind() != reflect.Pointer || rv.Kind() == reflect.Pointer && rv.IsNil() {
		return Unchecked(fmt.Errorf("%w: got %T", sentinel, v))
	}

	return nil
}

// newDecoder returns a go-yaml decoder for a decode of n with cfg. It
// applies the options of the source, then those of cfg. The decoder binds
// each alias as the document does, through [document.resolveAlias], and
// through [document.resolveMergeAlias] under a `<<` merge key. It shares
// the texts of the tokens of the source with every other decoder of the
// source, through [Source.textOrigins].
func (n *Node) newDecoder(cfg decodeConfig, extra ...yamldecode.DecodeOption) *yamldecode.Decoder {
	opts := slices.Concat(
		n.source.decodeOptions(),
		[]yamldecode.DecodeOption{
			yamldecode.ResolveAlias(n.doc.resolveAlias),
			yamldecode.ResolveMergeAlias(n.doc.resolveMergeAlias),
			yamldecode.TagText(n.tagText()),
			yamldecode.SharedOrigins(n.source.textOrigins),
			yamldecode.CallbackError(n.newCallbackError),
		},
		cfg.unmarshalers.YAMLOptions(),
	)

	if cfg.unknownFields == UnknownFieldsReject {
		opts = append(opts, yamldecode.DisallowUnknownField())
	}

	if len(cfg.allowedFieldPrefixes) > 0 {
		opts = append(opts, yamldecode.AllowFieldPrefixes(cfg.allowedFieldPrefixes...))
	}

	if cfg.orderedMaps {
		opts = append(opts, yamldecode.UseOrderedMap())
	}

	return yamldecode.NewDecoder(bytes.NewReader(nil), append(opts, extra...)...)
}

// tagText returns the function of [yamldecode.TagText] for a decode of n.
// The text that the decoder hands an unmarshaler does not hold a %TAG
// directive. So the function returns the verbatim form of each tag whose
// handle a %TAG directive of its own document declares, such as
// "!<tag:x,2000:y>" for "!e!y" when a directive gives "!e!" the prefix
// "tag:x,2000:". The document of a tag is the document of n or a reference
// document, as [Node.tagHandles] finds it. Every other tag keeps its text.
func (n *Node) tagText() func(*token.Token) (string, bool) {
	handles := n.tagHandles()

	return func(tk *token.Token) (string, bool) {
		if h := handles(tk); h != nil {
			return h.Verbatim(tk.Value)
		}

		return "", false
	}
}

// ownDecode decodes the first document of text into an any with go-yaml's
// decoder alone, as yaml.Unmarshal decodes it. The decoder parses the text
// itself, because its decode of a parse that it did not make keeps the
// value that its first pass gave each anchor. With such a parse, an alias
// inside the value of its own anchor reads that value there and not the
// anchor again. The decoder reads the text of each reference document of
// s. It takes a key that a mapping repeats only when s allows duplicate
// keys. A panic of the decoder comes back as a [*PanicError].
func (s *Source) ownDecode(ctx context.Context, text string) (any, error) {
	var (
		v    any
		err  error
		opts []yaml.DecodeOption
	)

	for _, ref := range s.references {
		opts = append(opts, yaml.ReferenceReaders(strings.NewReader(ref.Text())))
	}

	if s.allowDuplicateKeys {
		opts = append(opts, yaml.AllowDuplicateMapKey())
	}

	func() {
		defer func() {
			if p := recover(); p != nil {
				v, err = nil, recovered(p)
			}
		}()

		err = yaml.NewDecoder(strings.NewReader(text), opts...).DecodeContext(ctx, &v)
	}()

	// A text without a document decodes to nil, as yaml.Unmarshal reads
	// it.
	if errors.Is(err, io.EOF) {
		v, err = nil, nil
	}

	return v, err //nolint:wrapcheck // The caller names go-yaml's decoder.
}

// readContent returns the node that a decode of node reads, and the alias
// that node holds, if any. For an anchor, the decode reads the anchor's
// value. For an alias, it reads the content of the anchor that the alias
// names. An alias inside the content of that anchor reads as null, so
// readContent returns a null that holds the token of the alias, as
// [decodetree.Tree.Resolve] does.
func (n *Node) readContent(node ast.Node) (ast.Node, *ast.AliasNode) {
	value := node
	if anchor, ok := node.(*ast.AnchorNode); ok {
		value = anchor.Value
	}

	alias, ok := value.(*ast.AliasNode)
	if !ok {
		return value, nil
	}

	if n.doc.state.Facts().Enclosed[alias] {
		return ast.Null(alias.Start), alias
	}

	held, err := n.doc.aliasContent(alias)
	if err == nil {
		value = held
	}

	return value, alias
}

// commentMap returns the comments of node and of the nodes below it, in
// the map that [Node.YAMLComments] returns. Each key is a path from base,
// so `$` names base. Without base, the keys start from node. Without node,
// the map is empty. Resolve returns the content of the anchor that an
// alias names, as [document.aliasContent] does.
//
// The walk files each comment under the key and in the kind that the
// go-yaml decoder gives it. Like the decoder, it takes a comment group
// above the token of its node as a head comment and one on the line of
// that token as a line comment. Unlike the decoder, it splits a group that
// starts above the token at the line of the token, as [headOrLineComment]
// describes. It does so for an empty sequence too, at the path of the
// sequence. A comment on the line of the `[` or the `]` of a flow sequence
// with items is a line comment at the path of the sequence too. The
// decoder files the comment group of a sequence only as a head comment of
// its first item. So it drops the group of an empty sequence, and it moves
// the line comment of a flow sequence above the first item.
//
// Unlike the decoder, the walk files the comment lines above the opening
// bracket of a flow collection key as one head comment at the key, as
// [flowKeyHeadComments] finds them. It keeps the first head comment and
// the first foot comment under a key, in the order of the nodes in the
// document. It joins the line comments under a key into one line comment,
// in the order of the comments in the document, and files each comment
// once when two nodes hold it. Two entries of one mapping whose keys have
// different paths can reach one key after the walk renames a key, such as
// `~` and `null`. The walk then keeps the line comments of the earlier
// entry under that key and leaves out those of the later entry.
//
// The parser gives the comment after the `:` of an implicit key whose
// value starts on a later line to a node of the value, as
// [astnode.SplitColonComment] finds it. Go-yaml's parser gives it to the
// key, so the decoder files it as a line comment at the path of the key.
// The walk files it the same way. A walk that starts below the ":", such as
// one that starts at the value of the key, leaves the comment out. The walk
// files the other comments of that node as the comments of the node, as the
// decoder files them.
//
// The parser moves the comments of a scalar or a flow collection value
// after the first to the foot comment of its pair, as
// [yamlparse.ValueComment] describes. The walk files them as comments of
// the value, where go-yaml's parser leaves them.
//
// Go-yaml's parser drops the comment on the line of a scalar or a tag with
// comment lines above it. It also drops the comment after the closing
// bracket of a flow collection with comment lines above it. The node holds
// those lines instead. The parser copy keeps such a comment after those
// lines, in one group, except on the header line of a block scalar. The
// walk files the comments of that group on or after the line of the token
// of the node as a line comment at the path of the node. It adds the
// comment that [droppedLineComment] finds to that line comment. A block
// sequence files its whole group at its first item instead. So the map of
// "a:\n  # d\n  - # c\n    b" holds ` d` and ` c` in one head comment at
// `$.a[0]`, where the decoder keeps only ` d`.
//
// The key node of an explicit key holds the comment directly after its `?`
// only when the parser does not give it a later one. The comment after the
// colon takes the place of that comment, as in "? # d\n  a\n: # c\n  2". So
// does the line comment of a key without a colon, as in "? # d\n  a # c".
// The walk takes the comment directly after the `?` from the tokens, as
// [droppedLineComment] finds it. It files that comment as a line comment at
// the path of the key.
//
// A later dash of a block sequence can have comment lines above it or a
// comment on its line, and its item can hold comment lines at its own
// path. The walk joins the two groups into one head comment, the lines
// above the dash first. The decoder keeps only the lines above the dash.
//
// The parser keeps the comment after a `,` between items of a flow
// sequence on the entry of the item after the `,`. The decoder drops it.
// The walk files it as a head comment of that item. When the item also
// holds comment lines at its own path, the walk joins the two into one
// head comment, in the order of the lines. The decoder keeps only the
// lines. So for the three lines `a: [1, # c`, `# d`, and `  2]`, the map
// holds ` c` and ` d` under `$.a[1]`.
//
// The walk files the comment group of a sequence or a mapping at its first
// entry. That entry can also hold comment lines at its own path. The walk
// joins the two into one head comment, the group of the collection first.
// That group is the lines above the collection, or the comment on the line
// of the first `-` of a block sequence. For a sequence, the decoder keeps
// only the group of the sequence.
//
// The walk visits every node below node, except inside a collection key
// and in the value of a `<<` merge key. It thus also files the comments of
// the nodes that the decoder does not read, such as the name of an anchor
// or the value under a `!!null` tag. In the value of a merge key, it files
// only the comments that the decoder files, those of the entries of each
// mapping that the key merges. It does not follow an alias, so it leaves
// out the comments of the anchors that aliases name.
//
// The parser gives an alias key the step `*` and the name of its anchor,
// as in `$.m.*x`, which [yaml.PathString] refuses. The walk files the
// comments of the entry of an alias key, and the comments inside its
// value, under the path of the key that a decode gives. It resolves the
// alias with resolve to read the scalar that the anchor holds. It names the
// key with keys, as a decode without [WithYAMLOrderedMaps] names it. An
// alias key that does not decode takes the text of the scalar as its name.
// The walk spells the step of the name with [keyStep]. So `*x` for
// `&x 0x1` takes `$.m.1`. A line comment on the name of the alias, as in
// `? *x # c`, takes that path too.
//
// When the step of an alias key ends a path, as [keyStep] tells, the walk
// leaves out the comments inside the value. That step is the spelling of an
// empty key, or the escaped spelling of a name that go-yaml's path syntax
// misreads. The walk leaves out the comments of an alias key whose anchor
// does not hold a scalar. It also leaves out the comments of alias keys to
// one anchor that share a path in one mapping.
//
// The parser gives a scalar key its source text in its path, such as
// `$.m.~` or `$.m.0x1`. The walk names each scalar key with keys too, as a
// decode without [WithYAMLOrderedMaps] names it, so `~` takes `$.m.null`
// and `0x1` takes `$.m.1`. The comments below the key take paths below the
// new step, such as `$.m.null.k`, and the renames of keys at two levels
// compose, as in `$.null.1.true`. The walk renames a key only when
// [parsedKeyStep] of the name differs from the step that the parser gives
// the key. A key that does not decode keeps its step. When the new step
// ends a path, as [keyStep] tells, the walk leaves out the comments below
// the key, as it does for an empty key. Two keys of one mapping can share
// a path, as `~` and `"~"` do, and the path of one key can run below the
// path of another. The walk still gives each such key the step of its own
// name, so `~` takes `$.m.null` and `"~"` takes `$.m.~`.
//
// Go-yaml's path syntax names an empty key only as the last step of a
// path, spelled as a quoted step that holds two escaped quotes. The walk
// files the comments of the entry of an empty key under that spelling,
// where the decoder files them under `$.m.`:
//
//	$.m.'\'\''
//
// The walk leaves out the comments inside the value of the entry, such as
// those at `$.m.[0]` or `$.m..k`, because [yaml.PathString] refuses a step
// after that spelling. When no path names the key above the empty key, the
// walk leaves out the comments of the entry too.
//
// Go-yaml's parser puts the text of a key between single quotes in its
// path when the text holds `$`, `*`, `.`, `[`, or `]`, and it escapes
// neither `'` nor `\`. So [yaml.PathString] reads another key from the
// path of a key whose text starts with `'`, or whose text holds one of
// those characters and a `'` or a `\`. The walk renames such a key the way
// it renames an empty key, with the escaped spelling of [quotedKeyStep].
// For the key `'x'`, where the decoder files a comment under `$.m.'x'`,
// the walk files it under:
//
//	$.m.'\'\'x\'\''
//
// The walk leaves out the comments below such a key, as it does below an
// empty key, because [yaml.PathString] misreads each step after an escape.
// Such a key in the value of an alias key takes a path below the new path
// of that alias key, as an empty key does.
//
// The parser gives a key that is a collection, in flow style or as a block
// collection behind `?`, its source text in its path. The walk names such
// a key with keys instead, as a decode without [WithYAMLOrderedMaps] names
// it. The step of the key is that name in single quotes. So the walk files
// the comment of `? [a, b]` in `m` under `$.m.'[a b]'`, and the comments
// below the key under paths below that step. When the name holds `'` or
// `\`, the step takes the spelling of [quotedKeyStep]. The walk then
// leaves out the comments below the key, as it does for a key that
// go-yaml's path syntax misreads. A collection key that does not decode
// keeps the path that the parser gives it, unless the path syntax misreads
// that path.
//
// The parser gives the nodes inside a collection key paths through `?`,
// such as `$.m.?[0]` for the `a` of `? [a, b]`. In a comment map, such a
// path names a node in the value of a key `"?"`. So the walk leaves out
// the comments inside a collection key, and it files only those of the
// collection itself and of the key node, at the path of the key. For a key
// without a `:`, the key node holds the comment on the last line of the
// key, as in `? - a # c`.
func commentMap(
	node, base ast.Node,
	resolve func(*ast.AliasNode) (ast.Node, error),
	keys *mapkey.Keys,
) yaml.CommentMap {
	comments := yaml.CommentMap{}

	if astnode.IsNil(node) {
		return comments
	}

	if astnode.IsNil(base) {
		base = node
	}

	prefix := base.GetPath()

	// Cut returns the key of path, a path from base.
	cut := func(path string) (string, bool) {
		// Every path below node extends the path of base at `.`, `[`, or
		// the end of the path. The test guards against a path that no
		// input produces.
		rest, ok := strings.CutPrefix(path, prefix)
		if !ok || rest != "" && rest[0] != '.' && rest[0] != '[' {
			return "", false
		}

		return "$" + rest, true
	}

	// Renames holds the new path of each alias key and of each scalar key
	// that record renames, by the path that the parser gives the key. The
	// parser gives an alias key the step `*` and the name of its anchor,
	// as in `$.m.*x`, which no path names. It gives a scalar key the step
	// of its text, such as `$.m.~`, where a decode names the key null.
	// KeyLens holds the length of each key of renames.
	renames := map[string]aliasRename{}
	keyLens := map[int]bool{}

	// Rename returns path with its longest prefix that renames holds
	// replaced by the new path of that key. The prefix ends at `.`, `[`,
	// or the end of path. Rename looks up such prefixes in renames, from
	// the longest down. It hashes only the prefixes whose length matches a
	// recorded key path.
	//
	// No other key takes a step that starts with `*`, because the parser
	// quotes such a step. So no path outside an alias key holds the path of
	// that key as a prefix. Record renames a scalar key only when no key of
	// its mapping has a path that runs below or lies above the path of that
	// key. Leave drops the renames of a mapping before the walk enters a
	// later entry of an outer mapping, so rename never applies them to a
	// key outside the mapping.
	//
	// Rename reports false when the map leaves out the comments at path. It
	// does so below an alias key that no path names. It also does so past
	// the path of an exact rename, and at that path when mapping is true.
	// Mapping says that path is the path of a mapping. The value mapping of
	// an alias key has the path of the key, but its keys run past the key.
	rename := func(path string, mapping bool) (string, bool) {
		if len(renames) == 0 {
			return path, true
		}

		for i := len(path); i >= 0; i-- {
			if i < len(path) && path[i] != '.' && path[i] != '[' {
				continue
			}

			if !keyLens[i] {
				continue
			}

			to, ok := renames[path[:i]]
			if !ok {
				continue
			}

			rest := path[i:]
			if to.path == "" || to.exact && (rest != "" || mapping) {
				return "", false
			}

			return to.path + rest, true
		}

		return path, true
	}

	// Shared holds the entries of the scalar keys that record cannot put in
	// renames, because the new path would also apply to another key of the
	// mapping. That key has the same path but another name, or its path runs
	// below or lies above the path of the scalar key. EntryRename renames
	// these keys instead.
	shared := map[*ast.MappingValueNode]bool{}

	// Recorded holds each mapping that record read and that leave did not
	// drop, the outermost first.
	type recordedMapping struct {
		path   string
		values []*ast.MappingValueNode
	}

	var recorded []recordedMapping

	// Leave drops the renames of each mapping that record read after the
	// mapping at path. The walk calls it before it enters an entry of the
	// mapping at path, so the walk already left the entries that hold the
	// other mappings. The path of a later key can equal or run below the
	// path of a key in a dropped mapping. The path of `"a.b"` equals that of
	// the key `"b'"` below an earlier key `"'a"`.
	leave := func(path string) {
		at := -1

		for i, m := range slices.Backward(recorded) {
			if m.path == path {
				at = i

				break
			}
		}

		if at < 0 {
			return
		}

		for _, m := range recorded[at+1:] {
			for _, v := range m.values {
				if v != nil && !astnode.IsNil(v.Key) {
					delete(renames, v.Key.GetPath())
				}
			}
		}

		recorded = recorded[:at+1]
	}

	// ParentOf holds the path of the mapping that holds each entry.
	parentOf := map[*ast.MappingValueNode]string{}

	// Spells holds the renames that entryRename gives for the entries that
	// the walk is in, the outermost first. The raw path of each is the path
	// of its key after rename, and its new path names the key that a decode
	// gives.
	var spells []keySpelling

	// Spell returns path with the raw path of the innermost entry of
	// spells that path equals or extends at `.` or `[` replaced by the new
	// path of that entry. It returns every other path unchanged. The raw
	// path of an inner key extends the raw path of each key outside it. So
	// the new path of an inner key holds the new paths of the keys outside
	// it.
	spell := func(path string) string {
		for _, spell := range slices.Backward(spells) {
			rest, ok := strings.CutPrefix(path, spell.raw)
			if ok && (rest == "" || rest[0] == '.' || rest[0] == '[') {
				return spell.path + rest
			}
		}

		return path
	}

	// KeyPaths counts the paths of the keys of values, the entries of the
	// mapping at path. Same counts the keys at a path. Near counts the
	// keys whose paths run below a path or lie above it, at a step that
	// starts with `.` or `[`. The parser does not escape a `'` in a step.
	// So the paths below a key with such a text can run below the path of
	// another key of the mapping, as `$.'a.b'` runs below `"'a"` with the
	// key `"b'"`. Each count costs the length of the steps of the path
	// past the path of the mapping.
	keyPaths := func(path string, values []*ast.MappingValueNode) (func(string) int, func(string) int) {
		count := map[string]int{}
		deeper := map[string]int{}

		// Prefixes calls f with each prefix of keyPath that ends right
		// before a `.` or a `[`. It starts at the end of path when keyPath
		// runs below path, because no key of the mapping lies above it.
		prefixes := func(keyPath string, f func(string)) {
			from := 0
			if strings.HasPrefix(keyPath, path) {
				from = len(path)
			}

			for i := from; i < len(keyPath); i++ {
				if keyPath[i] == '.' || keyPath[i] == '[' {
					f(keyPath[:i])
				}
			}
		}

		for _, v := range values {
			if v == nil || astnode.IsNil(v.Key) {
				continue
			}

			keyPath := v.Key.GetPath()
			count[keyPath]++

			prefixes(keyPath, func(prefix string) { deeper[prefix]++ })
		}

		same := func(keyPath string) int { return count[keyPath] }
		near := func(keyPath string) int {
			n := deeper[keyPath]
			prefixes(keyPath, func(prefix string) { n += count[prefix] })

			return n
		}

		return same, near
	}

	// EntryRename and recordRename can give a key a step that ends a path,
	// as [keyStep] tells. While the walk is in the entry of such a key,
	// under holds the path that rename and spell give the key. UnderKey
	// holds the map key of the comments of that entry, or "" when the map
	// leaves them out.
	var under, underKey string

	// Record fills renames for the keys of the mapping at path that holds
	// values, where a decode names a key otherwise than the step that the
	// parser gives it. A decode resolves an alias key, so the walk names
	// the key by the scalar that the alias reads. It names a scalar key,
	// such as `~` or `0x1`, by its decode, such as null or 1. A scalar key
	// that does not decode keeps its step. An alias key that does not
	// decode takes the text of the scalar as its name.
	//
	// Scalar keys of the mapping with one step, such as `~` and `"~"`,
	// share their path. An entry of renames for that path applies to each of
	// them, so record adds one only when they all decode to one name. An
	// entry of renames for a key whose path runs below or lies above the
	// path of another key of the mapping applies to the comments of both
	// keys. So record puts each such scalar key in shared instead, and it
	// leaves out the comments of such an alias key. In the entry of a key
	// that sets under, the map leaves out every comment below that key, so
	// record does not rename a key there.
	record := func(path string, values []*ast.MappingValueNode) {
		recorded = append(recorded, recordedMapping{path: path, values: values})

		mappingPath, mappingOK := rename(path, true)
		mappingPath = spell(mappingPath)

		same, near := keyPaths(path, values)

		// OneName holds, by path, whether every key of values at that path
		// is a scalar key that decodes to one name.
		oneName := map[string]bool{}

		sameName := func(keyPath string) bool {
			if one, ok := oneName[keyPath]; ok {
				return one
			}

			var first string

			one, seen := true, false

			for _, v := range values {
				if v == nil || astnode.IsNil(v.Key) || v.Key.GetPath() != keyPath {
					continue
				}

				name, ok := "", false

				switch astnode.Content(v.Key).(type) {
				case *ast.AliasNode, *ast.MappingNode, *ast.SequenceNode:
				default:
					name, ok = keys.Key(v.Key)
				}

				if !ok || seen && name != first {
					one = false

					break
				}

				first, seen = name, true
			}

			oneName[keyPath] = one

			return one
		}

		for _, v := range values {
			if v == nil || astnode.IsNil(v.Key) || astnode.IsMergeKey(v.Key) {
				continue
			}

			keyPath := v.Key.GetPath()
			parent, parentOK := mappingPath, mappingOK

			var name string

			switch c := astnode.Content(v.Key).(type) {
			case *ast.AliasNode:
				if under != "" {
					continue
				}

				renames[keyPath] = aliasRename{}
				keyLens[len(keyPath)] = true

				if !parentOK || same(keyPath)+near(keyPath) > 1 || resolve == nil {
					continue
				}

				held, err := resolve(c)
				if err != nil {
					continue
				}

				text, ok := scalarText(held)
				if !ok {
					continue
				}

				// A key that does not decode keeps the text of the scalar,
				// as a scalar key keeps its text.
				name, ok = keys.Key(v.Key)
				if !ok {
					name = text
				}

			case *ast.MappingNode, *ast.SequenceNode:
				continue

			default:
				if under != "" {
					continue
				}

				mapping, ok := parentOf[v]
				if !ok {
					continue
				}

				step, ok := strings.CutPrefix(keyPath, mapping+".")
				if !ok {
					continue
				}

				name, ok = keys.Key(v.Key)
				if !ok || parsedKeyStep(name) == step {
					continue
				}

				if same(keyPath) > 1 && !sameName(keyPath) || near(keyPath) > 0 {
					shared[v] = true

					continue
				}

				renames[keyPath] = aliasRename{}
				keyLens[len(keyPath)] = true

				parent, parentOK = rename(mapping, true)
				if !parentOK {
					continue
				}

				parent = spell(parent)
			}

			step, last := keyStep(name)
			renames[keyPath] = aliasRename{path: parent + "." + step, exact: last}
		}
	}

	// RecordRename returns the path of the key of entry and the map key of
	// the comments of its entry when go-yaml's path syntax misreads that
	// path. The path is the one that rename gives. The map key is "" when
	// the map leaves the comments out. For any other key, and for each key
	// that renames holds, it returns two empty strings. Renames does not
	// hold a key that recordRename renames, so rename never applies the new
	// path of such a key to the paths below it.
	//
	// The path syntax names an empty key only as the last step of a path,
	// spelled `'\'\''`, and the walk takes a path that ends in `.` for the
	// path of an empty key. Each other key that the syntax misreads takes
	// the spelling of [quotedKeyStep]. The map names the key only when the
	// path above it names a key too.
	recordRename := func(entry ast.Node) (string, string) {
		v, ok := entry.(*ast.MappingValueNode)
		if !ok || astnode.IsNil(v.Key) {
			return "", ""
		}

		if _, isAlias := astnode.Content(v.Key).(*ast.AliasNode); isAlias {
			return "", ""
		}

		raw := v.Key.GetPath()
		if _, renamed := renames[raw]; renamed {
			return "", ""
		}

		parent, isEmpty := strings.CutSuffix(raw, ".")
		step := `'\'\''`

		if !isEmpty {
			mapping, ok := parentOf[v]
			if !ok {
				return "", ""
			}

			segment, ok := strings.CutPrefix(raw, mapping+".")
			if !ok {
				return "", ""
			}

			text := keyPathText(segment)
			if !misreadKeyText(text) {
				return "", ""
			}

			parent, step = mapping, quotedKeyStep(text)
		}

		// A key in the value of an alias key takes a path below the new
		// path of that alias key. MapKey compares the renamed path of each
		// comment with the path that this returns.
		path, ok := rename(raw, false)
		if !ok {
			return raw, ""
		}

		path = spell(path)

		parent, ok = rename(parent, true)
		if !ok {
			return path, ""
		}

		parent = spell(parent)

		key, ok := cut(parent)
		if !ok || strings.HasSuffix(key, ".") {
			return path, ""
		}

		return path, key + "." + step
	}

	// EntryRename returns the rename of the key of v that applies only
	// inside v. It does so for a key that shared holds, and for a key that
	// is a collection that decodes, in flow style or in block style. It
	// reports false for any other key. A decode names a collection key by
	// the [fmt.Sprint] text of its value, such as `[a b]` or `map[a:b]`. The
	// parser gives the key the source text of the collection in its path.
	entryRename := func(v *ast.MappingValueNode) (entryKeyRename, bool) {
		if astnode.IsNil(v.Key) {
			return entryKeyRename{}, false
		}

		switch astnode.Content(v.Key).(type) {
		case *ast.MappingNode, *ast.SequenceNode:
		default:
			if !shared[v] {
				return entryKeyRename{}, false
			}
		}

		mapping, ok := parentOf[v]
		if !ok {
			return entryKeyRename{}, false
		}

		name, ok := keys.Key(v.Key)
		if !ok {
			return entryKeyRename{}, false
		}

		raw, ok := rename(v.Key.GetPath(), false)
		if !ok {
			return entryKeyRename{}, false
		}

		parent, ok := rename(mapping, true)
		if !ok {
			return entryKeyRename{}, false
		}

		parent = spell(parent)

		step, last := keyStep(name)
		r := entryKeyRename{escaped: last}

		if r.escaped {
			if key, ok := cut(parent); ok && !strings.HasSuffix(key, ".") {
				r.key = key + "." + step
			}
		}

		r.raw, r.path = raw, parent+"."+step

		return r, true
	}

	// Later holds each entry that the map files under the key of an
	// earlier entry of its mapping whose key has another path, such as
	// `null` after `~`. While the walk is in such an entry, sealFrom holds
	// the offset of its first token, or -1 otherwise.
	later := map[*ast.MappingValueNode]bool{}
	sealFrom := -1

	// Seal fills later for the entries of values, the entries of one
	// mapping, after record has filled renames for them. Two keys with one
	// path and one name share their comments, so seal marks only a key
	// whose path differs from that of the earlier key.
	seal := func(values []*ast.MappingValueNode) {
		first := map[string]string{}

		for _, v := range values {
			if v == nil || astnode.IsNil(v.Key) || astnode.IsMergeKey(v.Key) {
				continue
			}

			raw := v.Key.GetPath()

			key, ok := "", false
			if r, renamed := entryRename(v); renamed {
				key, ok = r.key, r.key != ""
				if !r.escaped {
					key, ok = cut(r.path)
				}
			} else if path, spelled := recordRename(v); path != "" {
				key, ok = spelled, spelled != ""
			} else if path, renamed := rename(raw, false); renamed {
				key, ok = cut(spell(path))
			}

			if !ok {
				continue
			}

			if held, seen := first[key]; !seen {
				first[key] = raw
			} else if held != raw {
				later[v] = true
			}
		}
	}

	// MapKey returns the key of the comments at path in the map, or false
	// when the map leaves them out.
	mapKey := func(path string) (string, bool) {
		path, ok := rename(path, false)
		if !ok {
			return "", false
		}

		path = spell(path)

		key, ok := cut(path)

		// The map files the comments of the entry of a renamed key under
		// the new key. Go-yaml's path syntax does not name a value below
		// that key, so the map leaves out the comments of the paths below
		// it.
		if under != "" {
			switch {
			case path == under:
				key, ok = underKey, underKey != ""
			case strings.HasPrefix(path, under):
				ok = false
			}
		}

		return key, ok
	}

	// File puts c under key, in place of the comment of its kind that key
	// holds.
	file := func(key string, c *yaml.Comment) {
		comments[key] = slices.DeleteFunc(comments[key], func(held *yaml.Comment) bool {
			return held.Position == c.Position
		})
		comments[key] = append(comments[key], c)
		slices.SortStableFunc(comments[key], func(a, b *yaml.Comment) int {
			return cmp.Compare(a.Position, b.Position)
		})
	}

	add := func(path string, c *yaml.Comment) {
		key, ok := mapKey(path)
		if !ok {
			return
		}

		for _, held := range comments[key] {
			if held.Position == c.Position {
				return
			}
		}

		file(key, c)
	}

	// LineTokens holds the tokens of the line comments under each key. Two
	// nodes at one path can each hold a line comment, such as a tag and
	// the value below it, or a key and its value on a later line. Two
	// nodes can also hold groups of the same tokens, such as the key and
	// the empty value of a flow mapping entry without a `:`.
	lineTokens := map[string][]*token.Token{}

	// AddLine files the comments of group as the line comment at path. It
	// joins them with the line comment that the map holds at path, in the
	// order of the comments in the document, and skips each comment that
	// the line comment holds already.
	addLine := func(path string, group *ast.CommentGroupNode) {
		key, ok := mapKey(path)
		if !ok {
			return
		}

		toks := lineTokens[key]

		// The comments of an earlier entry that the map names under the
		// same key keep that key.
		if sealFrom >= 0 && slices.ContainsFunc(toks, func(tok *token.Token) bool {
			return tok.Position.Offset < sealFrom
		}) {
			return
		}

		for _, c := range group.Comments {
			if !slices.Contains(toks, c.Token) {
				toks = append(toks, c.Token)
			}
		}

		slices.SortStableFunc(toks, func(a, b *token.Token) int {
			return cmp.Or(
				cmp.Compare(a.Position.Line, b.Position.Line),
				cmp.Compare(a.Position.Column, b.Position.Column),
			)
		})

		lineTokens[key] = toks

		texts := make([]string, 0, len(toks))
		for _, tok := range toks {
			texts = append(texts, tok.Value)
		}

		file(key, &yaml.Comment{Texts: texts, Position: yaml.CommentLinePosition})
	}

	// AddHeadOrLine files the comment that [headOrLineComment] gives n.
	// When that comment is a head comment, it also files the line comment
	// that [lineCommentsAfterHead] gives n, such as one that go-yaml's
	// parser drops.
	addHeadOrLine := func(path string, n ast.Node, c *yaml.Comment) {
		if c.Position == yaml.CommentLinePosition {
			_, own := astnode.SplitColonComment(n)
			addLine(path, own)

			return
		}

		add(path, c)

		if group := lineCommentsAfterHead(n); group != nil {
			addLine(n.GetPath(), group)
		}
	}

	// AddMappingHead files the head comment c of m at path, the path of
	// its first key, where the first entry can hold a head comment of its
	// own. When the map renames that key, it files the comment where it
	// files the comments of the entry of that key.
	addMappingHead := func(m *ast.MappingNode, path string, c *yaml.Comment) {
		c = yaml.HeadComment(slices.Concat(c.Texts, firstEntryHead(m.Values[0], path))...)

		if under == "" {
			if r, ok := entryRename(m.Values[0]); ok {
				spells = append(spells, r.keySpelling)

				defer func() { spells = spells[:len(spells)-1] }()

				if r.escaped {
					under, underKey = r.path, r.key

					defer func() { under, underKey = "", "" }()
				}
			} else if keyPath, key := recordRename(m.Values[0]); keyPath != "" {
				under, underKey = keyPath, key

				defer func() { under, underKey = "", "" }()
			}
		}

		add(path, c)
	}

	// HoldsColon reports whether the walk holds the ":" before colon, the
	// comment of the colon above a node, as [astnode.SplitColonComment]
	// finds it. The walk does not hold that ":" when it starts at the
	// node, or at an anchor or a tag above it. It holds the ":" when it
	// starts at that ":", the first token of a mapping with an empty key,
	// as in "a:\n  : # c\n    b" at $.a.
	start := astnode.StartToken(node)
	holdsColon := func(colon *ast.CommentGroupNode) bool {
		mark := colon.Comments[0].Token.Prev

		return start != nil && mark.Position.Offset >= start.Position.Offset
	}

	// Taken holds the comment groups that the walk filed at the path of a
	// key from nodes below the key. The nodes that hold them skip them.
	taken := map[*ast.CommentGroupNode]bool{}

	// KeyContent holds the collection that is the key of the entry that
	// the walk entered last, or nil when that key is not a collection.
	var keyContent ast.Node

	var visit func(ast.Node) bool

	visit = func(n ast.Node) bool {
		if n.Type() == ast.CommentType {
			return false
		}

		if v, ok := n.(*ast.MappingValueNode); ok {
			if path, ok := parentOf[v]; ok {
				leave(path)
			}
		}

		// For the entry of a `<<` merge key, the decoder files the
		// comments of the entry and of the entries of each mapping that
		// the key merges. It files nothing else of the key or the value.
		if entry, ok := n.(*ast.MappingValueNode); ok && astnode.IsMergeKey(entry.Key) {
			if path, c, ok := headOrLineComment(entry); ok && !taken[entry.GetComment()] {
				addHeadOrLine(path, entry, c)
			}

			if foot := yamlparse.ValueFootComment(entry); foot != nil {
				add(foot.GetPath(), yaml.FootComment(commentTexts(foot)...))
			}

			for _, merged := range astnode.MergeValues(entry) {
				entries, _ := astnode.Entries(merged)
				for _, e := range entries {
					parentOf[e] = merged.GetPath()
				}

				// The walk does not visit a merged mapping, so it records
				// the renamed keys of the mapping here.
				if m, ok := merged.(*ast.MappingNode); ok {
					record(m.GetPath(), m.Values)
					seal(m.Values)
				}

				for _, e := range entries {
					astnode.Inspect(e, visit)
				}
			}

			return false
		}

		var (
			foot    *ast.CommentGroupNode
			entry   *ast.MappingValueNode
			spelled bool
			// The walk restores these after the entry of a renamed key.
			prevUnder, prevUnderKey = under, underKey
			prevSeal                = sealFrom
		)

		// EntryRename renames a key only in its entry, so the walk adds the
		// rename to spells before it files any comment of the entry. While
		// under is set, the map leaves out the comments below the outer key,
		// so the walk does not rename a key there.
		if v, ok := n.(*ast.MappingValueNode); ok && under == "" {
			if r, ok := entryRename(v); ok {
				entry, spelled = v, true

				spells = append(spells, r.keySpelling)

				if r.escaped {
					under, underKey = r.path, r.key
				}
			}
		}

		// The decoder files the comment of the colon above n at the key of
		// the pair, as a line comment, and the other comments of n as the
		// comments of n. A walk that does not hold the key leaves the
		// comment out.
		colon, _ := astnode.SplitColonComment(n)
		if colon != nil && !taken[n.GetComment()] && holdsColon(colon) {
			addLine(n.GetPath(), colon)
		}

		// The parser gives the nodes inside a collection key paths through
		// `?`, as in `$.?[0]`. In a comment map, such a path names a node
		// in the value of a key `"?"`, so the walk files only the comments
		// at the path of the key itself. A line comment of a flow
		// collection has that path. FlowKeyHeadComments gives the lines
		// above the bracket. The other comments belong to the first entry.
		if n == keyContent {
			path, c, ok := headOrLineComment(n)
			seq, isSeq := n.(*ast.SequenceNode)

			if ok && !taken[n.GetComment()] && c.Position == yaml.CommentLinePosition && (!isSeq || seq.IsFlowStyle) {
				addHeadOrLine(path, n, c)
			}

			return false
		}

		switch n := n.(type) {
		case *ast.SequenceNode:
			// The parser keeps the comment after a `,` of a flow sequence
			// on the entry of the item after the `,`, which the walk does
			// not visit. File it as a head comment of that item, with the
			// comment lines of the item in the order of the lines. Those
			// lines can stand before the `,` too, as in `[1\n# c\n, #
			// e\n2]`.
			if n.IsFlowStyle {
				for i, entry := range n.Entries {
					if entry.LineComment == nil || len(entry.LineComment.Comments) == 0 || i >= len(n.Values) {
						continue
					}

					item := n.Values[i]

					var tks []*token.Token

					for _, c := range entry.LineComment.Comments {
						tks = append(tks, c.Token)
					}

					tks = append(tks, firstEntryHeadTokens(item, item.GetPath())...)
					slices.SortStableFunc(tks, func(a, b *token.Token) int {
						return cmp.Compare(a.Position.Offset, b.Position.Offset)
					})

					texts := make([]string, 0, len(tks))
					for _, tk := range tks {
						texts = append(texts, tk.Value)
					}

					add(item.GetPath(), yaml.HeadComment(texts...))
				}
			}

			for i, head := range n.ValueHeadComments {
				if texts := commentTexts(head); len(texts) != 0 && i < len(n.Values) {
					item := n.Values[i]
					texts = append(texts, firstEntryHead(item, item.GetPath())...)
					add(item.GetPath(), yaml.HeadComment(texts...))
				}
			}

			// The comment on the line of the `[` or the `]` of a flow
			// sequence is a line comment of the sequence. A block sequence
			// files every comment at its first item. Go-yaml's printer
			// writes the comment on the line of its first `-` above that
			// item.
			if path, c, ok := headOrLineComment(n); ok && !taken[n.GetComment()] {
				if len(n.Values) == 0 || n.IsFlowStyle && c.Position == yaml.CommentLinePosition {
					addHeadOrLine(path, n, c)
				} else {
					item := n.Values[0]
					texts := append(slices.Clone(c.Texts), firstEntryHead(item, item.GetPath())...)
					add(item.GetPath(), yaml.HeadComment(texts...))

					if group := lineCommentsAfterHead(n); group != nil {
						addLine(n.GetPath(), group)
					}
				}
			}

			if texts := commentTexts(n.FootComment); len(texts) != 0 {
				add(n.FootComment.GetPath(), yaml.FootComment(texts...))
			}

			return true

		case *ast.MappingKeyNode:
			if group := droppedLineComment(n); group != nil {
				addLine(n.GetPath(), group)
			}

			if groups, texts := flowKeyHeadComments(n); len(groups) != 0 {
				for _, g := range groups {
					taken[g] = true
				}

				add(n.GetPath(), yaml.HeadComment(texts...))

				// A tag, an anchor, or a collection whose group the key
				// took skips addHeadOrLine, so file the comments on its
				// line here.
				for prop := n.Value; !astnode.IsNil(prop); {
					if taken[prop.GetComment()] {
						if group := lineCommentsAfterHead(prop); group != nil {
							addLine(n.GetPath(), group)
						}
					}

					switch p := prop.(type) {
					case *ast.TagNode:
						prop = p.Value
					case *ast.AnchorNode:
						prop = p.Value
					default:
						prop = nil
					}
				}
			}

		case *ast.MappingNode:
			foot = n.FootComment

			for _, e := range n.Values {
				parentOf[e] = n.GetPath()
			}

			record(n.GetPath(), n.Values)
			seal(n.Values)

		case *ast.MappingValueNode:
			foot = yamlparse.ValueFootComment(n)

			keyContent = nil

			switch c := astnode.Content(n.Key).(type) {
			case *ast.MappingNode, *ast.SequenceNode:
				keyContent = c
			}

			// The first renamed key above a path renames it, so a key
			// below another renamed key keeps its path, and the map leaves
			// out its comments.
			if under == "" && entry == nil {
				if path, key := recordRename(n); path != "" {
					entry = n
					under, underKey = path, key
				}
			}

			if later[n] {
				if tok := astnode.StartToken(n); tok != nil {
					entry = n
					sealFrom = tok.Position.Offset
				}
			}
		}

		if path, c, ok := headOrLineComment(n); ok && !taken[n.GetComment()] {
			if m, isMap := n.(*ast.MappingNode); isMap && c.Position == yaml.CommentHeadPosition && len(m.Values) != 0 {
				addMappingHead(m, path, c)

				if group := lineCommentsAfterHead(m); group != nil {
					addLine(m.GetPath(), group)
				}
			} else {
				addHeadOrLine(path, n, c)
			}
		}

		if texts := commentTexts(foot); len(texts) != 0 {
			add(foot.GetPath(), yaml.FootComment(texts...))
		}

		// The walk visits the key and the value of a renamed key's entry
		// while under is set, so add knows the paths of that entry. It
		// visits those of a later entry under the key of an earlier one
		// while sealFrom is set, so addLine keeps the earlier comments.
		if entry != nil {
			astnode.Inspect(entry.Key, visit)
			astnode.Inspect(entry.Value, visit)

			if spelled {
				spells = spells[:len(spells)-1]
			}

			under, underKey = prevUnder, prevUnderKey
			sealFrom = prevSeal

			return false
		}

		// The value of a block scalar holds the comments of the block
		// scalar when the block scalar holds the comment of the colon
		// above it. The walk filed them with the block scalar.
		if _, ok := n.(*ast.LiteralNode); ok {
			return false
		}

		return true
	}

	astnode.Inspect(node, visit)

	return comments
}

// pathSpecialChars holds the characters that make go-yaml's parser put the
// text of a key between single quotes in the path of the key.
const pathSpecialChars = "$*.[]"

// quotedKeyStep returns the step of a path that names the key whose text
// is text, as a quoted step that [yaml.PathString] reads back as text. It
// returns the step without the `.` before it. A text of two or more
// characters that starts and ends with `'` gets one more pair of `'`
// around it, because go-yaml strips one pair from such a step. Then each
// `\` becomes `\\`, and each `'` becomes `\'`. The step is the result in
// single quotes. For the text `'x'`, the step is:
//
//	'\'\'x\'\''
func quotedKeyStep(text string) string {
	if len(text) >= 2 && strings.HasPrefix(text, "'") && strings.HasSuffix(text, "'") {
		text = "'" + text + "'"
	}

	text = strings.ReplaceAll(text, `\`, `\\`)
	text = strings.ReplaceAll(text, `'`, `\'`)

	return "'" + text + "'"
}

// keyPathText returns the text of the key whose step in a path from
// go-yaml's parser is segment. The parser puts a text between single
// quotes when it holds one of [pathSpecialChars], and it leaves any other
// text as it is.
func keyPathText(segment string) string {
	if inner, ok := strings.CutPrefix(segment, "'"); ok && len(segment) >= 2 {
		if inner, ok = strings.CutSuffix(inner, "'"); ok && strings.ContainsAny(inner, pathSpecialChars) {
			return inner
		}
	}

	return segment
}

// misreadKeyText reports whether [yaml.PathString] reads the step that
// go-yaml's parser gives the key text as another key. It misreads a step
// that starts with `'` as a quoted key that ends at the next `'`. It also
// misreads a `'` or a `\` in a step that the parser quotes, because the
// parser escapes neither.
func misreadKeyText(text string) bool {
	return strings.HasPrefix(text, "'") ||
		strings.ContainsAny(text, pathSpecialChars) && strings.ContainsAny(text, `'\`)
}

// keySpelling holds the paths of a key that [commentMap] renames only
// inside the entry of the key. The raw path is the path that the walk takes
// for the key, and the new path names the key that a decode gives.
type keySpelling struct {
	raw, path string
}

// entryKeyRename is the rename of a key in [commentMap] that applies only
// inside the entry of the key. The key is a collection, or a scalar that an
// [aliasRename] cannot rename, because its path also covers another key of
// the mapping. Escaped reports that go-yaml's path syntax reads the step of
// the new name only as the last step of a path, as [keyStep] tells. For
// such a key, key holds the map key of the comments of its entry, or ""
// when the map leaves them out.
type entryKeyRename struct {
	key string
	keySpelling
	escaped bool
}

// aliasRename is the new path of an alias key or of a renamed scalar key
// in [commentMap]. An empty path means that no path names the key, so the
// map leaves out the comments of its entry and of its value. An exact
// rename ends in a spelling that go-yaml's path syntax takes only as the
// last step of a path, so it renames only the path of the key itself.
type aliasRename struct {
	path  string
	exact bool
}

// scalarText returns the text of held, the content of the anchor of an
// alias key, when held is a scalar that a path can name. It reports false
// for a mapping, a sequence, another alias, and a block scalar without
// content. No path names the key that a decode reads from such a node.
func scalarText(held ast.Node) (string, bool) {
	switch c := astnode.Content(held).(type) {
	case *ast.AliasNode:
		// An alias implements [ast.ScalarNode], but its text is the name
		// of an anchor.
		return "", false
	case *ast.LiteralNode:
		// The token of a block scalar is its header, such as `|`.
		if c.Value == nil {
			return "", false
		}

		return c.Value.Value, true

	case ast.ScalarNode:
		tk := c.GetToken()
		if tk == nil {
			return "", false
		}

		return tk.Value, true
	}

	return "", false
}

// keyStep returns the step of a path that names the key name, without the
// `.` before it. The step is name, in single quotes when it holds `$`,
// `*`, `.`, `[`, or `]`, as go-yaml's parser quotes the step of a key. A
// name that [yaml.PathString] misreads in that step, as [misreadKeyText]
// tells, takes the spelling of [quotedKeyStep] instead. An empty name
// takes the spelling of an empty key.
//
// The bool reports whether go-yaml's path syntax reads the step only as
// the last step of a path. The syntax reads the spelling of an empty key
// and each step that holds an escape that way.
func keyStep(name string) (string, bool) {
	switch {
	case name == "":
		return `'\'\''`, true
	case misreadKeyText(name):
		return quotedKeyStep(name), true
	}

	return parsedKeyStep(name), false
}

// parsedKeyStep returns the step that go-yaml's parser gives a key whose
// text is text, without the `.` before it. The parser puts the text
// between single quotes when it holds one of [pathSpecialChars].
func parsedKeyStep(text string) string {
	if strings.ContainsAny(text, pathSpecialChars) {
		return "'" + text + "'"
	}

	return text
}

// flowKeyHeadComments returns the comment groups that stand between the
// `?` or the properties of key and the opening bracket of its node, in
// document order. It also returns the texts of their comments above the
// token of the node that holds each group. It returns nil for a key whose
// node is not a flow collection.
//
// The parser gives each group of lines between two properties to the inner
// property. It gives the lines above the bracket to the first pair of a
// flow mapping with entries, and to the collection otherwise. The paths of
// the pair and of the items of the collection run through `?`. The
// function takes a group only when its first comment stands on a line
// above the token of the node that holds it. The group also holds the
// comments on the line of that token or after it, such as the comment
// after the bracket, which [lineCommentsAfterHead] finds.
func flowKeyHeadComments(key *ast.MappingKeyNode) ([]*ast.CommentGroupNode, []string) {
	var (
		groups []*ast.CommentGroupNode
		texts  []string
		node   = key.Value
	)

	above := func(group *ast.CommentGroupNode, tok *token.Token) bool {
		if len(commentTexts(group)) == 0 || tok == nil {
			return false
		}

		var head []string

		for _, c := range group.Comments {
			if c.Token.Position.Line < tok.Position.Line {
				head = append(head, c.Token.Value)
			}
		}

		if len(head) == 0 || group.Comments[0].Token.Position.Line >= tok.Position.Line {
			return false
		}

		texts = append(texts, head...)

		return true
	}

	for {
		var value ast.Node

		switch n := node.(type) {
		case *ast.TagNode:
			value = n.Value

		case *ast.AnchorNode:
			value = n.Value

		case *ast.SequenceNode:
			if !n.IsFlowStyle {
				return nil, nil
			}

			if above(n.GetComment(), n.GetToken()) {
				groups = append(groups, n.GetComment())
			}

			return groups, texts

		case *ast.MappingNode:
			if !n.IsFlowStyle {
				return nil, nil
			}

			group := n.GetComment()
			if group == nil && len(n.Values) != 0 {
				group = n.Values[0].GetComment()
			}

			if above(group, n.GetToken()) {
				groups = append(groups, group)
			}

			return groups, texts

		default:
			return nil, nil
		}

		if above(node.GetComment(), node.GetToken()) {
			groups = append(groups, node.GetComment())
		}

		node = value
	}
}

// firstEntryHead returns the texts of the head comments that
// [headOrLineComment] gives item at path. It reads through each anchor and
// tag of item to the value below, and it stops at a sequence with items. It
// returns an empty slice when it does not find a head comment there.
func firstEntryHead(item ast.Node, path string) []string {
	tks := firstEntryHeadTokens(item, path)

	texts := make([]string, 0, len(tks))
	for _, tk := range tks {
		texts = append(texts, tk.Value)
	}

	return texts
}

// firstEntryHeadTokens returns the comment tokens of the head comments
// that [firstEntryHead] reads, in the order of firstEntryHead.
func firstEntryHeadTokens(item ast.Node, path string) []*token.Token {
	var tks []*token.Token

	for !astnode.IsNil(item) {
		if seq, ok := item.(*ast.SequenceNode); ok && len(seq.Values) != 0 {
			return tks
		}

		if p, c, ok := headOrLineComment(item); ok && c.Position == yaml.CommentHeadPosition && p == path {
			head, _ := splitComments(item)
			tks = append(tks, head...)
		}

		switch n := item.(type) {
		case *ast.TagNode:
			item = n.Value
		case *ast.AnchorNode:
			item = n.Value
		default:
			return tks
		}
	}

	return tks
}

// headOrLineComment returns the comment of node and the path under which
// [commentMap] files it. The comments of node above the line of its token
// give a head comment. A comment group whose first comment stands on or
// after that line gives one line comment that holds every text of the
// group. When comment lines above the token start the group, the head
// comment leaves out the comments on or after that line, as
// [splitComments] tells. [lineCommentsAfterHead] gives those comments. It
// reports false when node does not hold a comment. [commentMap] files a
// head comment of a sequence with items, and every comment of a block
// sequence with items, at the first item instead.
func headOrLineComment(n ast.Node) (string, *yaml.Comment, bool) {
	head, line := splitComments(n)

	switch {
	case len(head) == 0 && len(line) == 0:
		return "", nil, false
	case len(head) == 0:
		return n.GetPath(), &yaml.Comment{Texts: tokenValues(line), Position: yaml.CommentLinePosition}, true
	}

	path := n.GetPath()

	switch n := n.(type) {
	case *ast.MappingNode:
		if len(n.Values) != 0 {
			path = n.Values[0].Key.GetPath()
		}

	case *ast.MappingValueNode:
		path = n.Key.GetPath()
	}

	return path, yaml.HeadComment(tokenValues(head)...), true
}

// splitComments returns the comments of n, without the comment of the
// colon above n, split at the line of the token of n. Head holds those
// above that line, and line holds those on it or after it. The parser
// keeps the line comment of a node below comment lines after those lines,
// in one group, as in "a:\n  # h\n  1 # v". When a comment stands above that
// line, a block sequence gives every comment as head, because [commentMap]
// files them all at its first item.
func splitComments(n ast.Node) ([]*token.Token, []*token.Token) {
	_, group := astnode.SplitColonComment(n)
	tok := n.GetToken()

	if len(commentTexts(group)) == 0 || tok == nil {
		return nil, nil
	}

	var head, line []*token.Token

	for _, c := range group.Comments {
		if c.Token.Position.Line < tok.Position.Line {
			head = append(head, c.Token)
		} else {
			line = append(line, c.Token)
		}
	}

	if seq, ok := n.(*ast.SequenceNode); ok && !seq.IsFlowStyle && len(head) != 0 {
		return append(head, line...), nil
	}

	return head, line
}

// lineCommentsAfterHead returns the comments of n on the line of its token
// or after it, when comment lines above that token start the group of n,
// with the comment that [droppedLineComment] finds. It returns nil when no
// such comment stands there. [commentMap] files them as a line comment at
// the path of n.
func lineCommentsAfterHead(n ast.Node) *ast.CommentGroupNode {
	head, line := splitComments(n)
	if len(head) == 0 {
		line = nil
	}

	if dropped := droppedLineComment(n); dropped != nil && !slices.Contains(line, dropped.Comments[0].Token) {
		line = append(line, dropped.Comments[0].Token)
	}

	if len(line) == 0 {
		return nil
	}

	return ast.CommentGroup(line)
}

// tokenValues returns the value of each token of tks.
func tokenValues(tks []*token.Token) []string {
	texts := make([]string, 0, len(tks))
	for _, tk := range tks {
		texts = append(texts, tk.Value)
	}

	return texts
}

// droppedLineComment returns the comment after the token of n on its last
// line, or after the closing bracket of n when n is a flow collection. For
// an explicit key, it returns the comment directly after the `?`, as in
// "? # d\n  a", and not the comment after a key on the line of the `?`. It
// returns nil when no comment stands there, or when n is not a scalar, an
// alias, an anchor, a tag, a flow collection, or an explicit key.
//
// Go-yaml's parser gives a node with comment lines above it those lines as
// its comment group, in place of the comment on its line. So for `a:`,
// `  # h`, and `  1 # v`, go-yaml's scalar holds ` h`, and no node holds
// ` v`. The parser copy keeps ` v` after ` h` in the group of the scalar.
// It drops that comment only on the header line of a block scalar, as in
// `a:`, `  # h`, `  | # v`, and `    b`. The caller passes an explicit key
// or a node whose group holds such comment lines. The returned comment can
// be one that n holds, so the caller files each comment once.
func droppedLineComment(n ast.Node) *ast.CommentGroupNode {
	var tok *token.Token

	switch n := n.(type) {
	case ast.ScalarNode:
		tok = n.GetToken()
	case *ast.SequenceNode:
		if n.IsFlowStyle {
			tok = n.End
		}

	case *ast.MappingNode:
		if n.IsFlowStyle {
			tok = n.End
		}

	case *ast.MappingKeyNode:
		tok = n.Start
	}

	if tok == nil || tok.Next == nil {
		return nil
	}

	// A plain or quoted scalar on several lines takes the comment on its
	// last line.
	line := tok.Position.Line

	switch tok.Type {
	case token.StringType, token.SingleQuoteType, token.DoubleQuoteType:
		line += lineend.CountBreaks(strings.Trim(tok.Origin, " \t\r\n"))
	default:
	}

	next := tok.Next
	if next.Type != token.CommentType || next.Position.Line != line {
		return nil
	}

	return ast.CommentGroup([]*token.Token{next})
}

// commentTexts returns the text of each comment of group, or nil for a
// group without comments.
func commentTexts(group *ast.CommentGroupNode) []string {
	if group == nil {
		return nil
	}

	texts := make([]string, 0, len(group.Comments))
	for _, c := range group.Comments {
		texts = append(texts, c.Token.Value)
	}

	return texts
}

// holdsCollection reports whether node holds a mapping or a sequence under
// its anchors, its tags, and its aliases. It reads each alias as the
// go-yaml decoder does, through [document.resolveAlias]. It reports false
// at an alias that the resolver does not bind or that the walk has
// followed already.
func (n *Node) holdsCollection(node ast.Node) bool {
	followed := map[*ast.AliasNode]bool{}

	for {
		switch v := node.(type) {
		case *ast.TagNode:
			node = v.Value

		case *ast.AnchorNode:
			node = v.Value

		case *ast.AliasNode:
			held, ok := n.doc.resolveAlias(v)
			if !ok || followed[v] {
				return false
			}

			followed[v] = true
			node = held

		case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
			return true

		default:
			return false
		}
	}
}

// holdsUnbound reports whether node holds, under its anchors and its tags,
// an alias that [document.resolveAlias] does not bind.
func (n *Node) holdsUnbound(node ast.Node) bool {
	alias, ok := astnode.Content(node).(*ast.AliasNode)
	if !ok {
		return false
	}

	_, bound := n.doc.resolveAlias(alias)

	return !bound
}

// takesNode reports whether base, the type that a target reaches through
// its pointers, holds a node of the document. It reports true for
// [ast.Node] and for each node type of the go-yaml ast package, as
// [unmarshaler.IsSyntaxNode] reports it.
func takesNode(base reflect.Type) bool {
	return base == reflect.TypeFor[ast.Node]() || unmarshaler.IsSyntaxNode(base)
}

// tagsAlias reports whether node, under any anchor on it, is a tag over an
// alias, which can also carry an anchor.
func tagsAlias(node ast.Node) bool {
	if anchor, ok := node.(*ast.AnchorNode); ok {
		node = anchor.Value
	}

	tag, ok := node.(*ast.TagNode)
	if !ok {
		return false
	}

	value := tag.Value
	if anchor, ok := value.(*ast.AnchorNode); ok {
		value = anchor.Value
	}

	_, ok = value.(*ast.AliasNode)

	return ok
}

// refusesNullOnWalk reports whether node leads, through its tags, anchors,
// and aliases, to a tag that refuses a null, such as "!!int". The decoder
// fails on a null under such a tag, below the root as at the root. The
// walk reads each alias as the go-yaml decoder does, through
// [document.resolveAlias]. It stops at an alias that the resolver does not
// bind or that the walk has followed already. It also stops at a core
// "!!null" tag, because the decoder reads the null there and does not read
// a tag further down.
func (n *Node) refusesNullOnWalk(node ast.Node) bool {
	followed := map[*ast.AliasNode]bool{}

	for {
		switch v := node.(type) {
		case *ast.TagNode:
			if refusesNull(v) {
				return true
			}

			if astnode.IsNullTag(v) {
				return false
			}

			node = v.Value

		case *ast.AnchorNode:
			node = v.Value

		case *ast.AliasNode:
			held, ok := n.doc.resolveAlias(v)
			if !ok || followed[v] {
				return false
			}

			followed[v] = true
			node = held

		default:
			return false
		}
	}
}

// refusesNull reports whether the decoder fails on a null under tag. A tag
// of a number, a boolean, or a time does. A "!!str" tag reads a null that
// the document does not write as "", and a "!!binary" tag reads it as empty
// bytes. Both read a written null by its text. A "!!" tag of a %TAG
// directive with a custom prefix reads every null as "". So none of them
// refuses a null.
func refusesNull(tag *ast.TagNode) bool {
	if tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return false
	}

	switch yamlscan.NodeTag(tag) {
	case token.IntegerTag, token.FloatTag, token.BooleanTag,
		token.TimestampTag:
		return true
	default:
		return false
	}
}

// decodeUnbound decodes node into v with cfg and returns the error for the
// Node to bind. A node without content or a null leaves v as it is, so
// defaults survive, but an untagged null clears a pointer or interface. A
// v of the go-yaml type of the null or of its tag, such as [ast.NullNode] or
// [ast.TagNode], gets a copy of the node. A pointer to such a type and an
// [ast.Node] get the node itself. The type of v, or the type that it points
// to, can have an unmarshaler, as [unmarshaler.Options.Calls] reports it.
// The decoder then calls the unmarshaler at a tagged null, and at an
// untagged null where [Node.unmarshalsNull] reports true.
func (n *Node) decodeUnbound(ctx context.Context, node ast.Node, v any, cfg decodeConfig) error {
	// A context that has ended stops the decode before the decoder reads
	// any node.
	err := ctx.Err()
	if err != nil {
		return err //nolint:wrapcheck // The caller binds the error.
	}

	value, _ := n.readContent(node)

	// A document body or a Node at an alias that reads a reference
	// document holds the alias. The decode reads the content of its anchor
	// there, so the tests for a null read that content, with any tag on
	// it. A Node at an alias inside its own anchor holds the alias too, and
	// the content that readContent gives there is a null.
	null := astnode.IsNil(value) || value.Type() == ast.NullType
	typ := reflect.TypeOf(v).Elem()
	kind := typ.Kind()

	// IsTaggedNull does not look up an alias, so it reports "!!null *k" as
	// a null. The decoder refuses the tag when k holds a collection or when
	// the alias does not have an anchor, so that decode runs.
	tagged := astnode.IsTaggedNull(value) && !n.holdsCollection(value) && !n.holdsUnbound(value)

	cfg.unmarshalers = cfg.unmarshalers.Refusing()

	base := unmarshaler.Base(typ)
	calls := cfg.unmarshalers.Calls(base)
	copied := !calls && yamldecode.CopiesNode(typ, value)
	nodeTarget := !calls && takesNode(base)
	holdsNil := kind == reflect.Pointer || kind == reflect.Interface

	// A target that takes a node of the document can get the tag of a
	// tagged null, or a node under the tag. So ReadsNull decides below
	// whether such a root leaves the target as it is. A type with an
	// unmarshaler reads every tagged null through it.
	if !astnode.HasContent(node) ||
		!calls && (tagged && !nodeTarget || !copied && null && !holdsNil) {
		return nil
	}

	// Below the root, the decoder does not call the unmarshaler of a type
	// at an untagged null without an anchor. At the root, the decoder calls
	// it at every null, so such a root does not reach the decoder.
	if null && calls {
		if !n.unmarshalsNull(typ) {
			if holdsNil {
				reflect.ValueOf(v).Elem().SetZero()
			}

			return nil
		}

		// The unmarshaler fills a value, as it does for any other node.
		null = false
	}

	// The decoder reports every problem of the document. It accepts each
	// known key of cfg.
	var unknown fieldReports

	opts := []yamldecode.DecodeOption{yamldecode.CollectErrors()}
	if cfg.unknownFields == UnknownFieldsWarn {
		opts = append(opts, yamldecode.ReportUnknownField(unknown.add))
	}

	if allow := n.allowKnownKeys(cfg); allow != nil {
		opts = append(opts, allow)
	}

	// The decoder starts each value that it creates from the defaults of
	// its type. The decode passes the option without defaults too. The
	// option keeps the start of an inline field that the outer struct
	// names. It has an alias decode its anchor again when its place starts
	// from another value. A target that [Node.DecodeInto] fills needs both
	// rules.
	opts = append(opts, cfg.defaults.startOption())

	budget, bounded := n.aliasBudget()
	if bounded {
		opts = append(opts, budget)
	}

	scope := &decodeScope{doc: n.doc, node: node}

	opts = append(opts, yamldecode.CallbackError(func(err error) error {
		return scope.give(n.newCallbackError(err))
	}))

	dec := n.newDecoder(cfg, opts...)
	root := n.readRoot(node)

	// An alias reads the content of its anchor. So an [ast.AnchorNode]
	// target does not get the anchor of a reference document that readRoot
	// returns for the alias.
	if _, ok := root.(*ast.AnchorNode); ok && nodeTarget && base == reflect.TypeFor[ast.AnchorNode]() {
		root = node
	}

	// The decoder reads a tag over a null as null in a struct, a map, a
	// slice, an array, or a pointer to one. It does so even when the tag
	// converts the null, as "!!str" does. Such a root is a tagged null, so
	// it leaves v as it is, as a root at "!!null" does. A written null
	// under "!!str" or "!!binary", as in "!!str ~", is the exception. It
	// reads by its text, so such a root fails those targets as "!!str ''"
	// does. A tag that refuses a null, such as "!!int", fails the decode,
	// as it does below the root. ReadsNull reports false for a target that
	// gets the tag or a node under it, so the decoder reads such a root
	// into it.
	if (tagged || astnode.IsConvertedNull(value)) && dec.ReadsNull(ctx, typ, root) {
		return nil
	}

	// The decoder reads a tag over an alias as null below the root when
	// the alias reads a null or leads back to the anchor that it names.
	// Such a root is a tagged null. So it leaves v as it is, as a root at
	// "!!null" does. A tag on the way that refuses a null, such as
	// "!!int", fails the decode, as it does below the root.
	if tagsAlias(value) && !n.refusesNullOnWalk(root) && dec.ReadsNull(ctx, typ, root) {
		return nil
	}

	// A pointer root that the decoder reads as null keeps target at v, so
	// the decoder can set the pointer to nil. Such a root holds an alias
	// inside the anchor that it names, or an alias that leads to a null.
	// The unmarshaler of a type reads each null that gets here, so a pointer
	// to such a type does not become nil.
	if kind == reflect.Pointer && !calls && dec.ReadsNull(ctx, typ, root) {
		null = true
	}

	// For a null, the decoder sets *v to nil, to a copy of the null, or to
	// the null itself.
	target := v

	if !null {
		target, err = startTarget(v, cfg, node)
		if err != nil {
			return err
		}
	}

	// The recover turns a panic in the go-yaml decoder, in a value's own
	// UnmarshalYAML, or in a function of TypeDefaults into an error that
	// holds a PanicError.
	err = decodeWithRecover(ctx, dec, root, target)

	n.warnUnknownFields(ctx, unknown.found, scope, err)

	expansion := n.expansionError(err)
	if expansion != nil {
		return expansion
	}

	return n.decodeErrors(err, scope)
}

// unmarshalsNull reports whether a value of type typ below the root, at the
// untagged null of n, gets the value that the unmarshaler of its type sets.
// The decoder calls the unmarshaler at a null under an anchor, and at an
// alias of that anchor. An alias inside its own anchor reads as a null
// without the unmarshaler. The decoder also calls the unmarshaler at a null
// that is a key of a map, unless typ is a pointer, which is nil there.
func (n *Node) unmarshalsNull(typ reflect.Type) bool {
	if n.base.IsKey() && typ.Kind() != reflect.Pointer {
		return true
	}

	// The node is the content of the anchor for an alias of the document. It
	// is the alias itself for an alias of a reference document and for an
	// alias inside its own anchor.
	node := n.valueNode()
	switch node := node.(type) {
	case *ast.AnchorNode:
		return true
	case *ast.AliasNode:
		return !n.doc.state.Facts().Enclosed[node]
	}

	// The node of a value below the root does not hold the anchor on it.
	return slices.ContainsFunc(n.doc.state.Facts().Anchors, func(a aliasing.AnchorFact) bool {
		return a.Node.Value == node
	})
}

// aliasBudget returns the [yamldecode.AliasBudget] of a decode of n, which
// bounds the text that the decoder writes for aliases by the
// [aliasing.Budget] of the document. It reports false when the alias limit
// of the document is off or the Budget does not hold a bound.
// [Node.CheckAliasLimit] bounds the nodes that a decode reads through
// aliases, so the budget leaves the node bound off.
func (n *Node) aliasBudget() (yamldecode.DecodeOption, bool) {
	state := n.doc.state
	if state == nil || !state.AliasLimit() {
		return nil, false
	}

	b := state.Budget()
	if b == (aliasing.Budget{}) {
		return nil, false
	}

	text, depth := b.Bytes, b.Depth
	if text <= 0 {
		text = math.MaxInt
	}

	if depth <= 0 {
		depth = math.MaxInt
	}

	return yamldecode.AliasBudget(math.MaxInt, text, depth), true
}

// expansionError returns err, the error of a decode of n, as an
// [*aliasing.ExpansionError] when the text that the decoder wrote for
// aliases passed a bound of the [aliasing.Budget] of the document. It
// returns nil otherwise.
func (n *Node) expansionError(err error) *aliasing.ExpansionError {
	budget, ok := errors.AsType[*yamldecode.AliasBudgetError](err)
	if !ok {
		return nil
	}

	b := n.doc.state.Budget()
	if budget.Depth {
		return &aliasing.ExpansionError{Alias: budget.Alias, Limit: b.Depth, Depth: true}
	}

	return &aliasing.ExpansionError{Alias: budget.Alias, Limit: b.Bytes}
}

// knownKeys returns the token of each known key of cfg that the document
// of n holds below the node of n. An `@` known key reads from the node of
// n, and a known key with a wildcard names every entry that it selects, as
// [WithAllowedFields] describes. A known key that a path reaches through
// an alias or a `<<` merge key lies in the anchored mapping. It returns
// nil for a decode under [UnknownFieldsIgnore], which does not report any
// unknown field.
func (n *Node) knownKeys(cfg decodeConfig) map[*token.Token]bool {
	if cfg.unknownFields == UnknownFieldsIgnore || len(cfg.knownKeys) == 0 {
		return nil
	}

	res := n.doc.pathResolver()
	keys := make(map[*token.Token]bool, len(cfg.knownKeys))

	for _, p := range cfg.knownKeys {
		if last, ok := p.Last(); ok && last.Kind == paths.SelectorKey {
			p, _ = p.Parent()
		}

		matches, err := res.Matches(n.base.Join(p))
		if err != nil {
			continue
		}

		for _, m := range matches {
			rel, ok := m.Path.CutPrefix(n.base)
			if !ok || rel.Len() == 0 {
				continue
			}

			// Only an entry of a mapping has a key to admit.
			if last, _ := rel.Last(); last.Kind != paths.SelectorChild {
				continue
			}

			tk, err := res.Token(m.Path.Key())
			if err == nil && tk != nil {
				keys[tk] = true
			}
		}
	}

	return keys
}

// allowKnownKeys returns the option that has the decoder of a decode of n
// with cfg accept each known key of cfg, as [Node.knownKeys] finds them.
// The decoder accepts such a key at every read of its mapping, through
// each alias and each `<<` merge key, wherever a struct does not have a
// field for it. It matches the token of each key that it reads. So a key
// of a reference document from [WithReferences] at the line and the column
// of a known key remains an unknown field. It returns nil when cfg does not
// admit any key.
func (n *Node) allowKnownKeys(cfg decodeConfig) yamldecode.DecodeOption {
	known := n.knownKeys(cfg)
	if len(known) == 0 {
		return nil
	}

	return yamldecode.AllowUnknownField(func(key ast.Node, _ string) bool {
		// The decoder passes the key as the mapping writes it. The path to
		// the key points under the `?` of an explicit key and under the
		// anchors and tags on it, as [astnode.KeyToken] does.
		if explicit, ok := key.(*ast.MappingKeyNode); ok {
			key = explicit.Value
		}

		return known[astnode.PathToken(key, astnode.Parent{})]
	})
}

// fieldReports gathers the unknown fields that the decoder of a decode
// under [UnknownFieldsWarn] reports, as [yamldecode.ReportUnknownField]
// hands them.
type fieldReports struct {
	// The error of each unknown field, in the order the decoder reported
	// them.
	found []error
}

// add adds err, the error of one unknown field, to u.
func (u *fieldReports) add(err error) {
	u.found = append(u.found, err)
}

// warnUnknownFields hands each unknown field of found, which the decoder
// of a decode of scope reported, to the [Warnings] collector of ctx in the
// order of the source, as [UnknownFieldsWarn] describes. It does not warn
// when ctx has ended, or when err, the error of the decode, holds a panic.
func (n *Node) warnUnknownFields(ctx context.Context, found []error, scope *decodeScope, err error) {
	if len(found) == 0 || ctx.Err() != nil || holdsPanic(err) {
		return
	}

	problems := make([]decodeProblem, 0, len(found))

	for i, e := range found {
		problem := n.decodeProblem(e, scope)
		problem.order = i
		problems = append(problems, problem)
	}

	sortProblems(problems)

	for _, problem := range problems {
		n.Warn(ctx, problem.err)
	}
}

// withoutPaths returns err, an error of a decoder under
// [yamldecode.CollectErrors], without the path of each error in it.
func withoutPaths(err error) error {
	switch found := err.(type) { //nolint:errorlint // The decoder returns these unwrapped.
	case *yamldecode.PathError:
		return found.Err
	case yamldecode.Errors:
		bare := make(yamldecode.Errors, 0, len(found))
		for _, e := range found {
			bare = append(bare, withoutPaths(e))
		}

		return bare

	default:
		return err
	}
}

// readRoot returns the node that the decoder reads for node, the node of a
// decode. At the root of a decode, the go-yaml decoder hands an
// UnmarshalText method empty text for an alias whose anchor another parse
// holds, as a reference document does. The decoder reads the anchor, as
// [Node.rootReference] gives it, in place of such an alias. An alias
// inside the anchor that names it then reads null, as it does where the
// alias lies below the root.
//
// For node itself at an alias inside the anchor that it names, the decoder
// reads the null that [Node.readContent] returns. A value of the
// [ast.Node] interface then gets that null and not the alias.
func (n *Node) readRoot(node ast.Node) ast.Node {
	read, alias := n.readContent(node)
	if alias == nil {
		return node
	}

	if n.doc.state.Facts().Enclosed[alias] {
		return read
	}

	if anchor, ok := n.rootReference(alias); ok {
		return anchor
	}

	return node
}

// rootReference returns the anchor of a reference document that alias
// reads, as [reftable.Table.Anchor] gives it. Where a tag comes before
// that anchor, as in "!!str &k 5", it returns the tag right above the
// anchor, as [reftable.Table.Value] gives it. The decoder then reads the
// tag too. Such an alias is one that the resolver of the document does not
// bind to an anchor of the document. It reports false for any other alias.
func (n *Node) rootReference(alias *ast.AliasNode) (ast.Node, bool) {
	_, err := n.doc.pathResolver().Deref(alias)
	if !errors.Is(err, paths.ErrReferenceAlias) {
		return nil, false
	}

	name, ok := astnode.Name(alias.Value)
	if !ok {
		return nil, false
	}

	refs := n.source.referenceAnchors()

	anchor, ok := refs.Anchor(name)
	if !ok {
		return nil, false
	}

	if value, ok := refs.Value(name); ok {
		if tag, ok := value.(*ast.TagNode); ok && tag.Value == ast.Node(anchor) {
			return tag, true
		}
	}

	return anchor, true
}

// rejection places err, an error that the go-yaml decoder returned for
// scope without a token of the document, at the node in scope that caused
// it. The decoder read the value of err as read describes. For a token of
// a reference document, that node is the alias that led the decoder to the
// token, as [Node.referenceRead] finds it for the steps of read. The
// result is an [*Error] that matches [ErrDecode] and [errPlaced]. Any
// other err comes back as it is.
func (n *Node) rejection(err error, scope *decodeScope, read rejectedRead) error {
	if err == nil || astnode.IsNil(scope.node) || errors.Is(err, errPlaced) || contextEnded(err) {
		return err
	}

	yamlErr, ok := err.(yaml.Error) //nolint:errorlint // A wrapped error is the unmarshaler's own.

	var at *token.Token

	if errors.Is(err, yaml.ErrExceededMaxDepth) {
		at = astnode.StartToken(scope.node)
	} else if rejected := rejectedAlias(err); rejected != nil {
		// The rejection binds at the alias that the decoder could not
		// read. An alias of a reference document binds at the alias of the
		// document that led the decoder to it.
		if n.holdsToken(rejected.Start) {
			at = rejected.Start
		} else if use, found := n.referenceRead(scope, read.steps); found {
			at = use.alias.Token
		}
	}

	if at == nil && ok {
		if len(scope.referenceAliases()) == 0 {
			return err
		}

		use, found := n.referenceRead(scope, read.steps)
		if !found {
			return n.referenceRejection(yamlErr, nil, read)
		}

		return n.referenceRejection(yamlErr, &use, read)
	}

	if at == nil {
		return err
	}

	rejected := markDecode(fmt.Errorf("decoder rejected the value: %w", err), errPlaced)

	return Invalid(rejected, AtToken(at))
}

// decodeScope is the node that the decoder of one decode read, with what
// the lookups of its rejections share. [Node.rejection] places each
// rejection on its own, and a decode can report one for each entry of a
// large mapping. So the scope lists its aliases once, and the entries of
// each mapping once. A decodeScope is not safe for concurrent use.
type decodeScope struct {
	// The document that holds node.
	doc *document
	// The node that the decoder read.
	node ast.Node
	// The index in refs of the alias with each token.
	refAt map[*token.Token]int
	// The entries of each mapping that a [stepWalk] has read.
	mappings map[ast.Node]*mappingEntries
	// The errors that the callbacks of the decode returned, by the identity
	// that a copy from [Detach] shares.
	given map[*byte]*callbackError
	// The aliases that referenceAliases returns, after its first call.
	refs []decodetree.ReferenceAlias
}

// give records each [*callbackError] of err, the error that a callback of
// the decode returns, and returns err.
func (s *decodeScope) give(err error) error {
	if s.given == nil {
		s.given = make(map[*byte]*callbackError)
	}

	switch x := err.(type) { //nolint:errorlint // The callback returns these unwrapped.
	case *callbackError:
		s.given[x.id] = x

	case yamldecode.Errors:
		for _, problem := range x {
			if problem, ok := problem.(*callbackError); ok { //nolint:errorlint // The list holds it unwrapped.
				s.given[problem.id] = problem
			}
		}
	}

	return err
}

// referenceAliases returns the aliases of a reference document that a
// decode of s reads, as [decodetree.Tree.ReferenceAliases] lists them.
func (s *decodeScope) referenceAliases() []decodetree.ReferenceAlias {
	if s.refAt == nil {
		s.refs = s.doc.tree().ReferenceAliases(s.node)

		s.refAt = make(map[*token.Token]int, len(s.refs))
		for i, ref := range s.refs {
			s.refAt[ref.Token] = i
		}
	}

	return s.refs
}

// referenceAliasAt returns the alias with the token tk among
// [decodeScope.referenceAliases], or nil when no alias has tk.
func (s *decodeScope) referenceAliasAt(tk *token.Token) *decodetree.ReferenceAlias {
	refs := s.referenceAliases()

	i, ok := s.refAt[tk]
	if !ok {
		return nil
	}

	return &refs[i]
}

// entriesOn returns the entries of mapping, a node without an anchor or a
// tag on it, that can lead a read on, as [mappingEntries.on] returns them.
// It returns nil for a node that is not a mapping.
func (s *decodeScope) entriesOn(mapping ast.Node, step yamldecode.Step) []*ast.MappingValueNode {
	entries, ok := s.mappings[mapping]
	if !ok {
		list, isMapping := astnode.Entries(mapping)
		if !isMapping {
			return nil
		}

		if s.mappings == nil {
			s.mappings = map[ast.Node]*mappingEntries{}
		}

		entries = newMappingEntries(list)
		s.mappings[mapping] = entries
	}

	return entries.on(step)
}

// mappingEntries finds the entries of one mapping that a step of a read
// can enter.
//
// Create instances with [newMappingEntries].
type mappingEntries struct {
	// The index in list of the entry that holds each node, as its key
	// without the `?` indicator or as its value.
	holding map[ast.Node]int
	// The entries of the mapping, in document order.
	list []*ast.MappingValueNode
	// The entries of list with a `<<` merge key, in order.
	merges []*ast.MappingValueNode
}

// newMappingEntries creates new [*mappingEntries] for list, the entries of
// a mapping in document order.
func newMappingEntries(list []*ast.MappingValueNode) *mappingEntries {
	m := &mappingEntries{list: list, holding: make(map[ast.Node]int, 2*len(list))}

	for i, entry := range list {
		if astnode.IsMergeKey(entry.Key) {
			m.merges = append(m.merges, entry)
		}

		for _, node := range []ast.Node{entryKey(entry), entry.Value} {
			if !astnode.IsNil(node) {
				m.holding[node] = i
			}
		}
	}

	return m
}

// on returns the entries through which step can lead, in document order.
// The entry that holds the node of step is the only one. When the mapping
// does not hold that entry, a `<<` merge key brings it in, so on returns
// each entry with a merge key.
func (m *mappingEntries) on(step yamldecode.Step) []*ast.MappingValueNode {
	if held, ok := m.holding[step.Node]; ok {
		return m.list[held : held+1]
	}

	return m.merges
}

// entryKey returns the key of entry without its `?` indicator.
func entryKey(entry *ast.MappingValueNode) ast.Node {
	if explicit, ok := entry.Key.(*ast.MappingKeyNode); ok {
		return explicit.Value
	}

	return entry.Key
}

// rejectedAlias returns the alias that err names. That alias is one that
// the decoder does not hold an anchor for, or one under a merge key that
// the decoder reads inside the anchor that it names. It returns nil for
// any other err.
func rejectedAlias(err error) *ast.AliasNode {
	if missing, ok := errors.AsType[*yamldecode.MissingAnchorError](err); ok {
		return missing.Alias
	}

	if loop, ok := errors.AsType[*yamldecode.MergeLoopError](err); ok {
		return loop.Alias
	}

	return nil
}

// rejectedRead is how the decoder of a decode read a value that it
// rejected.
type rejectedRead struct {
	// The steps to the value from the node that the decoder read, as the
	// decoder gave them. Unlike path, they continue past a key that no path
	// spells.
	steps []yamldecode.Step
	// The `$` path of the value, or of the mapping that holds a key that no
	// path spells, when the value is that key or lies below it.
	path paths.Path
	// Whether the decoder gave path. Without it, path is the path of the
	// value that the decode reads.
	pathed bool
}

// referenceUse is an alias of a reference document that led the decoder to
// a token, with the way from the anchor of the alias to that token.
type referenceUse struct {
	alias decodetree.ReferenceAlias
	// The steps from the anchor of the alias to the token. They also hold a
	// step for each merge, and for each source of a merge, that the decoder
	// reads through without a step.
	way []yamldecode.Step
}

// then returns a copy of u with step at the end of its way. It returns nil
// for a nil u.
func (u *referenceUse) then(step yamldecode.Step) *referenceUse {
	if u == nil {
		return nil
	}

	return &referenceUse{alias: u.alias, way: append(slices.Clip(u.way), step)}
}

// referenceRejection returns err, a rejection at a token of a reference
// document, as an [*Error] that matches [ErrDecode], its label, and
// [errPlaced]. The Error binds at the alias of use, the alias that led the
// decoder to the token on read, as [Node.referenceLocation] locates it. It
// has the path of read when the decoder gave that path and it binds at the
// alias. A nil use leaves the Error without a location.
func (n *Node) referenceRejection(err yaml.Error, use *referenceUse, read rejectedRead) error {
	msg, label := rejectionText(err)
	rejected := markDecode(yamlMessage(err, msg), label, errPlaced)

	if use == nil {
		return Invalid(rejected)
	}

	if read.pathed && n.bindsAt(read.path, use.alias.Token) {
		return Invalid(rejected, AtPath(read.path))
	}

	return Invalid(rejected, n.referenceLocation(*use)...)
}

// referenceRead returns the alias of the document that led the decoder into
// a reference document, with the way from the anchor of that alias. The
// argument steps holds the steps of a read in a decode of scope. The
// function reports false when the steps do not lead into a reference
// document.
//
// A [stepWalk] of the steps finds the alias by the nodes that the decoder
// read. The path of the read does not name the alias, because a later entry
// of the same key, or an entry that overrides a merged one, can take that
// path. The walk follows only the steps. So a decode that rejects a value
// through each alias of a large mapping does not test every alias for each
// rejection.
func (n *Node) referenceRead(scope *decodeScope, steps []yamldecode.Step) (referenceUse, bool) {
	w := stepWalk{n: n, scope: scope, seen: map[stepStop]bool{}}
	w.walk(scope.node, steps, nil, false)

	if w.via == nil {
		return referenceUse{}, false
	}

	return *w.via, true
}

// stepWalk finds the alias of the document through which the decoder read a
// node of a reference document on the steps of a read. The walk reads the
// nodes as the decoder does. It reads through each alias, and it reads the
// entries that a `<<` merge key brings in as entries of the mapping that
// holds the merge key. Each step holds the node that the decoder read, so
// the walk enters only the entry with that node. It does not compare names.
// A key that is a collection does not have a name, and two entries of a
// mapping, or an entry and a merged one, can have the same name.
//
// Every way that leads through the steps ends at the one node that the
// decoder read, so the walk stops at the first way that gets there. Several
// aliases can lead to that node, such as the aliases of a merge that lists
// an anchor twice. The walk then finds the first of them in the order of
// the merges.
type stepWalk struct {
	n *Node
	// The scope of the decode, whose aliases the walk finds.
	scope *decodeScope
	// The stops that the walk has read. The walk of a loop of aliases ends
	// at one of them.
	seen map[stepStop]bool
	// The node where the steps end, or nil when no way gets there.
	end ast.Node
	// The alias of the document that led the walk to end, with the way from
	// its anchor to end, or nil for a node of the document.
	via *referenceUse
}

// stepStop names a node that a [stepWalk] reads, with the way it reads it.
// The alias that led the walk there is not a part of it, because the nodes
// below do not depend on the alias. The fields together form the key of the
// stops of the walk.
//
//nolint:unused // The fields tell the keys of the map apart.
type stepStop struct {
	node ast.Node
	// The count of the steps that are left.
	left int
	// Whether the node is the value of a merge key.
	merge bool
}

// walk follows steps from node to the node where they end. The argument
// via is the alias of the document that led the walk into a reference
// document, with the way from its anchor to node. It is nil for a node of
// the document. With merge set, node is the value of a `<<` merge key, or an
// element of a sequence that the decoder reads as merged entries. When the
// steps end at an alias of the document, the walk reads through it.
func (w *stepWalk) walk(node ast.Node, steps []yamldecode.Step, via *referenceUse, merge bool) {
	stop := stepStop{node: node, left: len(steps), merge: merge}
	if astnode.IsNil(node) || w.end != nil || w.seen[stop] {
		return
	}

	w.seen[stop] = true

	// The walk enters a merge with merge set only to find the entry of a
	// step, so a step is always left there.
	if len(steps) == 0 {
		// The decoder also read the node that the alias leads to.
		if alias, ok := astnode.Content(node).(*ast.AliasNode); ok && via == nil {
			w.through(alias, steps, nil, merge)

			return
		}

		w.end, w.via = node, via

		return
	}

	switch content := astnode.Content(node).(type) {
	case *ast.AliasNode:
		w.through(content, steps, via, merge)

	case *ast.SequenceNode:
		// Below a merge, the decoder reads a sequence of mappings as merged
		// entries, also at the value of a named key. It does not give an
		// index step for such a sequence.
		if merge || !steps[0].IsIndex {
			for i, elem := range content.Values {
				w.walk(elem, steps, via.then(yamldecode.Step{Index: i, IsIndex: true}), true)
			}

			return
		}

		if i := steps[0].Index; i < len(content.Values) {
			w.walk(content.Values[i], steps[1:], via.then(steps[0]), false)
		}

	default:
		for _, entry := range w.scope.entriesOn(content, steps[0]) {
			w.entry(entry, steps, via)
		}
	}
}

// entry follows steps through entry, an entry of the mapping where steps
// start. The decoder does not give a step for a merge that it reads
// through, so entry adds one to the way of via.
func (w *stepWalk) entry(entry *ast.MappingValueNode, steps []yamldecode.Step, via *referenceUse) {
	switch steps[0].Node {
	case entryKey(entry), entry.Value:
		w.walk(steps[0].Node, steps[1:], via.then(steps[0]), false)
	default:
		w.walk(entry.Value, steps, via.then(yamldecode.Step{Merge: true}), true)
	}
}

// through follows steps through the node that alias reads.
func (w *stepWalk) through(
	alias *ast.AliasNode, steps []yamldecode.Step, via *referenceUse, merge bool,
) {
	if via == nil {
		resolve := w.n.doc.tree().Resolve
		if merge {
			resolve = w.n.doc.tree().ResolveMerge
		}

		if node, ok := resolve(alias); ok {
			w.walk(node, steps, nil, merge)

			return
		}

		ref := w.scope.referenceAliasAt(alias.Start)
		if ref == nil {
			return
		}

		via = &referenceUse{alias: *ref}
	}

	if node, ok := w.n.source.referenceAlias(alias); ok {
		w.walk(node, steps, via, merge)
	}
}

// referenceLocation returns the options that locate a rejection at the
// token of use, a token of a reference document that the decoder read
// through the alias of use. It applies where the path of the read does not
// bind at the alias, or where the decoder did not give any such path. The
// rejection binds at the alias. Its path is the path of the value, or of
// the key, that has the token. That path starts with the path of the
// alias, read through the `<<` merge keys of the document, as
// [pathindex.Index.MergedOwnerPath] spells it. For an alias that a merge
// key merges, that path names the mapping that holds the merge key. The
// path ends with the way from the anchor of the alias to the token, as
// [stepsPath] spells it. The way through a source of such a merge does not
// add the index of the source, because the decoder reads the entries of the
// source as entries of that mapping. The path binds as a [Validator] error
// at that path binds, so [SourceError.Nearest] names the alias, or the
// mapping that holds the merge key.
//
// A later entry of the same key can take that path, so that it binds
// elsewhere. The path then leads through the merge keys, as
// [pathindex.Index.OwnerPath] spells the path of the alias. It continues
// from the anchor read as a value, with the index of the source. Where
// neither path binds at the alias, the rejection carries the first path and
// binds at the position of the alias. The rejection binds at the alias
// without a path when no path spells the way to the alias.
func (n *Node) referenceLocation(use referenceUse) []ErrorOption {
	alias := use.alias
	at := AtToken(alias.Token)
	index, resolver := n.doc.pathIndex(), n.doc.pathResolver()

	path, ok := index.MergedOwnerPath(resolver, alias.Token)
	if !ok {
		return []ErrorOption{at}
	}

	// The first index below a merged alias names a source of the merge.
	below := use.way
	if alias.Merge && len(below) > 0 && below[0].IsIndex {
		below = below[1:]
	}

	path = path.Join(stepsPath(below).path)

	if n.bindsAt(path, alias.Token) {
		return []ErrorOption{AtPath(path)}
	}

	if through, _, ok := index.OwnerPath(resolver, alias.Token); ok {
		through = through.Join(stepsPath(use.way).path)

		if n.bindsAt(through, alias.Token) {
			return []ErrorOption{AtPath(through)}
		}
	}

	return []ErrorOption{AtPath(path), at}
}

// bindsAt reports whether a [Validator] error at path, which starts at
// `$`, binds at the position of tk. A path that selects another node, such
// as a later entry of the same key, binds there.
func (n *Node) bindsAt(path paths.Path, tk *token.Token) bool {
	loc, err := n.doc.node.resolveLocation(path)

	return err == nil && loc.tk != nil && tk != nil &&
		position.NewFromToken(loc.tk) == position.NewFromToken(tk)
}

// errPlaced marks an error of a decode that [decodeWithRecover] or
// [Node.rejection] placed in the source. So [Node.decodeProblem] does not
// place that error at the path of its value again.
var errPlaced = errors.New("placed")

// markDecode returns err as an error of a decode. The result matches
// [ErrDecode], [errInvalid], and each mark that is not nil, such as the
// label of a rejection or [errPlaced]. It reads as err and unwraps to it.
func markDecode(err error, marks ...error) *markedError {
	marks = slices.DeleteFunc(append([]error{ErrDecode, errInvalid}, marks...), func(mark error) bool {
		return mark == nil
	})

	return &markedError{err: err, marks: marks}
}

// yamlMessage returns err reduced to msg, or to its own message when msg
// is empty. It seals the result, so a reporter does not print the go-yaml
// excerpt. That excerpt shows lines of the [Source] whatever
// [WithExcerpts] says.
func yamlMessage(err yaml.Error, msg string) *markedError {
	if msg == "" {
		msg = err.GetMessage()
	}

	return &markedError{err: err, msg: msg, sealed: true}
}

// asDecodeError returns err, from the go-yaml decoder or from an
// unmarshaler, as an error that matches [ErrDecode]. It first presumes the
// document at fault for err, as [presume] marks it. That fault reaches each
// problem of a join, and the marks of [markDecode] sit only on the join as
// a whole. An ended context, a panic, and an err for which [allUnchecked]
// reports true come back as they are. An err that already matches gets
// only the presumed fault.
//
// It reads an error from [BindValue] as the error that BindValue bound, as
// [placeable] returns it. A wrapper can hold such a binding beside an error
// from [Unchecked]. That wrapper is one problem only after a document
// places the binding, and the presumed fault must not reach that problem.
func asDecodeError(err error) error {
	err = presume(placeable(err))

	if err == nil || errors.Is(err, ErrDecode) || contextEnded(err) || holdsPanic(err) || allUnchecked(err) {
		return err
	}

	return markDecode(err)
}

// callbackError is one problem of a decode, as the callback of an
// unmarshaler returns it: the callback of an UnmarshalYAML method, or the
// decode function of a [CustomUnmarshaler] function. It has the text and
// the labels that the decode reports for the problem, and each fault that
// [markProblems] marks on it. [Node.placeRejections] places the error of the
// decoder in the document.
//
// Create instances with [Node.newCallbackError].
type callbackError struct {
	// The error of the decoder, as [yamldecode.CallbackError] hands it on.
	err error
	// The problem without its place, which gives the text and the labels.
	cause error
	// The identity of the error, which a copy from [Detach] shares.
	id *byte
	// Whether the error of an inner value that decodes itself binds at that
	// value also without a location. The callback sets it for each of
	// several problems, because each one is a problem of its own.
	// [CustomUnmarshaler] sets it for each problem that its function gets.
	// Otherwise such an error binds at the value of the unmarshaler that
	// wrapped it.
	listed bool
}

// CopyOf reports whether e is a copy from [Detach] of given.
func (e *callbackError) CopyOf(given error) bool {
	x, ok := given.(*callbackError) //nolint:errorlint // The error itself, not a chain search.

	return ok && x.id == e.id
}

// newCallbackError returns err, an error of the decoder, as the error that
// the callback of an unmarshaler returns: a [*callbackError], or a
// [yamldecode.Errors] with a callbackError for each of several problems. The
// error of a context that ended and an error that holds a panic come back
// as they are.
//
// When the text of the aliases passed a bound, the decode reports that
// problem alone. So newCallbackError then returns the [*LimitError] that
// the decode reports, marked as a fault of the document. It does not wrap
// err, because the decode returns the error of the bound whatever the
// unmarshaler returns.
func (n *Node) newCallbackError(err error) error {
	expansion := n.expansionError(err)
	if expansion != nil {
		return &markedError{err: aliasLimitError(expansion), marks: []error{errInvalid}}
	}

	if contextEnded(err) || holdsPanic(err) {
		return err
	}

	list, ok := err.(yamldecode.Errors) //nolint:errorlint // The decoder returns its list unwrapped.
	if !ok {
		return &callbackError{err: err, cause: callbackCause(err), id: new(byte)}
	}

	problems := make(yamldecode.Errors, 0, len(list))
	for _, problem := range list {
		problems = append(problems, &callbackError{
			err:    problem,
			cause:  callbackCause(problem),
			listed: true,
			id:     new(byte),
		})
	}

	return problems
}

// callbackCause returns err, one problem of the decoder, as the cause that
// the decode reports for it, without its place in the document.
func callbackCause(err error) error {
	switch x := withoutPaths(err).(type) { //nolint:errorlint // The decoder returns these unwrapped.
	case *yamldecode.UnmarshalerError:
		return ownCause(x.Err)
	case yaml.Error:
		return rejectionCause(x)
	default:
		return ownCause(x)
	}
}

// ownCause returns err as [asDecodeError] does, but it presumes the fault
// through [markProblems]. An unmarshaler that looks for an [*Error] in the
// error of its callback thus does not find the one that [presume] builds
// around a plain error.
func ownCause(err error) error {
	err = markProblems(err)

	if err == nil || errors.Is(err, ErrDecode) || contextEnded(err) || holdsPanic(err) || allUnchecked(err) {
		return err
	}

	return markDecode(err)
}

// markProblems presumes the document at fault for err, as [presume] does.
// It puts the fault on a plain error as a mark of a [*markedError], and not
// as an [*Error]. A wrapper that heads several problems becomes a stand-in
// that holds the marked problems. An err that is an [*Error] itself gets the
// fault from presume. A binding gets the fault below it, as
// [SourceError.withMark] puts it there.
func markProblems(err error) error {
	if isNothing(err) || contextEnded(err) || holdsPanic(err) || IsInvalid(err) || holdsUnchecked(err) {
		return err
	}

	switch x := err.(type) { //nolint:errorlint // The node itself, not a chain search.
	case *Error:
		return presume(x)
	case *SourceError:
		return x.withMark(presumed, markProblems)
	}

	joined := mapJoin(err, markProblems)
	if joined != nil {
		return joined
	}

	if len(NewErrorTree(err).Children) == 0 {
		return &markedError{err: err, marks: []error{errInvalid}}
	}

	// A mark on a wrapper does not reach the problems that it heads, so each
	// problem gets a mark of its own.
	switch x := err.(type) { //nolint:errorlint // The node itself, not a chain search.
	case interface{ Unwrap() error }:
		return multierr.Replace(err, markProblems(x.Unwrap()), err.Error(), nil)

	case interface{ Unwrap() []error }:
		marked, _ := mapWrapper(err, x.Unwrap(), func(branch error) (error, bool) {
			return markProblems(branch), true
		})

		return marked
	}

	return presume(err)
}

func (e *callbackError) Error() string { return e.cause.Error() }

// Unwrap returns the error of the decoder for a rejection. An unmarshaler
// can follow that chain to the go-yaml error and return it, and the decoder
// then places it as it places e. For any other problem, Unwrap returns the
// cause, because the faults that [markProblems] marks sit inside the cause.
func (e *callbackError) Unwrap() error {
	if _, ok := withoutPaths(e.err).(yaml.Error); ok { //nolint:errorlint // The decoder returns it unwrapped.
		return e.err
	}

	return e.cause
}

// Is reports whether target is one of the marks that the cause itself adds,
// such as [ErrDecode]. A rejection needs it, because it does not unwrap to
// its cause.
func (e *callbackError) Is(target error) bool {
	marked, ok := e.cause.(*markedError) //nolint:errorlint // The cause itself, not a chain search.

	return ok && slices.Contains(marked.marks, target)
}

// allUnchecked reports whether err holds an Error from [Unchecked] on its
// cause chain, or heads problems that each hold one. It reports false for
// an err without a problem, such as one with an empty message, unless its
// own chain holds such an Error.
func allUnchecked(err error) bool {
	if holdsUnchecked(err) {
		return true
	}

	found := false

	for problem := range Problems(err) {
		if !holdsUnchecked(problem.Err) {
			return false
		}

		found = true
	}

	return found
}

// decodeWithRecover decodes node into v with dec. It turns a panic into an
// [*Error] at node that holds a [*PanicError]. For a [*defaultsPanic], the
// error names the type whose defaults panicked, and it sits at the node of
// the value that the decoder created. The document is not at fault for a
// panic, so the error matches [errPlaced] but not [ErrDecode].
func decodeWithRecover(ctx context.Context, dec *yamldecode.Decoder, node ast.Node, v any) (err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}

		in, panicErr, at := "decoder", recovered(p), astnode.StartToken(node)
		if d, ok := p.(*defaultsPanic); ok {
			in, panicErr = fmt.Sprintf("the defaults of %s", d.typ), d.err
			if tk := astnode.StartToken(d.node); tk != nil {
				at = tk
			}
		}

		err = Unchecked(panicked(in, panicErr, errPlaced), AtToken(at))
	}()

	return dec.DecodeFromNodeContext(ctx, node, v) //nolint:wrapcheck // The caller binds the error.
}

// Decode validates and decodes the node into a new T, as [Node.DecodeInto]
// does, and returns the zero value of T on error. The node is the whole
// document for the root Node of a document, and a Node from [Node.At]
// decodes one value without the rest of the document:
//
//	config, err := doc.Decode[Config](ctx, niceyaml.WithValidator(reg))
//
// A scalar decodes into a string whatever its type, so a Decode[string]
// reads a discriminator such as kind. A number decodes into a string in
// its canonical spelling, so 1.10 reads as "1.1" and 0x10 as "16".
// [Node.Scalar] returns the text of a scalar as the document writes it,
// such as a version or a file mode.
//
// An [ast.Node] in the result is the node that [Node.AST] returns for its
// place, and at an alias it is the content of the anchor. The node is part
// of the tree that [Source.File] returns, so a caller must not modify it.
// The exception is an [ast.Node] at an alias inside the content of its own
// anchor. It holds a null that the decode makes, which is not part of that
// tree. The Decoding section of the package documentation names the nodes
// that are not the document's, such as the nodes inside reference
// documents.
func (n *Node) Decode[T any](ctx context.Context, opts ...DecodeOption) (T, error) {
	var zero T

	ctx = enterCall(ctx)
	cfg := newDecodeConfig(n.source, opts)

	// The check of the context runs before the functions of TypeDefaults,
	// so a decode that cannot start does not run any code of the caller.
	err := checkDecode(ctx, &zero, cfg)
	if err != nil {
		return zero, n.bindOwn(err)
	}

	start, err := cfg.defaults.start(reflect.TypeFor[T](), n.valueNode())
	if err != nil {
		return zero, n.bindOwn(err)
	}

	// A nil interface asserts to the zero value, which it is.
	v, _ := reflect.TypeAssert[T](start)

	err = n.decodeInto(ctx, &v, cfg)
	if err != nil {
		return zero, err
	}

	return v, nil
}

// MarshalYAML returns the value that go-yaml's encoder writes for the
// Node. That value holds what [Node.Decode] reads into an any, with the
// keys of each mapping in the order of the document.
// [go.jacobcolvin.com/niceyaml/encoder.Marshal] thus writes a Node, or a
// value that holds Nodes, as the values of the nodes:
//
//	items, err := doc.Nodes(paths.MustParse("$.items[*]"))
//	if err != nil {
//		return err
//	}
//
//	out, err := encoder.Marshal(ctx, items)
//
// The encode writes the content of each alias and the entries of each `<<`
// merge key in their place. It writes each key of a mapping once, with the
// value that a decode into a map reads for the key, at the place of the
// first entry that holds the key. A mapping can set a key that its `<<`
// merge key also holds, as in "{<<: *base, x: 9}". A mapping of a [Source]
// under [WithAllowDuplicateKeys] can repeat a key. Each such key encodes
// once.
//
// The decoded value does not hold the comments, the quotes, or the block
// and flow styles of the node. So the encode does not write them. Of the
// tags of the node, it writes only !!binary and !!timestamp. A !!binary
// scalar encodes as that tag and its bytes in base64. A !!timestamp scalar
// encodes as that tag and its time in the layout of [time.RFC3339Nano].
// The encode writes each of the two scalars in double quotes, as in
// `!!timestamp "2001-12-14T21:59:43Z"`. Each thus decodes to the same
// bytes or the same time in block style and in flow style. A decode reads
// each key as a string, so the encode writes a key such as 1 or true in
// quotes.
//
// MarshalYAML returns each mapping as a [yaml.MapSlice] and each sequence
// as a []any. It returns the value of a !!binary or a !!timestamp scalar
// as a value of an internal type that marshals to the tagged scalar. The
// result shares the MapSlice or []any of each anchor among its aliases, as
// a decode does. A change to that value thus shows at every alias.
//
// MarshalYAML returns the error of the decode, such as the error that
// [Node.Err] returns for a document that did not parse. A nil Node and
// a pointer to a zero Node each encode as null.
//
// The method is on the pointer, so an encode does not call it for a Node
// that is not behind a pointer. Such a Node fails the encode, and a zero
// one encodes as null, as [go.jacobcolvin.com/niceyaml/encoder.Encoder.Encode]
// describes.
func (n *Node) MarshalYAML(ctx context.Context) (any, error) {
	if n == nil || n.doc == nil {
		return nil, nil //nolint:nilnil // A nil pointer and a zero Node encode as null.
	}

	v, err := n.Decode[any](ctx, WithYAMLOrderedMaps(true))
	if err != nil {
		return nil, err
	}

	return encodable(v), nil
}

// encodable returns v, a value that a decode read into an any under
// [WithYAMLOrderedMaps], as the value that [Node.MarshalYAML] returns for
// it. The decoder appends each entry of a repeated key to the
// [yaml.MapSlice] of its mapping, so a MapSlice can hold a key more than
// once. A key that a `<<` merge key brings in appears once, unless the
// merged mapping repeats it, as [WithYAMLOrderedMaps] describes. In the
// result, each MapSlice holds each key once, at the place of its first
// item, with the value of its last item. That value is the one that a
// decode into a map reads.
//
// A []byte becomes a [taggedscalar.Binary], because go-yaml's encoder
// writes a []byte as a sequence of integers. A [time.Time] becomes a
// [taggedscalar.Timestamp], because the encoder writes a time as a string.
// The result holds a new MapSlice for each MapSlice of v and a new []any
// for each []any.
//
// A decode shares the MapSlice or []any of an anchor among its aliases.
// The result shares the new MapSlice or []any the same way, so the
// conversion reads each shared value once. The alias limit of
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue] counts the
// uses of each shared value of the result. It thus sees the aliases of the
// document.
func encodable(v any) any {
	c := encodableConverter{done: map[encodableKey]any{}}

	return c.convert(v)
}

// encodableKey names a MapSlice or []any that is not empty, by the address
// of its first item and its length. A slice and a shorter slice of it
// share an address, so the length is part of the key. The type of the
// address tells the two kinds of slice apart.
//
//nolint:unused // The fields tell the keys of the map apart.
type encodableKey struct {
	first any
	len   int
}

// encodableConverter converts a value for [encodable]. It holds the result
// for each MapSlice and []any that it converted.
type encodableConverter struct {
	done map[encodableKey]any
}

// convert returns the result of [encodable] for v.
func (c *encodableConverter) convert(v any) any {
	var key encodableKey

	switch x := v.(type) {
	case yaml.MapSlice:
		if len(x) == 0 {
			return c.convertMapSlice(x)
		}

		key = encodableKey{first: &x[0], len: len(x)}

	case []any:
		if len(x) == 0 {
			return c.convertSlice(x)
		}

		key = encodableKey{first: &x[0], len: len(x)}

	case []byte:
		return taggedscalar.Binary(x)

	case time.Time:
		return taggedscalar.Timestamp(x)

	default:
		return v
	}

	if out, ok := c.done[key]; ok {
		return out
	}

	var out any

	switch x := v.(type) {
	case yaml.MapSlice:
		out = c.convertMapSlice(x)
	case []any:
		out = c.convertSlice(x)
	}

	c.done[key] = out

	return out
}

// convertMapSlice returns a new MapSlice that holds each key of x once, as
// [encodable] describes.
func (c *encodableConverter) convertMapSlice(x yaml.MapSlice) yaml.MapSlice {
	out := make(yaml.MapSlice, 0, len(x))
	at := make(map[string]int, len(x))

	for _, item := range x {
		name := datapath.MemberName(item.Key)
		value := c.convert(item.Value)

		if i, ok := at[name]; ok {
			out[i].Value = value

			continue
		}

		at[name] = len(out)
		out = append(out, yaml.MapItem{Key: item.Key, Value: value})
	}

	return out
}

// convertSlice returns a new []any that holds the result of [encodable]
// for each element of x.
func (c *encodableConverter) convertSlice(x []any) []any {
	out := make([]any, len(x))
	for i, e := range x {
		out[i] = c.convert(e)
	}

	return out
}

// YAMLComments returns the comments of the node in a new map of the type
// that go-yaml's [yaml.CommentToMap] option fills. Each comment sits under
// the path of its value from the node.
// [go.jacobcolvin.com/niceyaml/encoder.WithYAMLComments] writes such a map
// back, so a program that decodes a document, changes the value, and
// encodes it again keeps the comments of the map:
//
//	comments, err := doc.YAMLComments(ctx)
//	if err != nil {
//		return err
//	}
//
//	out, err := encoder.Marshal(ctx, cfg, encoder.WithYAMLComments(comments))
//
// Each document of a stream has its own map, keyed from its own root. An
// [go.jacobcolvin.com/niceyaml/encoder.Encoder] that writes the stream
// back takes each map in the Encode call of its document:
//
//	enc := encoder.New(w)
//	for _, doc := range src.Documents() {
//		var v map[string]any
//		if err := doc.DecodeInto(ctx, &v); err != nil {
//			return err
//		}
//
//		comments, err := doc.YAMLComments(ctx)
//		if err != nil {
//			return err
//		}
//
//		if err := enc.Encode(ctx, v, encoder.WithYAMLComments(comments)); err != nil {
//			return err
//		}
//	}
//
// The encoder finds the value of each comment by its path in the changed
// value. It drops a comment whose path does not select a value, such as a
// comment of a removed value. A go-yaml path does not step into a value
// that has an anchor or a tag. So the encoder also drops the comments of
// the keys and items in a value that it writes with an anchor or a tag.
// It drops the comments of a key that it writes as a collection too, such
// as `? [a, b]`, and those inside the value of such a key.
//
// A path with an index names a position in a list, not the item that held
// it. A program can insert or remove a list item. The encoder then writes
// the comment of each position from that item to the end beside the item
// that holds the position in the changed list. The
// [go.jacobcolvin.com/niceyaml/edit] package changes the text of a document
// in place, so each comment remains beside its item.
//
// Each key is a path from the node, so `$` names the value that a decode
// of the same Node returns. The map thus pairs with an encode of that
// value. For a Node from [Node.At] at `$.spec`, the comment of
// `$.spec.replicas` in the document has the key `$.replicas`. A Node at an
// alias keys its comments from the content of the anchor that the alias
// reads. An alias inside the content of its own anchor reads null, so the
// map of a Node at such an alias is empty. For keys from the root of the
// document, call YAMLComments on the Node that [Node.Document] returns.
//
// Each mapping key in a path takes the name that a decode into an `any`
// gives it, such as `$.null` for `~` and `$.1` for `0x1`, also for an
// alias key. A key that does not decode keeps the path of its source text.
// A key that is a collection takes its name as a step in single quotes,
// such as `$.m.'[a b]'` for `? [a, b]`.
//
// The map holds more comments than go-yaml's decoder keeps under
// [yaml.CommentToMap]. It files some of them at other paths, so that the
// encoder writes each back beside its value. The map joins the line
// comments at a path into one line comment, in the order of the document.
// It keeps one head comment and one foot comment at a path. It leaves out
// the comments that no path of go-yaml's syntax names, such as those
// inside the value of an empty key. No such path names a value inside a
// collection key either. So for `? - a # c` above `: b`, it leaves out the
// comment. When no `:` follows the key, the map holds the comment on the
// last line of the key at the path of the key.
//
// The map leaves out the comments of an alias key whose anchor does not
// hold a scalar, and those inside the value of such a key. It also leaves
// out the comments of each anchor outside the node that an alias or a `<<`
// merge key in the node reads. In the value of a merge key, it holds only
// the comments of the entries of a mapping, so it leaves out the comment
// of `<<: *base # c`.
//
// The map also leaves out the comments that belong to a document and not
// to a value:
//
//   - A comment above the `---` header of the first document, such as a
//     license comment or a comment at a directive.
//   - A comment that directly follows `---` on its line, as in `--- # c`.
//   - A comment on the line of a `...` marker, or below the marker and
//     above a `---` header or the end of the text.
//   - A comment line below a root scalar, or below a root that is only a
//     tag or an anchor.
//
// [Node.Preamble] returns the tokens before the content of the document,
// which include the comments of the first two kinds.
//
// For a document that did not parse, or a [Source] with a reference
// document that did not parse, YAMLComments returns the error of that
// parse and a nil map. For a context that has ended, it returns the error
// of the context and a nil map. For a node that does not hold a value,
// YAMLComments returns an empty map.
//
// Each key is in the path syntax of go-yaml, which prints a name with
// whitespace or `:` without quotes, as in `$.my key`. [paths.Parse]
// rejects such an unquoted name, so it does not read every key. To look up
// the key of a [paths.Path], convert the path with [paths.Path.YAMLPath]
// and use the String of the result, not the String of the [paths.Path].
// That String differs from the map key for some names, such as an empty
// name and some names that hold a quote or a backslash. It also differs
// for a name that holds `$`, `[`, or `]` but neither `.` nor `*`, and for
// a name that a decode spells otherwise, as it spells `~`.
func (n *Node) YAMLComments(ctx context.Context) (yaml.CommentMap, error) {
	err := ctx.Err()
	if err != nil {
		return nil, err //nolint:wrapcheck // The error names the context that ended.
	}

	if n.doc.err != nil {
		return nil, n.doc.err
	}

	// A reference document that does not parse fails the map, as it fails
	// a decode.
	err = n.treeError()
	if err != nil {
		return nil, err
	}

	node := n.valueNode()
	if !astnode.HasContent(node) {
		return yaml.CommentMap{}, nil
	}

	// A Node at an anchor holds the comments of the anchor and of its
	// value. A Node at an alias holds only those of the content that the
	// alias reads.
	read, alias := n.readContent(node)
	if alias != nil {
		node = read
	}

	return commentMap(node, read, n.doc.aliasContent, n.keyReader()), nil
}

// DecodeAt validates and decodes the node path selects into a new T. It is
// [Node.At] and then [Node.Decode] on the Node that At returns, for a
// caller that needs the value and not the Node:
//
//	kind, err := doc.DecodeAt[string](ctx, paths.Current().Child("kind"))
//
// The path resolves as At resolves it, and the decode runs on the scoped
// Node, as the Scoped Nodes section of the package documentation
// describes. Every error is the one At or Decode returns. A path that does
// not select a node returns the error of At, such as "cfg.yaml:1:1:
// $.kind: not found". A document that did not parse returns the error that
// [Node.Err] returns. When a reference document of [WithReferences] does
// not parse, DecodeAt returns the error that Decode returns for that parse,
// whatever path is. That error comes before the path resolves, as the
// Decoding section of the package documentation describes.
//
// In a document without content, which [Node.IsEmpty] reports, every path
// with a selector returns an error that wraps [paths.ErrNoDocument]. So
// does the root path when the document does not have a "---" header, but
// Decode on that root returns the zero value. On error, the returned T is
// the zero value.
//
// DecodeAt reads a value the document must hold. The decode can also
// return an error that matches [paths.ErrNotFound], such as one from a
// [Validator] that reads a required key below the node. A caller that
// falls back to a default thus calls [Node.DecodeIfPresent] instead.
//
// DecodeAt drops the scoped Node, so an `@` path in a check that the
// caller later runs on the value resolves from the receiver. A caller that
// binds such errors scopes the Node with At and binds through it, or moves
// them under path with [Rebase] before the receiver binds them:
//
//	return doc.Bind(niceyaml.Rebase(check(h), hoursPath))
func (n *Node) DecodeAt[T any](ctx context.Context, path paths.Path, opts ...DecodeOption) (T, error) {
	var zero T

	// A merge key can read a reference document that does not parse, so
	// the check runs before the path resolves.
	err := n.treeError()
	if err != nil {
		return zero, err
	}

	node, err := n.At(path)
	if err != nil {
		return zero, err
	}

	return node.Decode[T](ctx, opts...)
}

// DecodeIfPresent validates and decodes the node path selects into v, and
// reports whether the document holds a node at path. It is [Node.At] and
// then [Node.DecodeInto] on the Node that At returns, for a value the
// document might leave out. The caller fills v with its default first, and
// a path that does not select a node leaves v as it is:
//
//	version := 1
//
//	found, err := doc.DecodeIfPresent(ctx, versionPath, &version)
//
// The target v must be a non-nil pointer. For any other v, DecodeIfPresent
// returns an error that wraps [ErrDecodeTarget], bound to the source,
// before the path resolves. A decode under [UnknownFieldsWarn] whose
// context does not carry a [Warnings] collector also fails before the path
// resolves, with an error that wraps [ErrNoWarnings]. Each mistake thus
// shows whether or not the document holds the value.
//
// DecodeIfPresent returns false and a nil error only when At returns an
// error that matches [paths.ErrNotFound]. Every other failure returns
// false and the error. Those failures include the error of a document that
// did not parse, an alias on the path that does not resolve, and a
// wildcard path. They include the error of a reference document from
// [WithReferences] that does not parse. That error comes before the path
// resolves, so DecodeIfPresent returns it for an absent path too. They
// also include every error of the decode, even one that matches
// paths.ErrNotFound. A node that fails a [Validator] thus never reads as
// absent.
//
// A null is present, so `version: ~` reports true and leaves version at
// its default. When v points to a pointer or an interface, such a null
// sets that pointer or interface to nil. A path is absent when it looks up
// a key in a value that is not a mapping, or an index past the end of a
// sequence. Every path with a selector in a document without content is
// absent too. [go.jacobcolvin.com/niceyaml/matcher.Exists] finds such
// paths absent as well.
//
// The decode runs on the scoped Node and drops it, as [Node.DecodeAt]
// describes.
func (n *Node) DecodeIfPresent(ctx context.Context, path paths.Path, v any, opts ...DecodeOption) (bool, error) {
	// The checks of the target and of the context run first. A mistake
	// thus fails for an absent path too, where no decode runs to reject
	// it.
	cfg := newDecodeConfig(n.source, opts)

	err := checkDecode(ctx, v, cfg)
	if err != nil {
		return false, n.bindOwn(err)
	}

	// A merge key can read a reference document that does not parse, so
	// the check runs before the path resolves.
	err = n.treeError()
	if err != nil {
		return false, err
	}

	node, err := n.At(path)
	if errors.Is(err, paths.ErrNotFound) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	// The decode can return an error that matches paths.ErrNotFound too,
	// so only the error of At above counts as an absent value.
	err = node.decodeInto(enterCall(ctx), v, cfg)
	if err != nil {
		return false, err
	}

	return true, nil
}

// decodeErrors returns err, the error of a decode of scope, for the Node
// to bind. The decoder of the decode reports every problem it finds, as
// [yamldecode.CollectErrors] describes, and each with the path on which it
// read the value of the problem. A value that several aliases or `<<`
// merge keys read thus gives one problem for each use.
// [Node.decodeProblem] places each problem, and [problemsError] reports
// them together. The argument scope is the node that the decoder read.
//
// When an unmarshaler returns the error of a context that ended,
// decodeErrors returns that error alone, without the other problems.
func (n *Node) decodeErrors(err error, scope *decodeScope) error {
	if err == nil {
		return nil
	}

	list, ok := err.(yamldecode.Errors) //nolint:errorlint // The decoder returns its list unwrapped.
	if !ok {
		list = yamldecode.Errors{err}
	}

	// An unmarshaler that saw the context end ends the decode. Its error
	// comes back alone, as a panic does.
	for _, found := range list {
		e := withoutPaths(found)
		if own, ok := e.(*yamldecode.UnmarshalerError); ok { //nolint:errorlint // The decoder returns it unwrapped.
			e = own.Err
		}

		if contextEnded(e) {
			return e
		}
	}

	problems := make([]decodeProblem, 0, len(list))

	for i, found := range list {
		problem := n.decodeProblem(found, scope)
		problem.order = i
		problems = append(problems, problem)
	}

	return problemsError(problems)
}

// decodeProblem returns err, one problem that the decoder of a decode of
// scope reported, as a problem that the Node binds.
//
//   - A rejection at a token of the document binds as [Node.useRejection]
//     binds it, at the path on which the decoder read the token.
//   - The error of a value that decodes itself binds at the path of that
//     value, as [Node.unmarshalerProblem] describes.
//   - A rejection at a token of a reference document, an alias without an
//     anchor, and a decode too deep bind as [Node.rejection] binds them.
//   - Any other error binds at its value, which [Node.valueLocation]
//     locates, also where another entry takes the path of the value. An
//     error of the value that the decode reads, and an error without a
//     path, come back as they are.
func (n *Node) decodeProblem(err error, scope *decodeScope) decodeProblem {
	var (
		read  = readPath{path: paths.Current()}
		steps []yamldecode.Step
	)

	located, pathed := err.(*yamldecode.PathError) //nolint:errorlint // The decoder returns it unwrapped.
	if pathed {
		read, err, steps = stepsPath(located.Path), located.Err, located.Path
	}

	path := n.base.Join(read.path)

	if own, ok := err.(*yamldecode.UnmarshalerError); ok { //nolint:errorlint // The decoder returns it unwrapped.
		return n.unmarshalerProblem(own, located, scope)
	}

	yamlErr, ok := err.(yaml.Error) //nolint:errorlint // A wrapped error is the unmarshaler's own.
	if ok && n.holdsToken(yamlErr.GetToken()) {
		// The token locates a rejection below a key that no path spells.
		if read.cut {
			path = n.base
		}

		problem := n.useRejection(yamlErr, path, steps)
		_, problem.unknownField = err.(*yaml.UnknownFieldError) //nolint:errorlint // The decoder returns it unwrapped.

		return problem
	}

	placed := n.rejection(err, scope, rejectedRead{
		steps:  steps,
		path:   path,
		pathed: pathed,
	})
	// A cut path can end at the value that the decode reads, but the error
	// is one of a value inside it.
	inside := read.cut || !read.path.Equal(paths.Current())
	if !errors.Is(placed, errPlaced) && pathed && inside &&
		!contextEnded(placed) && !holdsPanic(placed) {
		placed = n.valueLocation(steps, scope).rebase(asDecodeError(placed), false)
	}

	problem := decodeProblem{
		err:          asDecodeError(placed),
		unknownField: errors.Is(placed, errPlaced) && errors.Is(placed, ErrUnknownField),
	}
	problem.at = n.boundAt(problem.err)

	return problem
}

// unmarshalerProblem returns own, the error of a value that decodes
// itself, as a problem at the value. The argument read holds the path on
// which the decoder read the value. [Node.valueLocation] locates the value,
// also where another entry takes that path. With a nil read, the problem
// binds at the path of the node of own in the document.
//
// The cause keeps the `@` paths that the unmarshaler wrote, from the value.
// Below a key that no path spells, the problem and each such path bind at
// the mapping that holds the key, as [readPath] describes. Where no path
// selects the value, they bind at the value, as [readPath.rebase]
// describes.
//
// An unmarshaler can wrap the errors that its callback returned for values
// inside it, and [Node.placeRejections] places each of them. When the
// error of an inner value carries a location, such as an `@` path that the
// unmarshaler of the inner value wrote, the location reads from the inner
// value. The problem then binds there, with the text of each wrapper. A
// wrapped rejection at a token binds at the path on which the decoder read
// the token. When the callback returned several errors, the text of the
// unmarshaler heads them at the path of its value.
func (n *Node) unmarshalerProblem(
	own *yamldecode.UnmarshalerError,
	read *yamldecode.PathError,
	scope *decodeScope,
) decodeProblem {
	// An unmarshaler that saw the context end returns its error as it is,
	// as the decode returns the error of the context.
	if contextEnded(own.Err) {
		return decodeProblem{err: own.Err}
	}

	var placed placedRejections

	node := own.Node
	at := readPath{path: paths.Current()}
	err := own.Err

	if read != nil {
		at = n.valueLocation(read.Path, scope)
		placed.base, placed.value = stepsPath(read.Path).path, n.base.Join(at.path)

		found := n.placeRejections(own.Err, scope, &placed)
		if placed.total() != 0 {
			err = found
		}
	} else if path, ok := n.doc.node.PathOf(own.Node); ok {
		at.path = path
	}

	cause := asDecodeError(err)

	list, ok := errors.AsType[yamldecode.Errors](err)

	var problem decodeProblem

	if ok && len(list) != 0 {
		problem.err = at.head(cause, n.base, placed.total() != 0)
	} else {
		problem.err = at.rebase(cause, placed.total() != 0)
	}

	if placed.count == 1 && placed.node != nil {
		node = placed.node
	}

	switch tk := astnode.StartToken(node); {
	case placed.count == 1 && placed.node == nil:
		problem.at = placed.at
	case n.holdsToken(tk) && tk.Position != nil:
		problem.at = position.NewFromToken(tk)
	default:
		problem.at = n.boundAt(problem.err)
	}

	return problem
}

// placedRejections counts the errors that [Node.placeRejections] placed,
// and holds the place of the first one: its position for a rejection, or
// the node of its value for the error of an unmarshaler. An error inside a
// detail from [WithDetails] is not a problem of the unmarshaler, so it
// counts in details alone and does not set the place.
type placedRejections struct {
	node ast.Node
	// The path, as the steps of the decoder spell it, of the value that an
	// `@` path at this point of the walk reads from. It starts as the path
	// on which the decoder read the value of the unmarshaler.
	base paths.Path
	// The `$` path that [Node.valueLocation] gives that value. It differs
	// from base when another entry takes the path of the read.
	value   paths.Path
	at      position.Position
	count   int
	details int
	// Whether a [Rebase] above this point of the walk moves the `@` paths
	// below it. Those paths then read from the value of the unmarshaler
	// that wrote the Rebase.
	moved bool
}

// total returns the number of errors placed, with those in details.
func (p *placedRejections) total() int {
	return p.count + p.details
}

// add counts the errors that inner, a walk below p, placed. It takes the
// place of the first one when p does not hold a place.
func (p *placedRejections) add(inner placedRejections) {
	if p.count == 0 {
		p.at, p.node = inner.at, inner.node
	}

	p.count += inner.count
	p.details += inner.details
}

// below returns the path of a value that the decoder read on steps, as
// [stepsPath] spells it, from the value at the base of p. A value outside
// that base gets the path of the base.
func (p *placedRejections) below(steps []yamldecode.Step) paths.Path {
	rel, ok := stepsPath(steps).path.CutPrefix(p.base)
	if !ok {
		return paths.Current()
	}

	return rel
}

// placeRejections returns err, the error of an unmarshaler, with each
// rejection at a token below it placed as [Node.decodeProblem] places it.
// The token is one of the document or of a reference document. Each such
// rejection came back from the callback of the unmarshaler with the path
// on which the decoder read its token, and the unmarshaler wrapped it. So
// it binds at that path. The binding of a wrapped rejection otherwise
// places it at its token alone, and each alias that reads a value then
// gets the path of the anchor. Each wrapper above a placed rejection
// becomes a stand-in whose message holds the text of the placed rejection.
//
// The error of an inner value that decodes itself came back from the
// callback the same way, and [Node.placeInnerError] places it below the
// path of that value. A rejection can also come without a token, such as
// one of a struct that embeds a pointer to an unexported struct inline.
// When the callback returned several errors, placeInnerError places such a
// rejection too. Otherwise it binds at the value of the unmarshaler.
//
// Each error of the callback comes as a [*callbackError], and
// placeRejections places the error that it unwraps to. The field listed of
// a callbackError decides where the error of an inner value without a
// location binds. For a copy from [Detach], placeRejections places the
// error that the decode gave the unmarshaler. Each error of the callback
// that it places comes back in a [*markedError] with the callback mark, so
// that [readPath.head] can tell it from an error of the unmarshaler.
//
// For an [*Error], such as one from [Invalid], the walk places the
// rejections that [Node.placeInError] describes. It stops at a
// [*SourceError], because a source bound the errors in it. A document
// places an error from [BindValue], so the walk reads the error that
// BindValue bound. The argument scope is the node that the decoder read.
func (n *Node) placeRejections(err error, scope *decodeScope, placed *placedRejections) error {
	switch x := err.(type) { //nolint:errorlint // Walks the chain one node at a time.
	case nil:
		return nil

	case *SourceError:
		if x == nil || x.free == nil {
			return err
		}

		held := placed.total()
		if read := n.placeRejections(x.free, scope, placed); placed.total() != held {
			return read
		}

		return err

	case *Error:
		if x == nil {
			return err
		}

		return n.placeInError(x, scope, placed)

	case *callbackError:
		// A copy from Detach does not hold the nodes and the tokens that
		// place the error, so the walk reads the error that it copies.
		if live, ok := scope.given[x.id]; ok {
			x = live
		}

		var read error

		held := placed.total()

		//nolint:errorlint // The callback returns the error of the decoder unwrapped.
		if at, ok := x.err.(*yamldecode.PathError); ok && x.listed {
			read = n.placePathError(at, scope, placed, true)
		} else {
			read = n.placeRejections(x.err, scope, placed)
		}

		if placed.total() == held {
			return err
		}

		// The placed error stands in for x, so it matches ErrDecode as x
		// does.
		return &markedError{err: asDecodeError(read), callback: true}

	case *yamldecode.PathError:
		return n.placePathError(x, scope, placed, false)
	}

	_, listed := err.(yamldecode.Errors) //nolint:errorlint // The node itself, not a chain search.

	joined := mapJoin(err, func(branch error) error {
		// A list that holds a panic holds the errors of the decoder as they
		// are, as [Node.newCallbackError] returns it.
		if x, ok := branch.(*yamldecode.PathError); ok && listed { //nolint:errorlint // The decoder lists it unwrapped.
			return n.placePathError(x, scope, placed, true)
		}

		return n.placeRejections(branch, scope, placed)
	})
	if joined != nil {
		return joined
	}

	if x, ok := err.(interface{ Unwrap() []error }); ok { //nolint:errorlint // The node itself, not a chain search.
		return n.placeBranches(err, x.Unwrap(), scope, placed)
	}

	w, ok := err.(interface{ Unwrap() error }) //nolint:errorlint // The node itself, not a chain search.
	if !ok {
		return err
	}

	inner, held := w.Unwrap(), placed.total()

	read := n.placeRejections(inner, scope, placed)
	if placed.total() == held {
		return err
	}

	msg := err.Error()
	if link := inner.Error(); link != "" {
		msg = strings.ReplaceAll(msg, link, read.Error())
	}

	return multierr.Replace(err, read, msg, nil)
}

// placePathError returns x, an error that the callback of an unmarshaler
// returned, placed as [Node.placeRejections] describes: a rejection at a
// token by [Node.decodeProblem], and any other error by
// [Node.placeInnerError]. The argument listed has the meaning that
// [callbackError] gives it.
func (n *Node) placePathError(
	x *yamldecode.PathError,
	scope *decodeScope,
	placed *placedRejections,
	listed bool,
) error {
	yamlErr, ok := x.Err.(yaml.Error) //nolint:errorlint // The decoder returns it unwrapped.
	if !ok || yamlErr.GetToken() == nil {
		return n.placeInnerError(x, scope, placed, listed)
	}

	problem := n.decodeProblem(x, scope)
	placed.add(placedRejections{at: problem.at, count: 1})

	return problem.err
}

// placeInnerError returns x, an error without a token that the callback of
// an unmarshaler returned, placed at its value, which [Node.valueLocation]
// locates. Each `@` path in the error of a value that decodes itself reads
// from that value. So placeInnerError rebases such an error onto the path
// of the value, as [Node.innerPath] spells it. Below a key that no path
// spells, that is the path of the mapping that holds the key, as
// [readPath] describes. The errors that the inner unmarshaler wrapped get
// their places first, from the inner value.
//
// An error without a location binds at the value of the unmarshaler that
// wrapped it, so placeInnerError does not give it a path. When listed is
// set, as [callbackError] describes it, x binds at its value also without a
// location.
// A heading of several errors in x binds there too.
//
// An error under a [Rebase] of an unmarshaler above it keeps its `@`
// paths, because the base of the Rebase leads to the value that they read
// from. The errors that x wraps then get paths from that base.
func (n *Node) placeInnerError(
	x *yamldecode.PathError,
	scope *decodeScope,
	placed *placedRejections,
	listed bool,
) error {
	at := n.valueLocation(x.Path, scope)

	own, ok := x.Err.(*yamldecode.UnmarshalerError) //nolint:errorlint // The decoder returns it unwrapped.
	if !ok {
		if placed.moved || !listed {
			return x
		}

		node := scope.node
		if i := len(x.Path) - 1; i >= 0 && x.Path[i].Node != nil {
			node = x.Path[i].Node
		}

		placed.add(placedRejections{node: node, count: 1})

		at.path = n.innerPath(x.Path, at, placed)

		return at.rebase(x.Err, false)
	}

	inner := placedRejections{base: stepsPath(x.Path).path, value: n.base.Join(at.path)}
	if placed.moved {
		inner.base, inner.value = placed.base, placed.value
	}

	err := n.placeRejections(own.Err, scope, &inner)
	if isNothing(err) {
		// A nil pointer in an error is an error to the caller of the
		// unmarshaler, but a rebase returns nil for it.
		err = asDecodeError(err)
	}

	if placed.moved || !listed && !holdsLocation(err) {
		if inner.total() == 0 {
			return x
		}

		placed.add(inner)

		return err
	}

	holdsPlaced := inner.total() != 0

	if inner.count == 0 {
		inner.count, inner.node = 1, own.Node
	}

	placed.add(inner)

	at.path = n.innerPath(x.Path, at, placed)

	_, heads := errors.AsType[yamldecode.Errors](err)
	if listed && heads {
		return at.head(err, paths.Current(), holdsPlaced)
	}

	return at.rebase(err, holdsPlaced)
}

// innerPath returns the path of a value that the decoder read on steps,
// from the value of the unmarshaler that placed describes. The path of at
// is the one that [Node.valueLocation] gives the inner value. When another
// entry takes the path of the read, that path can lie outside the value of
// the unmarshaler, as in an anchor that a `<<` merge key reads there. It is
// then a `$` path.
func (n *Node) innerPath(steps []yamldecode.Step, at readPath, placed *placedRejections) paths.Path {
	// One of the paths can start at `$` and the other at `@`, so both compare
	// from the root.
	if n.base.Join(at.path).Equal(n.base.Join(stepsPath(steps).path)) {
		return placed.below(steps)
	}

	path, _ := n.base.Join(at.path).CutPrefix(placed.value)

	return path
}

// placeInError returns x, an [*Error] that an unmarshaler built, with each
// rejection in it placed by [Node.placeRejections]. The rejections are
// those in the error that x wraps, in the problems that x heads, and in
// the details of x. When it places one, it returns a copy of x, which
// keeps the location, the move, and the declaration of x. The location of
// a placed rejection lies nearer the problem than the location of x, so it
// wins as [Locate] describes. Otherwise placeInError returns x.
func (n *Node) placeInError(x *Error, scope *decodeScope, placed *placedRejections) error {
	held, base, value, moved := placed.total(), placed.base, placed.value, placed.moved

	// The move of a [Rebase] applies to every path below x too.
	if x.move != nil {
		placed.base = base.Join(x.move.base)
		placed.value = value.Join(x.move.base)
		placed.moved = moved || !x.move.base.Equal(paths.Current())
	}

	c := *x
	c.err = n.placeRejections(x.err, scope, placed)

	c.errors = slices.Clone(x.errors)
	for i, problem := range c.errors {
		c.errors[i] = n.placeRejections(problem, scope, placed)
	}

	below := placedRejections{base: placed.base, value: placed.value, moved: placed.moved}

	c.details = slices.Clone(x.details)
	for i, detail := range c.details {
		c.details[i] = n.placeRejections(detail, scope, &below)
	}

	placed.base, placed.value, placed.moved = base, value, moved
	placed.details += below.total()

	if placed.total() == held {
		return x
	}

	return &c
}

// placeBranches returns wrapper with each rejection in branches, the
// errors that it unwraps to, placed by [Node.placeRejections]. The wrapper
// is an error that [fmt.Errorf] builds with several %w verbs, or an error
// of another type whose Unwrap method returns several errors. An error that
// [mapJoin] reads as a join does not reach placeBranches.
//
// A placed rejection reads as a sentinel to [isLeaf], so placeBranches
// walks every branch, unlike [mapWrapper]. When it places a rejection, it
// returns a stand-in for wrapper over the placed branches, whose message
// has the text of each changed branch replaced. Otherwise it returns
// wrapper.
func (n *Node) placeBranches(
	wrapper error,
	branches []error,
	scope *decodeScope,
	placed *placedRejections,
) error {
	msg := wrapper.Error()
	mapped := slices.Clone(branches)
	held := placed.total()

	for i, branch := range branches {
		if isNothing(branch) {
			continue
		}

		before := placed.total()

		m := n.placeRejections(branch, scope, placed)
		if placed.total() != before {
			if link := branch.Error(); link != "" {
				msg = strings.ReplaceAll(msg, link, m.Error())
			}

			mapped[i] = m
		}
	}

	if placed.total() == held {
		return wrapper
	}

	if !multierr.IsWrapErrors(wrapper) {
		// The stand-in of a wrapper of any other type reads as that wrapper
		// does, so it splits into the same children.
		return multierr.Rebranch(wrapper, mapped, msg)
	}

	return multierr.Rewrap(wrapper, mapped, msg)
}

// readPath locates a value that the decoder read. Its path is the `@` path
// of the read, from the value that the decode reads, or the path that
// [Node.valueLocation] gives the value. The path from valueLocation can be
// a `$` path, also when no other entry takes the path of the read.
//
// Create instances with [stepsPath] or [Node.valueLocation].
type readPath struct {
	// The position of the value when path does not select it, as a
	// [position.Position]. It is nil when path selects the value.
	loc  any
	path paths.Path
	// The value is a key that no path spells, or lies below such a key. The
	// path then ends at the mapping that holds the key.
	cut bool
}

// rebase returns err, an error of the value that the decoder read at p,
// with its `@` paths moved below p, as [Rebase] moves them. Where p is cut,
// each of these paths gives way to p.
//
// Where p holds a position, no path selects the value, and each problem
// without a location binds at that position. An `@` path that an
// unmarshaler wrote selects a node in another entry there, so it gives way
// to p too. With placed set, err holds an error that
// [Node.placeRejections] placed. Such an error has a location of its own,
// so the `@` paths in err then keep their selectors.
func (p readPath) rebase(err error, placed bool) error {
	return rebase(err, move{
		base:    p.path,
		loc:     p.loc,
		nearest: p.cut || p.loc != nil && !placed,
	}, undeclared)
}

// head returns err, the error of an unmarshaler whose callback returned
// several errors, moved below p as [readPath.rebase] moves it. The text of
// the unmarshaler heads these errors at the path of p below base. The
// heading does not declare a fault, because the document is not at fault
// for a problem that comes from [Unchecked].
//
// The unmarshaler can join errors of its own with those of the callback. In
// such a join, the text of each branch of the unmarshaler is a heading of
// its own at that path, as [readPath.headJoin] places it. A branch that
// came from the callback only moves, because its text is not one of the
// unmarshaler.
//
// A rebase moves the branches of a join one at a time. A join below the
// text of the unmarshaler, or a join of the errors of the callback, would
// then stand right below the [Locate] that places the heading. The heading
// of an inner error of several problems would get that place too. The
// [*markedError] around an error that head moves does not have marks. It
// makes the rebase move that error as a whole, and the move keeps the place
// of the heading from the inner errors.
func (p readPath) head(err error, base paths.Path, placed bool) error {
	// A join in a [BindValue] binding reads as the join, as [Rebase] reads it.
	err = placeable(err)

	headed := p.headJoin(err, base, placed)
	if headed == nil {
		headed = p.rebase(&markedError{err: err}, placed)
	} else {
		// The branches have their places. A move that shifts nothing keeps
		// the location of the join from the headings in it.
		headed = Rebase(&markedError{err: headed}, paths.Current())
	}

	return Locate(headed, p.options(base)...)
}

// headJoin returns err with [readPath.head] applied to each branch of the
// join that err is, or nil when err is not a join. An error of the callback
// only moves, because its text is not one of the unmarshaler. A branch that
// is bound already keeps the place of its binding, and headJoin leaves out
// a branch that is a nil pointer, as [Rebase] does.
func (p readPath) headJoin(err error, base paths.Path, placed bool) error {
	switch x := err.(type) { //nolint:errorlint // The node itself, not a chain search.
	case *markedError:
		if x.sealed || x.callback || x.msg != "" {
			return nil
		}

		below := p.headJoin(x.err, base, placed)
		if below == nil {
			return nil
		}

		c := *x
		c.err = below

		return &c

	case *Error:
		if !x.addsNothing() {
			return nil
		}

		below := p.headJoin(x.err, base, placed)
		if below == nil {
			return nil
		}

		c := *x
		c.err = below

		return &c
	}

	return mapJoin(err, func(branch error) error {
		if fromCallback(branch) {
			return p.rebase(&markedError{err: branch}, placed)
		}

		// The rebase drops a nil pointer and returns a bound error as it
		// is, so neither takes the place of the unmarshaler.
		if isNothing(branch) || isBound(placeable(branch)) {
			return p.rebase(branch, placed)
		}

		return p.head(branch, base, placed)
	})
}

// fromCallback reports whether err is an error of a callback, before or
// after [Node.placeRejections] placed it. A binding from [BindValue] and a
// wrapper without text of its own read as the error that they hold.
func fromCallback(err error) bool {
	switch x := err.(type) { //nolint:errorlint // The node itself, not a chain search.
	case nil:
		return false
	case *callbackError:
		return true
	case *markedError:
		return x.callback || !x.sealed && x.msg == "" && fromCallback(x.err)
	case *Error:
		return x != nil && !x.hasLocation() && !x.nests() && fromCallback(x.err)
	case *SourceError:
		return x != nil && x.free != nil && fromCallback(x.free)
	case yamldecode.Errors:
		return true
	default:
		// A stand-in for an error of the callback has its text.
		like := multierr.Replaced(err)
		if like != nil {
			return fromCallback(like)
		}

		w, ok := err.(interface{ Unwrap() error }) //nolint:errorlint // The node itself, not a chain search.
		if ok {
			inner := w.Unwrap()

			return !isNothing(inner) && err.Error() == inner.Error() && fromCallback(inner)
		}

		branches, _, ok := joinBranches(err)

		return ok && len(branches) > 0 &&
			!slices.ContainsFunc(branches, func(b error) bool { return !fromCallback(b) })
	}
}

// options returns the options that locate an error at p, with base in
// front of its path.
func (p readPath) options(base paths.Path) []ErrorOption {
	opts := []ErrorOption{AtPath(base.Join(p.path))}
	if at, ok := p.loc.(position.Position); ok {
		opts = append(opts, AtPosition(at))
	}

	return opts
}

// stepsPath returns the [readPath] that steps spell. A key that is a
// collection does not have a name, so the path ends at the mapping that
// holds the first such key. A step with Merge set does not add to the path,
// which reads through the merge. An index step right after it names a
// source of the merge, so it does not add to the path either.
func stepsPath(steps []yamldecode.Step) readPath {
	path := paths.Current()

	for i, step := range steps {
		switch {
		case step.Unnamed:
			return readPath{path: path, cut: true}
		case step.Merge, step.IsIndex && i > 0 && steps[i-1].Merge:
			continue
		case step.IsIndex:
			path = path.Index(step.Index)
		case step.IsKey:
			path = path.Child(step.Key).Key()
		default:
			path = path.Child(step.Key)
		}
	}

	return readPath{path: path}
}

// boundAt returns the position at which n binds err, or the zero position
// when n binds it without a position of its own.
func (n *Node) boundAt(err error) position.Position {
	bound, ok := n.bindOwn(err).(*SourceError) //nolint:errorlint // A binding below a wrapper is not one n made.
	if !ok || bound.node != n {
		return position.Position{}
	}

	pos, _ := bound.Position()

	return pos
}

// problemsError returns the error that reports problems, or nil when there
// are none. One problem comes back alone. Several come back in the order
// of the source, as the problems of a [NewSummary] error that counts them.
// That error counts unknown fields when each problem is one.
func problemsError(problems []decodeProblem) error {
	switch len(problems) {
	case 0:
		return nil
	case 1:
		return problems[0].err
	}

	sortProblems(problems)

	errs := make([]error, 0, len(problems))
	unknownFields := true

	for _, problem := range problems {
		errs = append(errs, problem.err)
		unknownFields = unknownFields && problem.unknownField
	}

	msg := fmt.Sprintf("%d problems", len(errs))
	if unknownFields {
		msg = fmt.Sprintf("%d unknown fields", len(errs))
	}

	return NewSummary(msg, errs...)
}

// rejectionCause returns err, a rejection at a source token, as the cause
// of the [*Error] that [Node.useRejection] returns.
func rejectionCause(err yaml.Error) error {
	msg, label := rejectionText(err)

	return markDecode(yamlMessage(err, msg), label)
}

// useRejection returns err, a rejection at a source token, as a problem of
// a value that the decode read on steps. The argument path is the `$` path
// of the read, through the aliases and `<<` merge keys that read the value.
// [Node.useLocation] locates the problem.
func (n *Node) useRejection(err yaml.Error, path paths.Path, steps []yamldecode.Step) decodeProblem {
	tk := err.GetToken()

	return decodeProblem{
		err: Invalid(rejectionCause(err), n.useLocation(tk, path, steps)...),
		at:  position.NewFromToken(tk),
	}
}

// useLocation returns the options that locate a problem at tk, a token of
// the source by which the decoder names a value or a key. The decode read
// the value on steps, at path, a `$` path. The problem carries path when
// path binds at the node of the token, as a [Validator] error at path binds
// there. A value inside an anchor that an alias brings in thus reports the
// path through the alias, at the position of the value. A path that selects
// the alias that the steps lead to, which the document holds for the value
// itself, also names the use. The problem then carries the path at the
// position of the node of the token. Where path binds elsewhere, as when a
// later entry of the same key takes it, the problem binds where
// [Node.rejectionLocation] puts the token. So does a problem of the value
// of the decode itself. The decoder never names a key by its "?". So a "?"
// names a mapping, as [pathindex.Index.OfValues] reads it.
func (n *Node) useLocation(tk *token.Token, path paths.Path, steps []yamldecode.Step) []ErrorOption {
	index := n.doc.pathIndex().OfValues()
	owner := index.OwnerToken(tk)

	switch {
	case path.Equal(n.base) || owner == nil:
		return n.rejectionLocation(index, tk)

	case n.bindsAt(path, owner):
		return []ErrorOption{AtPath(path)}

	case n.selectsAlias(path, steps):
		return []ErrorOption{AtPath(path), AtToken(owner)}

	default:
		return n.rejectionLocation(index, tk)
	}
}

// valueLocation returns the location of the value that the decoder read on
// steps. When the path that [stepsPath] spells selects the value, the
// result is that path. A decode into a map reads each entry, so another
// entry can take the path, such as a later entry of the same key or an
// entry that overrides a merged one. The node of the last step tells which
// entry the decoder read.
//
// Where another entry takes the path, valueLocation locates the value as a
// decode locates a rejection there. [Node.useLocation] locates a value of
// the document. For a value of a reference document,
// [Node.referenceLocation] locates the alias that led the decoder to it.
// The result has a position when no path selects the value, such as for the
// earlier of two entries of one key. It keeps the path of the read when no
// path spells the way to the value. The path of the result is a `$` path,
// except where the result keeps the path of the read.
//
// A value below a key that no path spells binds at the mapping that holds
// the key, so valueLocation locates that mapping. The value of an inline
// alias field binds at the mapping that holds the merge key. The location
// does not change for the value that the decode reads and for a step
// without a node.
func (n *Node) valueLocation(steps []yamldecode.Step, scope *decodeScope) readPath {
	at := stepsPath(steps)

	if i := slices.IndexFunc(steps, func(s yamldecode.Step) bool { return s.Unnamed }); i >= 0 {
		steps = steps[:i]
	}

	for len(steps) > 0 && steps[len(steps)-1].Merge {
		steps = steps[:len(steps)-1]
	}

	if len(steps) == 0 || astnode.IsNil(steps[len(steps)-1].Node) {
		return at
	}

	var opts []ErrorOption

	path := n.base.Join(at.path)

	if tk := yamldecode.ValueToken(steps[len(steps)-1].Node); n.holdsToken(tk) {
		opts = n.useLocation(tk, path, steps)
	} else {
		use, found := n.referenceRead(scope, steps)
		if !found || n.bindsAt(path, use.alias.Token) {
			return at
		}

		opts = n.referenceLocation(use)
	}

	var located errorConfig

	for _, opt := range opts {
		opt(&located)
	}

	if located.hasPath {
		at.path = located.path
	}

	at.loc = located.loc

	return at
}

// selectsAlias reports whether path, a `$` path, selects the alias of the
// document that steps, the steps of the decoder on path, lead to. An entry
// that overrides a merged one can take the path of the merged entry. The
// alias at that path is then not the one that the decoder read.
// SelectsAlias reports false without steps.
func (n *Node) selectsAlias(path paths.Path, steps []yamldecode.Step) bool {
	tk, err := n.doc.pathResolver().Token(path)
	if err != nil || tk == nil || tk.Type != token.AliasType || len(steps) == 0 {
		return false
	}

	alias, ok := astnode.Content(steps[len(steps)-1].Node).(*ast.AliasNode)

	return ok && alias.Start == tk
}

// decodeProblem is one problem of a decode, before the Node binds it.
type decodeProblem struct {
	// The problem, located at the path of the use that read the value.
	err error
	// The position that marks the problem among the others, which is the
	// position of the value the problem is about.
	at position.Position
	// The order in which the decoder reported the problem, which orders
	// the problems at one position.
	order int
	// Whether the problem is the rejection of an unknown field.
	unknownField bool
}

// sortProblems sorts problems in the order of the source. The problems at
// one position come in the order the decoder reported them.
func sortProblems(problems []decodeProblem) {
	slices.SortFunc(problems, func(a, b decodeProblem) int {
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.order, b.order))
	})
}

// rejectionLabel returns the sentinel a rejection of the given label
// matches, as [rejection.Classify] labels it: [ErrWrongKind],
// [ErrOverflow], or [ErrUnknownField], or nil for [rejection.None].
func rejectionLabel(label rejection.Label) error {
	switch label {
	case rejection.WrongKind:
		return ErrWrongKind
	case rejection.Overflow:
		return ErrOverflow
	case rejection.UnknownField:
		return ErrUnknownField
	default:
		return nil
	}
}

// rejectionLocation returns the options that locate a rejection at tk by
// the `$` path of its node. The argument index is the index of the
// document that finds the node, from [pathindex.Index.OfValues] for the
// token of a rejected value. The rejection then binds where a [Validator]
// error at that path binds. The path reads through the `<<` merge keys of
// the document, as [pathindex.Index.MergedOwnerPath] spells it, when it
// binds at the node. A later entry of the same key can take that path. The
// path then leads through the merge keys, as [pathindex.Index.OwnerPath]
// spells it. The function adds the token of the node when a later entry
// with the same key takes that path too. It also adds the token when the
// path does not select anything, as below a tag that converts a collection.
// So an alias binds at its "*" as it does where the path selects it.
//
// For a Node at a local alias, a rejection at the root of the content that
// the alias reads binds at the path of the Node, and thus at the alias. A
// rejection at the root of a Node at a tagged alias or at an alias to a
// reference document binds there too.
func (n *Node) rejectionLocation(index *pathindex.Index, tk *token.Token) []ErrorOption {
	resolver := n.doc.pathResolver()

	path, selects, ok := index.OwnerPath(resolver, tk)
	if !ok {
		return []ErrorOption{AtToken(tk)}
	}

	if n.readsRoot(index, tk) {
		return []ErrorOption{AtPath(n.base)}
	}

	if merged, ok := index.MergedOwnerPath(resolver, tk); ok && n.bindsAt(merged, index.OwnerToken(tk)) {
		return []ErrorOption{AtPath(merged)}
	}

	if selects {
		return []ErrorOption{AtPath(path)}
	}

	return []ErrorOption{AtPath(path), AtToken(index.OwnerToken(tk))}
}
