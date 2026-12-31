package niceyaml_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/schema"
)

// hours validates itself with an `@` path that reads from the hours.
type hours struct {
	Open  string `yaml:"open"`
	Close string `yaml:"close"`
}

func (h hours) Validate() error {
	if h.Close < h.Open {
		return yamltest.ErrorAt("closes before it opens", "close")
	}

	return nil
}

// wrappedHours validates itself through the check of hours, and adds
// context around the located error that check returns.
type wrappedHours struct {
	Open  string `yaml:"open"`
	Close string `yaml:"close"`
}

func (h wrappedHours) Validate() error {
	err := hours(h).Validate()
	if err != nil {
		return fmt.Errorf("hours check: %w", err)
	}

	return nil
}

// anchoredOpen validates itself with an error at a path whose anchor its
// open field names. The name "doc" gives the `$` path of the root key
// name, and any other name gives the `@` path of its own open field.
type anchoredOpen struct {
	Open string `yaml:"open"`
}

func (a anchoredOpen) Validate() error {
	path := paths.Current().Child("open")
	if a.Open == "doc" {
		path = paths.Doc().Child("name")
	}

	return niceyaml.NewError("bad open", niceyaml.AtPath(path))
}

// schedule validates itself with a summary of its violations, each with an
// `@` path that reads from the schedule.
type schedule struct {
	Open  string `yaml:"open"`
	Close string `yaml:"close"`
}

func (s schedule) Validate() error {
	var errs []error

	if s.Open == "" {
		errs = append(errs, yamltest.ErrorAt("open is empty", "open"))
	}

	if s.Close == "" {
		errs = append(errs, yamltest.ErrorAt("close is empty", "close"))
	}

	return niceyaml.NewSummary("invalid schedule", errs...)
}

// conflictingSchedule validates itself with one problem without a location
// and names the values in conflict as details, each with an `@` path that
// reads from the schedule.
type conflictingSchedule struct {
	Open  string `yaml:"open"`
	Close string `yaml:"close"`
}

func (conflictingSchedule) Validate() error {
	return niceyaml.NewError("schedule conflicts", niceyaml.WithDetails(
		yamltest.ErrorAt("opens here", "open"),
		yamltest.ErrorAt("closes here", "close"),
	))
}

// item validates itself through a pointer receiver.
type item struct {
	Name  string  `json:"name"`
	Price float64 `json:"price"`
}

func (it *item) Validate() error {
	if it.Price < 0 {
		return yamltest.ErrorAt("negative price", "price")
	}

	return nil
}

// signed validates itself with a message that names its value.
type signed struct {
	N int `yaml:"n"`
}

func (s signed) Validate() error {
	if s.N < 0 {
		return yamltest.ErrorAt(fmt.Sprintf("negative %d", s.N), "n")
	}

	return nil
}

var (
	// The error a value reports when its children ran after it.
	errOrder = errors.New("children ran after the parent")
	// The error every Validate of a ring reports.
	errRing = errors.New("ring")
	// The error every Validate of a loop reports.
	errLoop = errors.New("loop")

	// Decodes a grade from its name, the only form a document gives it.
	gradeNames = niceyaml.CustomUnmarshaler(func(_ context.Context, g *grade, decode func(any) error) error {
		var name string

		err := decode(&name)
		if err != nil {
			return err
		}

		if name != "high" {
			return fmt.Errorf("unknown grade %q", name)
		}

		*g = gradeHigh

		return nil
	})
)

// countStrings returns an option whose function decodes every string of a
// decode into a typed value, the keys of its maps among them, and counts
// its calls in n.
func countStrings(n *int) niceyaml.DecodeOption {
	return niceyaml.OverrideTypeRules(
		niceyaml.CustomUnmarshaler(func(_ context.Context, s *string, decode func(any) error) error {
			// The function decodes a string, so its decode reads a second
			// type that the function does not decode.
			type text string

			*n++

			return decode((*text)(s))
		}),
	)
}

// Hours is hours under an exported name, for embedding without a tag.
type Hours = hours

// Named requires a name, for embedding.
type Named struct {
	Name string `yaml:"name"`
}

func (n Named) Validate() error {
	if n.Name == "" {
		return yamltest.ErrorAt("name required", "name")
	}

	return nil
}

// Counted counts the runs of its Validate, for embedding.
type Counted struct {
	Name string `yaml:"name"`

	runs int
}

func (c *Counted) Validate() error {
	c.runs++

	return nil
}

// Positive decodes itself from an integer and rejects a negative one, for
// embedding.
type Positive int

func (p *Positive) UnmarshalYAML(b []byte) error {
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return fmt.Errorf("positive: %w", err)
	}

	*p = Positive(n)

	return nil
}

func (p Positive) Validate() error {
	if p < 0 {
		return niceyaml.NewError("negative")
	}

	return nil
}

// innerPositive is Positive under an unexported name, for embedding as an
// unexported field.
type innerPositive = Positive

// PositiveWrapper decodes itself through the Positive it embeds.
type PositiveWrapper struct {
	Positive
}

// PositivePointer decodes itself through the Positive it points to, so it
// holds a nil Positive until a document sets it.
type PositivePointer struct {
	*Positive
}

// declaredDecode gets Validate from the Positive it embeds, but decodes
// itself through an UnmarshalYAML of its own that leaves Positive
// negative.
type declaredDecode struct {
	Positive
}

func (d *declaredDecode) UnmarshalYAML([]byte) error {
	d.Positive = -1

	return nil
}

// textDecode declares an UnmarshalText, but go-yaml decodes it through the
// UnmarshalYAML of the Positive it embeds, which it checks first.
type textDecode struct {
	Positive
}

func (*textDecode) UnmarshalText([]byte) error {
	return errors.New("text ran")
}

// declaredValidate embeds Named and declares a Validate of its own on its
// value.
type declaredValidate struct {
	Named
}

func (declaredValidate) Validate() error {
	return errors.New("parent ran")
}

// declaredPointerValidate embeds Named and declares a Validate of its own
// on its pointer.
type declaredPointerValidate struct {
	Named
}

func (*declaredPointerValidate) Validate() error {
	return errors.New("parent ran")
}

// nested holds SelfValidator values at every depth and in every kind of
// field.
type nested struct {
	Hours    hours            `yaml:"hours"`
	Items    []item           `yaml:"items"`
	ByName   map[string]item  `yaml:"by_name"`
	ByID     map[int]item     `yaml:"by_id"`
	Backup   *hours           `yaml:"backup"`
	Untagged hours            // decodes under "untagged"
	Ignored  hours            `yaml:"-"`
	private  hours            //nolint:unused // An unexported field is not decoded.
	Any      any              `yaml:"any"`
	Fixed    [2]item          `yaml:"fixed"`
	Deep     map[string][]any `yaml:"deep"`
}

func TestDocument_Decode_NestedSelfValidator(t *testing.T) {
	t.Parallel()

	// Hours that close before they open, under the key hours.
	cafe := yamltest.FirstDocument(t, stringtest.Input(`
		hours:
		  open: "09:00"
		  close: "08:00"
	`), niceyaml.WithName("cafe.yaml"))

	t.Run("a nested field reports its path", func(t *testing.T) {
		t.Parallel()

		_, err := cafe.Decode[nested](t.Context())
		require.EqualError(t, err, "cafe.yaml:3:10: $.hours.close: closes before it opens")

		assert.Equal(t, "$.hours.close", yamltest.PathOf(t, yamltest.RequireError(t, err)).String())
	})

	t.Run("context a Validate adds around a located error follows the path", func(t *testing.T) {
		t.Parallel()

		_, err := cafe.Decode[struct {
			Hours wrappedHours `yaml:"hours"`
		}](t.Context())

		// The wrapper holds the message alone, so the decode names the
		// joined path once, in front of the context.
		require.EqualError(t, err, "cafe.yaml:3:10: $.hours.close: hours check: closes before it opens")

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "hours check: closes before it opens", bound.Message())

		assert.Equal(t, "$.hours.close", yamltest.PathOf(t, bound).String())

		// The Validate alone returns the message with no path in it, and
		// FormatError reads the path from the Error it wraps.
		unbound := wrappedHours{Open: "09:00", Close: "08:00"}.Validate()
		require.EqualError(t, unbound, "hours check: closes before it opens")
		assert.Equal(
			t,
			"@.close: hours check: closes before it opens",
			niceyaml.FormatError(unbound, niceyaml.WithContextLines(0)),
		)
	})

	t.Run("the errors a summary under a field heads report the joined path", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			schedule:
			  open: ""
			  close: ""
		`), niceyaml.WithName("cafe.yaml"))

		_, err := doc.Decode[struct {
			Schedule schedule `yaml:"schedule"`
		}](t.Context())
		// The summary is a heading, so the decode rebases it under the
		// field without giving it a location.
		require.EqualError(t, err, stringtest.JoinLF(
			"cafe.yaml: invalid schedule",
			"cafe.yaml:2:9: $.schedule.open: open is empty",
			"cafe.yaml:3:10: $.schedule.close: close is empty",
		))

		bound := yamltest.RequireSourceError(t, err)
		require.Len(t, yamltest.ProblemsOf(bound), 2)

		assert.Equal(t, "cafe.yaml:2:9: $.schedule.open: open is empty", yamltest.ProblemsOf(bound)[0].Bound.Error())
		assert.Equal(t, "cafe.yaml:3:10: $.schedule.close: close is empty", yamltest.ProblemsOf(bound)[1].Bound.Error())

		assert.Equal(t, "$.schedule.close", yamltest.PathOf(t, yamltest.ProblemsOf(bound)[1]).String())

		assert.Equal(t, stringtest.JoinLF(
			"cafe.yaml: invalid schedule",
			"|-- 2:9: $.schedule.open: open is empty",
			"`-- 3:10: $.schedule.close: close is empty",
			"",
			"   1 | schedule:",
			`   2 |   open: ""`,
			"     |         ^^ open is empty",
			`   3 |   close: ""`,
			"     |          ^^ close is empty",
		), niceyaml.FormatError(err))
	})

	t.Run("a problem with no location under a field binds as a scoped bind does", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			schedule:
			  open: "09:00"
			  close: "08:00"
		`), niceyaml.WithName("cafe.yaml"))

		_, err := doc.Decode[struct {
			Schedule conflictingSchedule `yaml:"schedule"`
		}](t.Context())

		want := stringtest.JoinLF(
			"cafe.yaml:1:1: $.schedule: schedule conflicts",
			"|-- 2:9: $.schedule.open: opens here",
			"`-- 3:10: $.schedule.close: closes here",
		)

		// The problem takes the location of the field whatever its details
		// carry, and the details keep their own.
		require.EqualError(t, err, "cafe.yaml:1:1: $.schedule: schedule conflicts")
		assert.Equal(t, want, report(err))

		scoped := yamltest.At(t, doc, paths.Current().Child("schedule")).Bind(conflictingSchedule{}.Validate())
		require.EqualError(t, scoped, err.Error())
		assert.Equal(
			t,
			niceyaml.FormatError(err, niceyaml.WithContextLines(1)),
			niceyaml.FormatError(scoped, niceyaml.WithContextLines(1)),
		)
	})

	t.Run("elements and entries report their index or key", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			items:
			  - name: tea
			    price: 1
			  - name: coffee
			    price: -1
			by_name:
			  scone:
			    price: -2
			by_id:
			  7:
			    price: -3
			fixed:
			  - price: 0
			  - price: -4
			deep:
			  menu:
			    - {price: -5}
		`), niceyaml.WithName("cafe.yaml"))

		_, err := doc.Decode[nested](t.Context())
		require.Error(t, err)

		// The deep any holds maps and slices of any, which are empty.
		assert.ElementsMatch(t, []string{
			"cafe.yaml:5:12: $.items[1].price: negative price",
			"cafe.yaml:8:12: $.by_name.scone.price: negative price",
			"cafe.yaml:11:12: $.by_id.7.price: negative price",
			"cafe.yaml:14:12: $.fixed[1].price: negative price",
		}, errorTexts(yamltest.ProblemsOf(err)))
	})

	t.Run("a field validates at the path its tags give it, or not at all", func(t *testing.T) {
		t.Parallel()

		type jsonTagged struct {
			Opening hours `json:"opening"`
		}

		type withInline struct {
			Name  string `yaml:"name"`
			Hours hours  `yaml:",inline"`
		}

		type embedded struct {
			Name string `yaml:"name"`
			Hours
		}

		type named struct {
			Named
		}

		type base struct {
			Port positive `yaml:"port"`
			Host string   `yaml:"host"`
		}

		type mid struct {
			Base base   `yaml:",inline"`
			Host string `yaml:"host"`
		}

		type shadowed struct {
			Base base     `yaml:",inline"`
			Port positive `yaml:"port"`
		}

		type shadowedPointer struct {
			Base *base    `yaml:",inline"`
			Port positive `yaml:"port"`
		}

		type deep struct {
			Mid  mid      `yaml:",inline"`
			Port positive `yaml:"port"`
		}

		type shadowedSelf struct {
			Base selfBase `yaml:",inline"`
			Port int      `yaml:"port"`
		}

		type shadowedSelfPointer struct {
			Base *selfBase `yaml:",inline"`
			Port int       `yaml:"port"`
		}

		type middleSelf struct {
			Port selfBase `yaml:",inline"`
		}

		type shadowedMiddle struct {
			Middle middleSelf `yaml:",inline"`
			Port   int        `yaml:"port"`
		}

		type anchorValue struct {
			Base base `yaml:",inline,alias"`
			Port int  `yaml:"port"`
		}

		type anchorPointer struct {
			Base *base `yaml:",inline,alias"`
			Port int   `yaml:"port"`
		}

		type anchorMiddle struct {
			Mid  mid `yaml:",inline,alias"`
			Port int `yaml:"port"`
		}

		type anchorShadowed struct {
			Outer shadowed `yaml:",inline,alias"`
			Port  int      `yaml:"port"`
		}

		type anchorNested struct {
			Outer anchorValue `yaml:",inline,alias"`
			Port  int         `yaml:"port"`
		}

		type anchorNestedTwice struct {
			Outer anchorNested `yaml:",inline,alias"`
		}

		type anchorInside struct {
			Inner anchorValue `yaml:",inline"`
		}

		type anchorInsidePointer struct {
			Inner *anchorValue `yaml:",inline"`
		}

		type anchorInsideTwice struct {
			Outer anchorInside `yaml:",inline"`
			Port  int          `yaml:"port"`
		}

		type anchorAround struct {
			Outer anchorInside `yaml:",inline,alias"`
		}

		type inlinePointer struct {
			*Named `yaml:",inline"`

			Spec string `yaml:"spec"`
		}

		type namedPointer struct {
			*Named

			Spec string `yaml:"spec"`
		}

		type ignored struct {
			Named `yaml:"-"`

			Title string `yaml:"name"`
		}

		tcs := map[string]struct {
			target any
			input  string
			err    string
			opts   []niceyaml.DecodeOption
		}{
			"a pointer walks when set": {
				target: new(nested),
				input: stringtest.Input(`
					hours: {open: "09:00", close: "17:00"}
					backup: {open: "09:00", close: "08:00"}
				`),
				err: "2:32: $.backup.close: closes before it opens",
			},
			"a pointer skips when nil": {
				target: new(nested),
				input:  `hours: {open: "09:00", close: "17:00"}`,
			},
			"a field without a tag decodes under its lowercased name": {
				target: new(nested),
				input: stringtest.Input(`
					hours: {open: "09:00", close: "17:00"}
					untagged: {open: "09:00", close: "08:00"}
				`),
				err: "2:34: $.untagged.close: closes before it opens",
			},
			"a json tag names the field when there is no yaml tag": {
				target: new(jsonTagged),
				input:  `opening: {open: "09:00", close: "08:00"}`,
				err:    "1:33: $.opening.close: closes before it opens",
			},
			"an inline field keeps the path of its parent": {
				target: new(withInline),
				input: stringtest.Input(`
					name: x
					open: "09:00"
					close: "08:00"
				`),
				err: "3:8: $.close: closes before it opens",
			},
			"an embedded struct without inline decodes under its name": {
				target: new(embedded),
				input: stringtest.Input(`
					name: x
					hours: {open: "09:00", close: "08:00"}
				`),
				err: "2:31: $.hours.close: closes before it opens",
			},
			"an embedded validator reports under its name": {
				target: new(named),
				input:  `named: {name: ""}`,
				err:    "1:15: $.named.name: name required",
			},
			"an inline struct its parent shadows does not validate": {
				target: new(shadowed),
				input:  stringtest.LinesLF("host: a", "port: 8080"),
			},
			"an inline pointer its parent shadows does not validate": {
				target: new(shadowedPointer),
				input:  stringtest.LinesLF("host: a", "port: 8080"),
			},
			"a parent field that shadows an inline field still validates": {
				target: new(shadowed),
				input:  stringtest.LinesLF("host: a", "port: 0"),
				err:    "2:7: $.port: must be positive",
			},
			"a field below a deeper inline struct validates": {
				target: new(deep),
				input:  stringtest.LinesLF("host: a", "port: 0"),
				err: stringtest.JoinLF(
					"2:7: $.port: must be positive",
					"2:7: $.port: must be positive",
				),
			},
			"an inline struct that decodes itself validates a field its parent names too": {
				target: new(shadowedSelf),
				input:  stringtest.LinesLF("host: a", "port: 0"),
				err:    "2:7: $.port: must be positive",
			},
			"an inline pointer that decodes itself validates a field its parent names too": {
				target: new(shadowedSelfPointer),
				input:  stringtest.LinesLF("host: a", "port: 0"),
				err:    "2:7: $.port: must be positive",
			},
			"an inline field of an inline struct validates when its parent names its Go name": {
				target: new(shadowedMiddle),
				input:  stringtest.LinesLF("host: a", "port: 0"),
				err:    "2:7: $.port: must be positive",
			},
			"an inline struct that reads an anchor validates a field its parent names too": {
				target: new(struct {
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b}"),
				err:   "1:14: $.a.port: must be positive",
			},
			"an inline struct that reads an anchor validates beside a key of its parent": {
				target: new(struct {
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			"an inline pointer that reads an anchor validates a field its parent names too": {
				target: new(struct {
					B any           `yaml:"b"`
					A anchorPointer `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b}"),
				err:   "1:14: $.a.port: must be positive",
			},
			"an inline pointer that reads an anchor does not validate without a merge key": {
				target: new(anchorPointer),
				input:  "port: 3\n",
			},
			"an inline struct that reads an anchor does not validate a shared field without a merge key": {
				target: new(anchorValue),
				input:  "port: 3\n",
			},
			"an inline struct does not validate a shared field that its anchor leaves out": {
				target: new(struct {
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {host: a}", "a: {<<: *b, port: 3}"),
			},
			"an inline pointer does not validate a shared field that its anchor leaves out": {
				target: new(struct {
					B any           `yaml:"b"`
					A anchorPointer `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {host: a}", "a: {<<: *b, port: 3}"),
			},
			// The decoder reads an inline alias field only from a merge key
			// whose value is one alias.
			"an inline struct does not validate a shared field of a sequence of anchors": {
				target: new(struct {
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: [*b], port: 3}"),
			},
			// A key that is not a string does not hide the other keys of its
			// mapping.
			"an inline struct validates a shared field of an anchor with an integer key": {
				target: new(struct {
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {8: x, port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:20: $.b.port: must be positive",
			},
			"an inline struct does not validate a shared field that an anchor with an integer key leaves out": {
				target: new(struct {
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {8: x}", "a: {<<: *b, port: 3}"),
			},
			"an inline struct validates a shared field of an anchor that merges an integer key": {
				target: new(struct {
					C any         `yaml:"c"`
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("c: &c {8: x}", "b: &b {<<: *c, port: -1}", "a: {<<: *b}"),
				err:   "2:22: $.a.port: must be positive",
			},
			"an inline struct validates a shared field merged beside an integer key": {
				target: new(struct {
					C any         `yaml:"c"`
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("c: &c {8: x, port: -1}", "b: &b {<<: *c}", "a: {<<: *b, port: 3}"),
				err:   "1:20: $.c.port: must be positive",
			},
			"an inline struct validates a shared field that its anchor merges": {
				target: new(struct {
					C any         `yaml:"c"`
					B any         `yaml:"b"`
					A anchorValue `yaml:"a"`
				}),
				input: stringtest.LinesLF("c: &c {port: -1}", "b: &b {<<: *c}", "a: {<<: *b}"),
				err:   "1:14: $.a.port: must be positive",
			},
			"an anchor struct inside another validates a shared field of the inner anchor": {
				target: new(struct {
					C any          `yaml:"c"`
					B any          `yaml:"b"`
					A anchorNested `yaml:"a"`
				}),
				input: stringtest.LinesLF("c: &c {port: -1}", "b: &b {<<: *c}", "a: {<<: *b}"),
				err:   "1:14: $.a.port: must be positive",
			},
			"an anchor struct inside another does not validate without an inner anchor": {
				target: new(struct {
					B any          `yaml:"b"`
					A anchorNested `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: 1}", "a: {<<: *b}"),
			},
			"an anchor struct inside one that did not read an anchor does not validate": {
				target: new(struct {
					B any               `yaml:"b"`
					A anchorNestedTwice `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: 1}", "a: {<<: *b}"),
			},
			"an anchor struct inside an inline struct validates a shared field": {
				target: new(struct {
					B any          `yaml:"b"`
					A anchorInside `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			"an anchor struct inside an inline pointer validates a shared field": {
				target: new(struct {
					B any                 `yaml:"b"`
					A anchorInsidePointer `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			"an anchor struct inside two inline structs validates a shared field": {
				target: new(struct {
					B any               `yaml:"b"`
					A anchorInsideTwice `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			"an anchor struct inside an inline struct does not validate a shared field its anchor leaves out": {
				target: new(struct {
					B any          `yaml:"b"`
					A anchorInside `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {host: a}", "a: {<<: *b, port: 3}"),
			},
			"an anchor struct inside an inline struct does not validate a shared field without a merge key": {
				target: new(struct {
					B any          `yaml:"b"`
					A anchorInside `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {port: 3}"),
			},
			"an anchor struct inside an inline struct of another validates a shared field of the inner anchor": {
				target: new(struct {
					C any          `yaml:"c"`
					B any          `yaml:"b"`
					A anchorAround `yaml:"a"`
				}),
				input: stringtest.LinesLF("c: &c {port: -1}", "b: &b {<<: *c, port: 3}", "a: {<<: *b}"),
				err:   "1:14: $.c.port: must be positive",
			},
			"an anchor struct inside an inline struct of another does not validate without an inner anchor": {
				target: new(struct {
					B any          `yaml:"b"`
					A anchorAround `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: 1}", "a: {<<: *b}"),
			},
			// The unmarshaler gets the content of the anchor in place of the
			// alias, so the inline struct does not read an anchor.
			"an anchor struct inside a struct that decodes itself does not validate a field it did not read": {
				target: new(struct {
					B any        `yaml:"b"`
					A anchorSelf `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: 1}", "a: {<<: *b, port: 3}"),
			},
			// A decode function reads the alias, so the inline struct reads
			// the anchor.
			"an anchor struct inside a struct with a decode function validates a shared field": {
				target: new(struct {
					B any            `yaml:"b"`
					A anchorCallback `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			"an anchor struct inside a struct that a function decodes validates a shared field": {
				target: new(struct {
					B any          `yaml:"b"`
					A anchorCustom `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				opts: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(
					func(_ context.Context, v *anchorCustom, decode func(any) error) error {
						type fields anchorCustom

						return decode((*fields)(v))
					},
				))},
				err: "1:14: $.b.port: must be positive",
			},
			"an anchor struct inside a struct with a decode function and a context validates a shared field": {
				target: new(struct {
					B any                   `yaml:"b"`
					A anchorCallbackContext `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			"an anchor struct inside a struct with a decode function does not validate without a merge key": {
				target: new(anchorCallback),
				input:  "port: 3\n",
			},
			"an anchor struct inside a struct with a decode function does not validate a key its anchor leaves out": {
				target: new(struct {
					B any            `yaml:"b"`
					A anchorCallback `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {host: a}", "a: {<<: *b, port: 3}"),
			},
			"an anchor struct inside an embedded struct with a decode function validates a shared field": {
				target: new(struct {
					B any                    `yaml:"b"`
					A anchorCallbackEmbedded `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			"an anchor struct inside an inline struct with a decode function validates a shared field": {
				target: new(struct {
					B any `yaml:"b"`
					A struct {
						Inner anchorCallback `yaml:",inline"`
					} `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b, port: 3}"),
				err:   "1:14: $.b.port: must be positive",
			},
			// The elements of a slice that decodes itself do not have to
			// stand where the document writes them. Here the element
			// without a merge key stands at the index of the other.
			"an anchor struct inside a slice that decodes itself does not validate a field it did not read": {
				target: new(struct {
					B any            `yaml:"b"`
					A anchorReversed `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: 1}", "a: [{<<: *b}, {port: 3}]"),
			},
			// The same holds for the elements of a slice that a struct
			// with a decode function holds.
			"an anchor struct inside a slice of a struct with a decode function does not validate a field it did not read": {
				target: new(struct {
					B any                 `yaml:"b"`
					A anchorItemsReversed `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: 1}", "a: {items: [{<<: *b}, {port: 3}]}"),
			},
			"an anchor struct inside a map of a struct with a decode function does not validate a field it did not read": {
				target: new(struct {
					B any              `yaml:"b"`
					A anchorMapSwapped `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: 1}", "a: {items: {x: {<<: *b}, y: {port: 3}}}"),
			},
			// The slice around a value that decodes itself does not hide
			// what the value reads.
			"an anchor struct with a decode function inside a slice validates a shared field": {
				target: new(struct {
					B any              `yaml:"b"`
					A []anchorCallback `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: [{<<: *b, port: 3}]"),
				err:   "1:14: $.b.port: must be positive",
			},
			"a field below an inline struct that reads an anchor validates": {
				target: new(struct {
					B any          `yaml:"b"`
					A anchorMiddle `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b}"),
				err:   "1:14: $.a.port: must be positive",
			},
			"an anchor struct still shadows its own inline struct": {
				target: new(struct {
					B any            `yaml:"b"`
					A anchorShadowed `yaml:"a"`
				}),
				input: stringtest.LinesLF("b: &b {port: -1}", "a: {<<: *b}"),
				err:   "1:14: $.a.port: must be positive",
			},
			"a nil inline embedded pointer does not validate": {
				target: new(inlinePointer),
				input:  "# empty\n",
			},
			"a nil named embedded pointer does not validate": {
				target: new(namedPointer),
				input:  "spec: x\n",
			},
			"an ignored embedded field does not validate": {
				target: new(ignored),
				input:  "name: hello",
			},
			"an ignored field the caller set does not validate": {
				target: &nested{Ignored: hours{Open: "09:00", Close: "08:00"}},
				input:  `hours: {open: "09:00", close: "17:00"}`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := yamltest.FirstDocument(t, tc.input).DecodeInto(t.Context(), tc.target, tc.opts...)
				requireValidation(t, err, tc.err)
			})
		}
	})

	t.Run("an inline struct validates a shared field that a reference document sets", func(t *testing.T) {
		t.Parallel()

		type base struct {
			Port positive `yaml:"port"`
		}

		type service struct {
			Base base `yaml:",inline,alias"`
			Port int  `yaml:"port"`
		}

		tcs := map[string]struct {
			references string
			input      string
			err        string
		}{
			"anchor of the merge key": {
				references: "b: &b {port: -1}\n",
				input:      "a: {<<: *b, port: 3}\n",
				err:        "1:9: $.a.<<.port: must be positive",
			},
			"anchor of the merge key without a key beside it": {
				references: "b: &b {port: -1}\n",
				input:      "a: {<<: *b}\n",
				err:        "1:9: $.a.port: must be positive",
			},
			"anchor of the merge key without the field": {
				references: "b: &b {host: x}\n",
				input:      "a: {<<: *b, port: 3}\n",
			},
			"anchor of the struct": {
				references: "b: &b {port: -1}\nc: &c {<<: *b, port: 3}\n",
				input:      "a: *c\n",
				err:        "1:4: $.a.port: must be positive",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.references))

				_, err := doc.Decode[map[string]service](t.Context())
				requireValidation(t, err, tc.err)
			})
		}
	})

	t.Run("an embedded validator runs once", func(t *testing.T) {
		t.Parallel()

		type inline struct {
			Counted `yaml:",inline"`
		}

		got, err := yamltest.FirstDocument(t, "name: x").Decode[inline](t.Context())
		require.NoError(t, err)
		assert.Equal(t, 1, got.runs)
	})

	t.Run("a struct that embeds a validator runs its own Validate", func(t *testing.T) {
		t.Parallel()

		type parent struct {
			Value   declaredValidate        `yaml:"value"`
			Pointer declaredPointerValidate `yaml:"pointer"`
		}

		dd := yamltest.FirstDocument(t, stringtest.Input(`
			value: {named: {name: x}}
			pointer: {named: {name: x}}
		`))

		_, err := dd.Decode[parent](t.Context())
		require.EqualError(t, err, stringtest.JoinLF(
			"1:1: $.value: parent ran",
			"2:1: $.pointer: parent ran",
		))
	})

	t.Run("an embedded field that decodes its struct validates at the struct", func(t *testing.T) {
		t.Parallel()

		type wrapped struct {
			Positive
		}

		// Go-yaml calls the UnmarshalYAML of Positive ahead of the
		// UnmarshalText of time.Time.
		type both struct {
			Positive
			time.Time
		}

		// Go promotes the UnmarshalYAML of the Positive that shallow
		// embeds, which sits one field above the Positive in wrapped.
		type shallow struct {
			wrapped //nolint:unused // Only reflect reads the field.
			Positive
		}

		// The embedded pointer to looped reaches a second Positive, one
		// field deeper.
		type looped struct {
			*looped //nolint:unused // Only reflect reads the field.
			Positive
		}

		type parent struct {
			Wrapped  wrapped         `yaml:"wrapped"`
			Twice    PositiveWrapper `yaml:"twice"`
			Pointer  PositivePointer `yaml:"pointer"`
			Declared declaredDecode  `yaml:"declared"`
			Text     textDecode      `yaml:"text"`
			Both     both            `yaml:"both"`
			Shallow  shallow         `yaml:"shallow"`
			Looped   looped          `yaml:"looped"`
		}

		tcs := map[string]struct {
			input string
			err   string
		}{
			"embedded value": {
				input: "wrapped: -1\n",
				err:   "1:10: $.wrapped: negative",
			},
			"embedded through another embedded struct": {
				input: "twice: -1\n",
				err:   "1:8: $.twice: negative",
			},
			"nil embedded pointer": {
				input: "wrapped: 1\n",
			},
			"struct that declares its own unmarshaler validates the field at its own path": {
				input: "declared: -1\n",
				err:   "1:11: $.declared.positive: negative",
			},
			"struct that declares an unmarshaler go-yaml checks later": {
				input: "text: -1\n",
				err:   "1:7: $.text: negative",
			},
			"embedded field beside one with a later unmarshaler": {
				input: "both: -1\n",
				err:   "1:7: $.both: negative",
			},
			"embedded field above another with the same unmarshaler": {
				input: "shallow: -1\n",
				err:   "1:10: $.shallow: negative",
			},
			"embedded field beside a pointer to its own struct": {
				input: "looped: -1\n",
				err:   "1:9: $.looped: negative",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := yamltest.FirstDocument(t, tc.input).Decode[parent](t.Context())
				requireValidation(t, err, tc.err)
			})
		}
	})

	t.Run("an unexported embedded field validates", func(t *testing.T) {
		t.Parallel()

		type wrapped struct {
			innerPositive
		}

		type positives map[string]Positive

		// The scan reads the map in a bag through an unexported field, so
		// reflect refuses to set its entries into another value.
		type bag struct {
			positives //nolint:unused // Only reflect reads the field.
		}

		type opened struct {
			hours
		}

		type parent struct {
			hours

			Wrapped wrapped            `yaml:"wrapped"`
			ByName  map[string]wrapped `yaml:"by_name"`
			Bags    []bag              `yaml:"bags"`
			// Any holds a value the walk cannot take the address of.
			Any any `yaml:"any"`
		}

		tcs := map[string]struct {
			input string
			start parent
			err   string
		}{
			"field go-yaml leaves as it was": {
				input: "wrapped: 1\n",
				start: parent{hours: hours{Open: "09:00", Close: "08:00"}},
				err:   "1:1: $.hours.close: closes before it opens",
			},
			"field that decodes its struct": {
				input: "wrapped: -1\n",
				err:   "1:10: $.wrapped: negative",
			},
			"field that decodes a map value": {
				input: "by_name: {a: -1}\n",
				err:   "1:14: $.by_name.a: negative",
			},
			"map field under a slice go-yaml leaves as it was": {
				input: "wrapped: 1\n",
				start: parent{Bags: []bag{{positives: positives{"a": -1}}}},
				err:   "1:1: $.bags[0].positives.a: negative",
			},
			"field of a struct in an interface": {
				input: "wrapped: 1\n",
				start: parent{Any: opened{hours: hours{Open: "09:00", Close: "08:00"}}},
				err:   "1:1: $.any.hours.close: closes before it opens",
			},
			"field that decodes a struct in an interface": {
				input: "wrapped: 1\n",
				start: parent{Any: wrapped{innerPositive: -1}},
				err:   "1:1: $.any: negative",
			},
			"field that decodes a struct in an array in an interface": {
				input: "wrapped: 1\n",
				start: parent{Any: [1]wrapped{{innerPositive: -1}}},
				err:   "1:1: $.any[0]: negative",
			},
			"valid fields": {
				input: "wrapped: 1\nby_name: {a: 1}\n",
				start: parent{hours: hours{Open: "09:00", Close: "17:00"}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got := tc.start

				err := yamltest.FirstDocument(t, tc.input).DecodeInto(t.Context(), &got)
				requireValidation(t, err, tc.err)
			})
		}
	})

	t.Run("children validate before the parent, which runs whatever they return", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.Input(`
			hours: {open: "09:00", close: "08:00"}
			backup: {open: "09:00", close: "17:00"}
		`))

		// The parent runs after the child that failed, and its error sorts
		// beside the error of the child by position.
		_, err := dd.Decode[ordered](t.Context())
		require.EqualError(t, err, stringtest.JoinLF(
			"1:1: $: parent ran last",
			"1:31: $.hours.close: closes before it opens",
		))
		require.NotErrorIs(t, err, errOrder)

		dd = yamltest.FirstDocument(t, stringtest.Input(`
			hours: {open: "09:00", close: "17:00"}
			backup: {open: "09:00", close: "17:00"}
		`))

		_, err = dd.Decode[ordered](t.Context())
		require.EqualError(t, err, "1:1: $: parent ran last")
	})

	t.Run("every value that fails is reported", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			hours: {open: "09:00", close: "08:00"}
			backup: {open: "09:00", close: "08:00"}
		`), niceyaml.WithName("cafe.yaml"))

		_, err := doc.Decode[nested](t.Context())
		require.Error(t, err)

		assert.Equal(t, stringtest.JoinLF(
			"|-- cafe.yaml:1:31: $.hours.close: closes before it opens",
			"`-- cafe.yaml:2:32: $.backup.close: closes before it opens",
			"",
			`   1 | hours: {open: "09:00", close: "08:00"}`,
			"     |                               ^^^^^^^ closes before it opens",
			`   2 | backup: {open: "09:00", close: "08:00"}`,
			"     |                                ^^^^^^^ closes before it opens",
		), niceyaml.FormatError(err))
	})

	t.Run("WithSelfValidation false switches the walk off", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.Input(`
			hours: {open: "09:00", close: "08:00"}
		`))

		_, err := dd.Decode[nested](t.Context(), niceyaml.WithSelfValidation(false))
		require.NoError(t, err)
	})

	t.Run("a scoped decode reports paths from the document root", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.Input(`
			spec:
			  items:
			    - price: 1
			    - price: -1
		`), niceyaml.WithName("cafe.yaml"))

		_, err := yamltest.At(t, doc, paths.Current().Child("spec")).Decode[nested](t.Context())
		require.EqualError(t, err, "cafe.yaml:4:14: $.spec.items[1].price: negative price")
	})

	t.Run("a value that refers back to itself walks once", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "name: ring\n")

		ring := &ring{}
		ring.Next = ring

		require.ErrorIs(t, dd.DecodeInto(t.Context(), ring), errRing)
	})

	t.Run("a value two paths share reports once, and the parent on each path runs", func(t *testing.T) {
		t.Parallel()

		// The alias makes the child of p2 the same pointer as the child of
		// p1. The value reports under the first path alone, and the parent
		// on each path runs. DecodeInto keeps the decoded value on an
		// error, so the test can compare the pointers.
		type shared struct {
			P1 sharedParent `yaml:"p1"`
			P2 sharedParent `yaml:"p2"`
		}

		dd := yamltest.FirstDocument(t, stringtest.LinesLF(
			"p1: {x: &x {name: n, price: -1}}",
			"p2: {x: *x}",
		))

		var got shared

		err := dd.DecodeInto(t.Context(), &got)
		require.EqualError(t, err, stringtest.JoinLF(
			"1:1: $.p1: parent ran",
			"1:29: $.p1.x.price: negative price",
			"2:1: $.p2: parent ran",
		))
		require.NotNil(t, got.P1.X)
		require.Same(t, got.P1.X, got.P2.X)
	})

	t.Run("chained aliases walk in linear time", func(t *testing.T) {
		t.Parallel()

		// Every node holds the node before it twice, so a walk that
		// revisits a shared value under every path takes 2^40 steps. The
		// source turns the alias limit off, which refuses such a document.
		var sb strings.Builder

		sb.WriteString("n0: &n0 {}\n")

		for i := 1; i <= 40; i++ {
			fmt.Fprintf(&sb, "n%d: &n%d {a: *n%d, b: *n%d}\n", i, i, i-1, i-1)
		}

		dd := yamltest.FirstDocument(t, sb.String(), niceyaml.WithAliasLimit(false))

		_, err := dd.Decode[map[string]*chain](t.Context())
		require.NoError(t, err)
	})

	t.Run("a value that refers back through a map walks once", func(t *testing.T) {
		t.Parallel()

		type withExtra struct {
			Name  string         `yaml:"name"`
			Extra map[string]any `yaml:"extra"`
		}

		extra := map[string]any{}
		extra["self"] = extra

		got := withExtra{Extra: extra}
		dd := yamltest.FirstDocument(t, "name: x\n")

		require.NoError(t, dd.DecodeInto(t.Context(), &got))
	})

	t.Run("a cycle through shared values scans in linear time", func(t *testing.T) {
		t.Parallel()

		// Every mesh links to the next one twice, through a list or under
		// two keys of a map. The last links back to the first. So a scan
		// that reads a shared value again on every path takes 2^40 steps.
		type withMesh struct {
			Name string `yaml:"name"`
			Mesh *mesh  `yaml:"mesh"`
		}

		type withMapMesh struct {
			Name string   `yaml:"name"`
			Mesh *mapMesh `yaml:"mesh"`
		}

		bad := port(-1)

		tcs := map[string]struct {
			target any
			err    string
		}{
			"no port is set in a list": {
				target: &withMesh{Mesh: meshChain(40, nil)},
			},
			"a port at the far end of a list fails": {
				target: &withMesh{Mesh: meshChain(40, &bad)},
				err: "1:1: $.mesh" + strings.Repeat(".next[0]", 40) +
					".port: port out of range",
			},
			"no port is set in a map": {
				target: &withMapMesh{Mesh: mapMeshChain(40, nil)},
			},
			"a port at the far end of a map fails": {
				target: &withMapMesh{Mesh: mapMeshChain(40, &bad)},
				err: "1:1: $.mesh" + strings.Repeat(".next.a", 40) +
					".port: port out of range",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, "name: x\n")

				err := dd.DecodeInto(t.Context(), tc.target)
				requireValidation(t, err, tc.err)
			})
		}
	})

	t.Run("a value that leads back to a failed validator does not hide the values above it", func(t *testing.T) {
		t.Parallel()

		// The only validator at or below the loop is the loop itself, so
		// its scan stops. The stop below it leads back to the loop, which
		// failed, and the stops that hold it still run.
		type withLoop struct {
			Loop  loop  `yaml:"loop"`
			Stops stops `yaml:"stops"`
		}

		s := &stop{}
		s.Back = loop{s}

		dd := yamltest.FirstDocument(t, "name: x\n")

		err := dd.DecodeInto(t.Context(), &withLoop{Loop: s.Back, Stops: stops{s}})
		require.EqualError(t, err, stringtest.JoinLF(
			"1:1: $.loop: loop",
			"1:1: $.stops: stops ran",
		))
		require.ErrorIs(t, err, errLoop)
	})

	t.Run("the parent of a value in a cycle runs whichever field the walk enters first", func(t *testing.T) {
		t.Parallel()

		// The link leads back to the head, so the walk of the link stops
		// there before the port of the head fails. The parent that holds
		// the link runs either way, and the port reports once, under the
		// path the walk reaches it by first.
		type headFirst struct {
			Head   *cycleHead  `yaml:"head"`
			Parent cycleParent `yaml:"parent"`
		}

		type parentFirst struct {
			Parent cycleParent `yaml:"parent"`
			Head   *cycleHead  `yaml:"head"`
		}

		tcs := map[string]struct {
			port        port
			parentFirst bool
			err         string
		}{
			"the head walks first": {
				port: -1,
				err: stringtest.JoinLF(
					"1:1: $.head.port: port out of range",
					"1:1: $.parent: parent ran",
				),
			},
			"the parent walks first": {
				port:        -1,
				parentFirst: true,
				err: stringtest.JoinLF(
					"1:1: $.parent.link.back.port: port out of range",
					"1:1: $.parent: parent ran",
				),
			},
			"a cycle that passes": {
				port: 80,
				err:  "1:1: $.parent: parent ran",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				head := &cycleHead{Port: tc.port}
				head.Link = &cycleLink{Back: head}
				parent := cycleParent{Link: head.Link}

				var v any = &headFirst{Head: head, Parent: parent}

				if tc.parentFirst {
					v = &parentFirst{Parent: parent, Head: head}
				}

				dd := yamltest.FirstDocument(t, "{}\n")

				require.EqualError(t, dd.DecodeInto(t.Context(), v), tc.err)
			})
		}
	})

	t.Run("map entries report by position", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.LinesLF(
			"d: {price: -1}",
			"b: {price: -1}",
			"c: {price: -1}",
			"a: {price: -1}",
		))

		// The message and the tree both list the errors by position,
		// whatever order the walk reports them in, so every decode reads
		// the same.
		want := []string{
			"1:12: $.d.price: negative price",
			"2:12: $.b.price: negative price",
			"3:12: $.c.price: negative price",
			"4:12: $.a.price: negative price",
		}

		for range 20 {
			_, err := dd.Decode[map[string]item](t.Context())
			require.EqualError(t, err, stringtest.JoinLF(want...))
			assert.Equal(t, want, errorTexts(yamltest.ProblemsOf(err)))
		}
	})

	t.Run("keys of one text order by the types they hold", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(
			t,
			stringtest.LinesLF("1: {n: -1}", `"1": {n: -2}`),
			niceyaml.WithAllowDuplicateKeys(true),
		)

		// The string key sorts before the uint64 key.
		want := stringtest.JoinLF(
			"$.1.n: negative -2",
			"$.1.n: negative -1",
		)

		for range 20 {
			_, err := dd.Decode[map[any]signed](t.Context())
			require.EqualError(t, err, want)
		}
	})

	t.Run("keys of one text report no position", func(t *testing.T) {
		t.Parallel()

		// The path of either key resolves to the entry the mapping spells,
		// so no error takes the line of that entry.
		type merged struct {
			M    map[any]signed `yaml:"m"`
			Base map[string]any `yaml:"base"`
		}

		tcs := map[string]struct {
			input string
			opts  []niceyaml.SourceOption
			want  []string
		}{
			"merged int beside a string that passes": {
				input: stringtest.LinesLF(
					"base: &b",
					"  1: {n: -1}",
					"m:",
					"  <<: *b",
					`  "1": {n: 5}`,
				),
				want: []string{"$.m.1.n: negative -1"},
			},
			"merged int beside a string": {
				input: stringtest.LinesLF(
					"base: &b",
					"  1: {n: -1}",
					"m:",
					"  <<: *b",
					`  "1": {n: -2}`,
				),
				want: []string{"$.m.1.n: negative -2", "$.m.1.n: negative -1"},
			},
			"merged null beside a string": {
				input: stringtest.LinesLF(
					"base: &b",
					"  null: {n: -1}",
					"m:",
					"  <<: *b",
					`  "null": {n: -2}`,
				),
				want: []string{"$.m.null.n: negative -1", "$.m.null.n: negative -2"},
			},
			"merged bool beside a string": {
				input: stringtest.LinesLF(
					"base: &b",
					"  true: {n: -1}",
					"m:",
					"  <<: *b",
					`  "true": {n: -2}`,
				),
				want: []string{"$.m.true.n: negative -1", "$.m.true.n: negative -2"},
			},
			"duplicate keys": {
				input: stringtest.LinesLF(
					"m:",
					"  1: {n: -1}",
					`  "1": {n: -2}`,
				),
				opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
				want: []string{"$.m.1.n: negative -2", "$.m.1.n: negative -1"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, tc.opts...)

				_, err := dd.Decode[merged](t.Context())
				require.Error(t, err)

				assert.Equal(t, tc.want, ambiguousTexts(t, err))
			})
		}
	})

	t.Run("a map key reports the text the document spells it with", func(t *testing.T) {
		t.Parallel()

		type named struct {
			M map[string]item    `yaml:"m"`
			F map[float64]item   `yaml:"f"`
			I map[int]item       `yaml:"i"`
			B map[bytesKey]item  `yaml:"bytes"`
			T map[time.Time]item `yaml:"t"`
		}

		type merged struct {
			M map[float64]item `yaml:"m"`
		}

		tcs := map[string]struct {
			input string
			want  string
			// A reference document for the source. It can hold a key twice
			// beside it.
			references string
			// A decode into each target reports want.
			targets []any
			// Whether the source allows a key twice without references.
			duplicates bool
		}{
			"float with a trailing zero": {
				input:   "1.50: {price: -1}\n",
				targets: []any{new(map[float64]item)},
				want:    "1:15: $.'1.50'.price: negative price",
			},
			"hexadecimal int": {
				input:   "0x10: {price: -1}\n",
				targets: []any{new(map[float64]item)},
				want:    "1:15: $.0x10.price: negative price",
			},
			// An integer key under a !!int tag decodes into an integer
			// type as the integer alone does.
			"int-tagged hexadecimal int": {
				input:   "!!int 0x10: {price: -1}\n",
				targets: []any{new(map[int]item), new(map[uint64]item)},
				want:    "1:21: $.0x10.price: negative price",
			},
			"anchored int-tagged hexadecimal int": {
				input:   "&a !!int 0x10: {price: -1}\n",
				targets: []any{new(map[int]item), new(map[uint64]item)},
				want:    "1:24: $.0x10.price: negative price",
			},
			"int tag on an anchored hexadecimal int": {
				input:   "!!int &a 0x10: {price: -1}\n",
				targets: []any{new(map[int]item), new(map[uint64]item)},
				want:    "1:24: $.0x10.price: negative price",
			},
			"int-tagged hexadecimal int after another key": {
				input:   stringtest.LinesLF("1: {price: 1}", "!!int 0x10: {price: -1}"),
				targets: []any{new(map[int]item), new(map[uint64]item)},
				want:    "2:21: $.0x10.price: negative price",
			},
			// A key type that reads YAML bytes or a node takes the !!int
			// tag with the integer, as it does in the decode.
			"unmarshaled int-tagged hexadecimal int": {
				input:   "!!int 0x10: {price: -1}\n",
				targets: []any{new(map[bytesKey]item), new(map[nodeKey]item)},
				want:    "1:21: $.0x10.price: negative price",
			},
			// A key whose type is a pointer to a type that decodes itself
			// reports the node under its "?", as a *string key does.
			"unmarshaled explicit key behind a pointer": {
				input:   "? x\n: {price: -1}\n",
				targets: []any{new(map[*bytesKey]item), new(map[*nodeKey]item), new(map[*string]item)},
				want:    "2:11: $.x.price: negative price",
			},
			"unmarshaled int tag with spaces after it": {
				input:   "!!int   0x10: {price: -1}\n",
				targets: []any{new(map[bytesKey]item), new(map[nodeKey]item)},
				want:    "1:23: $.0x10.price: negative price",
			},
			// A key type that reads YAML bytes or a node reads a key as it
			// reads a value. It reads past the `?` and each anchor and
			// through each alias, but it takes a tag with the key.
			"unmarshaled anchored key": {
				input:   "&a x: {price: -1}\n",
				targets: []any{new(map[bytesKey]item), new(map[nodeKey]item)},
				want:    "1:15: $.x.price: negative price",
			},
			"unmarshaled anchored null": {
				input:   "&a ~: {price: -1}\n",
				targets: []any{new(map[bytesKey]item), new(map[nodeKey]item)},
				want:    "1:15: $.'~'.price: negative price",
			},
			"unmarshaled explicit key": {
				input:   stringtest.LinesLF("? x", ": {price: -1}"),
				targets: []any{new(map[bytesKey]item), new(map[nodeKey]item)},
				want:    "2:11: $.x.price: negative price",
			},
			"unmarshaled tag on an anchored key": {
				input:   "!t &a x: {price: -1}\n",
				targets: []any{new(map[bytesKey]item), new(map[nodeKey]item)},
				want:    "1:18: $.x.price: negative price",
			},
			"unmarshaled block scalar explicit key": {
				input:   stringtest.LinesLF("? |", "  x", ": {price: -1}"),
				targets: []any{new(map[string]item), new(map[bytesKey]item), new(map[textKey]item)},
				want:    `3:11: $.'x\n'.price: negative price`,
			},
			"node alias": {
				input: stringtest.LinesLF(
					"base: &k x",
					"m:",
					"  *k : {price: -1}",
				),
				targets: []any{new(struct {
					M map[nodeKey]item `yaml:"m"`
				})},
				want: "3:16: $.m.x.price: negative price",
			},
			"tagged node alias": {
				input: stringtest.LinesLF(
					"base: &k x",
					"m:",
					"  !t *k : {price: -1}",
				),
				targets: []any{new(struct {
					M map[nodeKey]item `yaml:"m"`
				})},
				want: "3:19: $.m.x.price: negative price",
			},
			// A key type that decodes itself reads an alias of an anchor
			// in a reference document as the content of that anchor.
			"unmarshaled alias of a reference anchor": {
				input:      stringtest.LinesLF("m:", "  *k : {price: -1}"),
				references: "base: &k x\n",
				targets: []any{
					new(struct {
						M map[bytesKey]item `yaml:"m"`
					}),
					new(struct {
						M map[nodeKey]item `yaml:"m"`
					}),
				},
				want: "2:16: $.m.x.price: negative price",
			},
			"unmarshaled alias of a tagged reference anchor": {
				input:      stringtest.LinesLF("m:", "  *k : {price: -1}"),
				references: "base: &k !t x\n",
				targets: []any{
					new(struct {
						M map[bytesKey]item `yaml:"m"`
					}),
					new(struct {
						M map[nodeKey]item `yaml:"m"`
					}),
				},
				want: "2:16: $.m.x.price: negative price",
			},
			// An alias key reports the content of its anchor, and a block
			// scalar key reports its content rather than its indicator.
			"alias": {
				input: stringtest.LinesLF(
					"base: &k n",
					"m:",
					"  *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:16: $.m.n.price: negative price",
			},
			"alias to a hexadecimal int": {
				input: stringtest.LinesLF(
					"base: &k 0x10",
					"f:",
					"  *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:16: $.f.0x10.price: negative price",
			},
			"alias to an int-tagged hexadecimal int": {
				input: stringtest.LinesLF(
					"base: &k !!int 0x10",
					"i:",
					"  *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:16: $.i.0x10.price: negative price",
			},
			"bytes alias to an int-tagged hexadecimal int": {
				input: stringtest.LinesLF(
					"base: &k !!int 0x10",
					"bytes:",
					"  *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:16: $.bytes.0x10.price: negative price",
			},
			"alias to a float with a trailing zero": {
				input: stringtest.LinesLF(
					"base: &k 1.50",
					"f:",
					"  *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:16: $.f.'1.50'.price: negative price",
			},
			"string alias to a hexadecimal int": {
				input: stringtest.LinesLF(
					"base: &k 0x10",
					"m:",
					"  *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:16: $.m.0x10.price: negative price",
			},
			"tagged alias": {
				input: stringtest.LinesLF(
					"base: &k 0x10",
					"m:",
					"  !!int *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:22: $.m.0x10.price: negative price",
			},
			"alias to a tagged alias": {
				input: stringtest.LinesLF(
					"base: &k 0x10",
					"b: &j !!int *k",
					"m:",
					"  *j : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "4:16: $.m.0x10.price: negative price",
			},
			"key of a mapping behind an alias": {
				input:   stringtest.LinesLF("base: &b {0x10: {price: -1}}", "f: *b"),
				targets: []any{new(named)},
				want:    "1:25: $.f.0x10.price: negative price",
			},
			"key of a mapping behind a tagged alias": {
				input:   stringtest.LinesLF("base: &b {0x10: {price: -1}}", "f: !t *b"),
				targets: []any{new(named)},
				want:    "1:25: $.f.0x10.price: negative price",
			},
			"block scalar": {
				input: stringtest.LinesLF(
					"m:",
					"  ? |-",
					"    n",
					"  : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "4:13: $.m.n.price: negative price",
			},
			"time with an offset of whole hours": {
				input: stringtest.LinesLF(
					"t:",
					"  2024-01-01T00:00:00+05:00: {price: -1}",
				),
				targets: []any{new(named)},
				want:    "2:38: $.t.'2024-01-01T00:00:00+05:00'.price: negative price",
			},
			"time with an offset of part of an hour": {
				input: stringtest.LinesLF(
					"t:",
					"  2024-01-01T00:00:00+05:30: {price: -1}",
				),
				targets: []any{new(named)},
				want:    "2:38: $.t.'2024-01-01T00:00:00+05:30'.price: negative price",
			},
			// Where a key of the mapping and a merged key decode to the
			// same value, the key of the mapping holds the value the
			// decode keeps. The error then reports the text of that key.
			"merge after a key of the mapping": {
				input: stringtest.LinesLF(
					"b: &b {0x10: {price: 1}}",
					"m: {16: {price: -1}, <<: *b}",
				),
				targets: []any{new(merged)},
				want:    "2:17: $.m.16.price: negative price",
			},
			"key of the mapping after a merge": {
				input: stringtest.LinesLF(
					"b: &b {0x10: {price: 1}}",
					"m: {<<: *b, 16: {price: -1}}",
				),
				targets: []any{new(merged)},
				want:    "2:25: $.m.16.price: negative price",
			},
			"merge after a key of the mapping with the same spelling": {
				input: stringtest.LinesLF(
					"b: &b {16: {price: 1}}",
					"m: {16: {price: -1}, <<: *b}",
				),
				targets: []any{new(merged)},
				want:    "2:17: $.m.16.price: negative price",
			},
			"key of the mapping with the same spelling after a merge": {
				input: stringtest.LinesLF(
					"b: &b {16: {price: 1}}",
					"m: {<<: *b, 16: {price: -1}}",
				),
				targets: []any{new(merged)},
				want:    "2:25: $.m.16.price: negative price",
			},
			"merge source repeated after a source that merges it": {
				input: stringtest.LinesLF(
					"a: &a {16: {price: 1}}",
					"b: &b {<<: *a, 0x10: {price: -1}}",
					"m: {<<: [*b, *a]}",
				),
				targets: []any{new(merged)},
				want:    "2:30: $.m.0x10.price: negative price",
			},
			"key of the mapping before the merge": {
				input:      "m: {0x10: {price: -1}, <<: *r}\n",
				targets:    []any{new(merged)},
				references: "r: &r {16: {price: 1}}\n",
				want:       "1:19: $.m.0x10.price: negative price",
			},
			// The merge of an anchor of WithReferences sets the key, so
			// the error binds at the alias of the merge.
			"key that only the merge sets": {
				input:      "m: {<<: *r}\n",
				targets:    []any{new(merged)},
				references: "r: &r {16: {price: -1}}\n",
				want:       "1:9: $.m.16.price: negative price",
			},
			"key of the mapping after the merge": {
				input:      "m: {<<: *r, 0x10: {price: -1}}\n",
				targets:    []any{new(merged)},
				references: "r: &r {16: {price: 1}}\n",
				want:       "1:27: $.m.0x10.price: negative price",
			},
			"merge inside a source": {
				input:      stringtest.LinesLF("s: &s {<<: *r}", "m: {<<: *s}"),
				targets:    []any{new(merged)},
				references: "r: &r {16: {price: -1}}\n",
				want:       "1:12: $.m.16.price: negative price",
			},
			"resolvable merge after the merge": {
				input:      stringtest.LinesLF("b: &b {0x10: {price: 1}}", "m: {<<: *r, <<: *b}"),
				targets:    []any{new(merged)},
				references: "r: &r {16: {price: -1}}\n",
				want:       "2:9: $.m.16.price: negative price",
			},
			// The decode reads a null key into an integer or a struct as
			// its start. The key reports its text and not its zero value.
			"null into an integer or a struct key": {
				input: "~: {price: -1}\n",
				targets: []any{
					new(map[int]item),
					new(map[uint64]item),
					new(map[int8]item),
					new(map[struct{ A int }]item),
				},
				want: "1:12: $.'~'.price: negative price",
			},
			"alias of a null into an integer key": {
				input: stringtest.LinesLF(
					"base: &k ~",
					"i:",
					"  *k : {price: -1}",
				),
				targets: []any{new(named)},
				want:    "3:16: $.i.'~'.price: negative price",
			},
			"null after a zero into an integer key": {
				input:      stringtest.LinesLF("0: {price: 1}", "~: {price: -1}"),
				targets:    []any{new(map[int]item)},
				duplicates: true,
				want:       "2:12: $.'~'.price: negative price",
			},
			// A key of the go-yaml type of the null, or of its tag, gets a
			// copy of the node. A pointer to the type gets the node.
			"null into a key of its node type": {
				input: "&a ~: {price: -1}\n",
				targets: []any{
					new(map[ast.NullNode]item),
					new(map[*ast.NullNode]item),
					new(map[*ast.AnchorNode]item),
				},
				want: "1:15: $.'~'.price: negative price",
			},
			"tagged null into a key of its node type": {
				input: "!!null ~: {price: -1}\n",
				targets: []any{
					new(map[ast.TagNode]item),
					new(map[*ast.TagNode]item),
					new(map[*ast.NullNode]item),
				},
				want: "1:19: $.'~'.price: negative price",
			},
			"tagged null under an anchor into a key of its node type": {
				input: "&a !!null ~: {price: -1}\n",
				targets: []any{
					new(map[*ast.NullNode]item),
					new(map[*ast.TagNode]item),
					new(map[*ast.AnchorNode]item),
				},
				want: "1:22: $.'~'.price: negative price",
			},
			"anchored scalar into a key of the anchor type": {
				input:   "&a 5: {price: -1}\n",
				targets: []any{new(map[ast.AnchorNode]item), new(map[*ast.AnchorNode]item)},
				want:    "1:15: $.5.price: negative price",
			},
			"alias of a null into a key of its node type": {
				input: stringtest.LinesLF(
					"base: &k ~",
					"m:",
					"  *k : {price: -1}",
				),
				targets: []any{new(struct {
					Base any                   `yaml:"base"`
					M    map[ast.NullNode]item `yaml:"m"`
				}), new(struct {
					Base any                    `yaml:"base"`
					M    map[*ast.NullNode]item `yaml:"m"`
				}), new(struct {
					Base any               `yaml:"base"`
					M    map[ast.Node]item `yaml:"m"`
				})},
				want: "3:16: $.m.'~'.price: negative price",
			},
			"explicit null key into a key of its node type": {
				input:   "? ~\n: {price: -1}\n",
				targets: []any{new(map[ast.NullNode]item), new(map[*ast.NullNode]item)},
				want:    "2:11: $.'~'.price: negative price",
			},
			// An alias that takes the whole mapping from a reference
			// document gives each key the text that a merge gives it.
			"int key of a mapping in a reference document": {
				input:      "m: *z\n",
				references: "k: &z {0x10: {price: -1}}\n",
				targets:    []any{new(merged)},
				want:       "1:4: $.m.0x10.price: negative price",
			},
			"tagged alias of a mapping in a reference document": {
				input:      "m: !t *z\n",
				references: "k: &z {0x10: {price: -1}}\n",
				targets:    []any{new(merged)},
				want:       "1:7: $.m.0x10.price: negative price",
			},
			"alias of an alias of a mapping in a reference document": {
				input:      stringtest.LinesLF("base: &y !t *z", "m: *y"),
				references: stringtest.LinesLF("i: &i {0x10: {price: -1}}", "k: &z !t *i"),
				targets:    []any{new(merged)},
				want:       "1:13: $.m.0x10.price: negative price",
			},
			"alias of a mapping in a reference document at the root": {
				input:      "*z\n",
				references: "k: &z {0x10: {price: -1}}\n",
				targets:    []any{new(map[int]item)},
				want:       "1:1: $.0x10.price: negative price",
			},
			"alias key of a mapping in a reference document": {
				input:      "m: *z\n",
				references: stringtest.LinesLF("q: &q 0x10", "k: &z {*q : {price: -1}}"),
				targets:    []any{new(merged)},
				want:       "1:4: $.m.0x10.price: negative price",
			},
			"merged key of a mapping in a reference document": {
				input:      "m: *z\n",
				references: stringtest.LinesLF("b: &b {0x10: {price: -1}}", "k: &z {<<: *b}"),
				targets:    []any{new(merged)},
				want:       "1:4: $.m.0x10.price: negative price",
			},
			"anchored key of a node type in a reference document": {
				input:      "m: *z\n",
				references: "k: &z {&a 5: {price: -1}}\n",
				targets: []any{new(struct {
					M map[ast.AnchorNode]item `yaml:"m"`
				}), new(struct {
					M map[*ast.AnchorNode]item `yaml:"m"`
				}), new(struct {
					M map[ast.Node]item `yaml:"m"`
				})},
				want: "1:4: $.m.5.price: negative price",
			},
			"tagged null key of a node type in a reference document": {
				input:      "m: *z\n",
				references: "k: &z {!!null ~: {price: -1}}\n",
				targets: []any{new(struct {
					M map[*ast.TagNode]item `yaml:"m"`
				}), new(struct {
					M map[*ast.NullNode]item `yaml:"m"`
				})},
				want: "1:4: $.m.'~'.price: negative price",
			},
			// The keys of a map below that mapping take their text the
			// same way, under an alias and under a merge.
			"key of a nested map in a reference document": {
				input:      "m: *z\n",
				references: "k: &z {b: {0x10 : {price: -1}}}\n",
				targets: []any{new(struct {
					M map[string]map[int]item `yaml:"m"`
				}), new(struct {
					M struct {
						B map[int]item `yaml:"b"`
					} `yaml:"m"`
				})},
				want: "1:4: $.m.b.0x10.price: negative price",
			},
			"keys of two nested maps beside a collection key": {
				input:      "m: *z\n",
				references: "k: &z {a: {0x10 : {price: 1}}, b: {0x10 : {price: -1}}, [1]: x}\n",
				targets: []any{new(struct {
					M struct {
						A map[int]item `yaml:"a"`
						B map[int]item `yaml:"b"`
					} `yaml:"m"`
				})},
				want: "1:4: $.m.b.0x10.price: negative price",
			},
			"key of a nested map that a merge brings in": {
				input:      "m: {<<: *z}\n",
				references: "k: &z {b: {0x10 : {price: -1}}}\n",
				targets: []any{new(struct {
					M map[string]map[int]item `yaml:"m"`
				})},
				want: "1:9: $.m.b.0x10.price: negative price",
			},
			"key of a node type in a nested map in a reference document": {
				input:      "m: *z\n",
				references: "k: &z {b: {&a 5 : {price: -1}}}\n",
				targets: []any{new(struct {
					M map[string]map[*ast.AnchorNode]item `yaml:"m"`
				})},
				want: "1:4: $.m.b.5.price: negative price",
			},
			"key of a node type in a nested map that a merge brings in": {
				input:      "m: {<<: *z}\n",
				references: "k: &z {b: {&a 5 : {price: -1}}}\n",
				targets: []any{new(struct {
					M map[string]map[*ast.AnchorNode]item `yaml:"m"`
				})},
				want: "1:9: $.m.b.5.price: negative price",
			},
			"key of a map in a sequence in a reference document": {
				input:      "m: *z\n",
				references: "k: &z [{}, {&a 5 : {price: -1}}]\n",
				targets: []any{new(struct {
					M []map[*ast.AnchorNode]item `yaml:"m"`
				}), new(struct {
					M [2]map[*ast.AnchorNode]item `yaml:"m"`
				})},
				want: "1:4: $.m[1].5.price: negative price",
			},
			"key of a map below aliases and tags in a reference document": {
				input: "m: *z\n",
				references: stringtest.LinesLF(
					"i: &i {0x10 : {price: -1}}",
					"s: &s !t [*i]",
					"k: &z {0x1 : &w !t {b: *s}}",
				),
				targets: []any{new(struct {
					M map[int]map[string][]map[int]item `yaml:"m"`
				})},
				want: "1:4: $.m.0x1.b[0].0x10.price: negative price",
			},
			"key of a nested map that a merge in a reference document brings in": {
				input: "m: *z\n",
				references: stringtest.LinesLF(
					"x: &x {b: {0x10 : {price: -1}}}",
					"y: &y {b: {16: {price: 1}}}",
					"k: &z {<<: [*x, *y]}",
				),
				targets: []any{new(struct {
					M map[string]map[int]item `yaml:"m"`
				})},
				want: "1:4: $.m.b.0x10.price: negative price",
			},
			"key of a nested map that hides the one of a merge": {
				input: "m: *z\n",
				references: stringtest.LinesLF(
					"x: &x {b: {16: {price: 1}}}",
					"k: &z {b: {0x10 : {price: -1}}, <<: *x}",
				),
				targets: []any{new(struct {
					M map[string]map[int]item `yaml:"m"`
				})},
				want: "1:4: $.m.b.0x10.price: negative price",
			},
			// An inline alias struct reads its map from the anchor, also
			// where a path through the mapping of its parent selects
			// another map.
			"key of a map of an inline alias struct in a reference document": {
				input:      "m: {<<: *z}\n",
				references: "k: &z {b: {0x10 : {price: -1}}}\n",
				targets: []any{new(struct {
					M struct {
						Read struct {
							B map[int]item `yaml:"b"`
						} `yaml:",inline,alias"`
					} `yaml:"m"`
				})},
				want: "1:9: $.m.b.0x10.price: negative price",
			},
			"key of a map that the parent of two inline alias structs hides": {
				input: "m: {<<: *z, b: {16: {price: 1}}}\n",
				references: stringtest.LinesLF(
					"y: &y {b: {0x10 : {price: -1}}}",
					"k: &z {b: {020: {price: 1}}, <<: *y}",
				),
				targets: []any{new(struct {
					M struct {
						B    map[int]item `yaml:"b"`
						Read struct {
							B    map[int]item `yaml:"b"`
							Read struct {
								B map[int]item `yaml:"b"`
							} `yaml:",inline,alias"`
						} `yaml:",inline,alias"`
					} `yaml:"m"`
				})},
				want: "1:9: $.m.<<.<<.b.0x10.price: negative price",
			},
			"key of a map of an inline alias struct below a reference alias": {
				input: "m: *z\n",
				references: stringtest.LinesLF(
					"x: &x {b: {0x10 : {price: -1}}}",
					"k: &z {n: {<<: *x, b: {020 : {price: 1}}}}",
				),
				targets: []any{new(struct {
					M struct {
						N struct {
							Read struct {
								B map[int]item `yaml:"b"`
							} `yaml:",inline,alias"`
						} `yaml:"n"`
					} `yaml:"m"`
				}), new(struct {
					M struct {
						N struct {
							B    map[int]item `yaml:"b"`
							Read struct {
								B map[int]item `yaml:"b"`
							} `yaml:",inline,alias"`
						} `yaml:"n"`
					} `yaml:"m"`
				})},
				want: "1:4: $.m.n.b.0x10.price: negative price",
			},
			"key of a map of nested inline alias structs in a reference sequence": {
				input: "m: *z\n",
				references: stringtest.LinesLF(
					"w: &w {b: {0x10 : {price: -1}}}",
					"x: &x {<<: *w, b: {0o20 : {price: 1}}}",
					"k: &z {n: [{<<: *x, b: {020 : {price: 1}}}]}",
				),
				targets: []any{new(struct {
					M struct {
						N []struct {
							Read struct {
								Read struct {
									B map[int]item `yaml:"b"`
								} `yaml:",inline,alias"`
							} `yaml:",inline,alias"`
						} `yaml:"n"`
					} `yaml:"m"`
				})},
				want: "1:4: $.m.n[0].b.0x10.price: negative price",
			},
			// The document holds a sequence for the map, so no key of the
			// document spells a key of the map.
			"map that decodes itself from a sequence": {
				input: "m: [{0x10: {price: -1}}]\n",
				targets: []any{new(struct {
					M firstByID `yaml:"m"`
				})},
				want: "1:1: $.m.16.price: negative price",
			},
			// A key type that decodes itself reads the null through its
			// unmarshaler, as it does in the decode.
			"null into a key type that reads itself": {
				input:   "~: {price: -1}\n",
				targets: []any{new(map[bytesKey]item), new(map[nodeKey]item)},
				want:    "1:12: $.'~'.price: negative price",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var opts []niceyaml.SourceOption

				if tc.references != "" {
					opts = []niceyaml.SourceOption{
						niceyaml.WithAllowDuplicateKeys(true),
						yamltest.References(tc.references),
					}
				}

				if tc.duplicates {
					opts = append(opts, niceyaml.WithAllowDuplicateKeys(true))
				}

				dd := yamltest.FirstDocument(t, tc.input, opts...)

				for _, target := range tc.targets {
					require.EqualError(t, dd.DecodeInto(t.Context(), target), tc.want)
				}
			})
		}

		// A key a merge brings in reports the text of the mapping it comes
		// from.
		dd := yamltest.FirstDocument(t, stringtest.LinesLF(
			"base: &b {0x10: {price: -1}}",
			"m: {<<: *b}",
		))

		_, err := dd.Decode[map[string]map[float64]item](t.Context())

		assert.Equal(t, []string{
			"1:25: $.base.0x10.price: negative price",
			"1:25: $.m.0x10.price: negative price",
		}, errorTexts(yamltest.ProblemsOf(err)))

		// Keys an alias to a list of sources or a second merge key brings
		// in report the text of their own mappings too.
		mergeTcs := map[string]struct {
			input string
			opts  []niceyaml.SourceOption
		}{
			"alias to a sequence": {
				input: stringtest.LinesLF(
					"a: &a {0x10: {price: -1}}",
					"b: &b {0x20: {price: -1}}",
					"l: &l [*a, *b]",
					"m: {<<: *l}",
				),
			},
			"repeated merge keys": {
				input: stringtest.LinesLF(
					"a: &a {0x10: {price: -1}}",
					"b: &b {0x20: {price: -1}}",
					"m: {<<: *a, <<: *b}",
				),
				opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			},
		}

		for name, tc := range mergeTcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, tc.opts...)

				_, err := dd.Decode[merged](t.Context())

				assert.Equal(t, []string{
					"1:22: $.m.0x10.price: negative price",
					"2:22: $.m.0x20.price: negative price",
				}, errorTexts(yamltest.ProblemsOf(err)))
			})
		}
	})

	t.Run("a pointer map key reports the text the document spells it with", func(t *testing.T) {
		t.Parallel()

		type pointers struct {
			S map[*string]signed  `yaml:"s"`
			I map[*int]signed     `yaml:"i"`
			F map[*float64]signed `yaml:"f"`
		}

		tcs := map[string]struct {
			input string
			opts  []niceyaml.SourceOption
			want  []string
		}{
			"strings by position": {
				input: stringtest.LinesLF(
					"s:",
					"  b: {n: -2}",
					"  a: {n: -1}",
				),
				want: []string{
					"2:10: $.s.b.n: negative -2",
					"3:10: $.s.a.n: negative -1",
				},
			},
			"hexadecimal int": {
				input: stringtest.LinesLF(
					"i:",
					"  0x10: {n: -1}",
				),
				want: []string{"2:13: $.i.0x10.n: negative -1"},
			},
			"NaN": {
				input: stringtest.LinesLF(
					"f:",
					"  .nan: {n: -1}",
				),
				want: []string{"2:13: $.f.'.nan'.n: negative -1"},
			},
			"null beside a string": {
				input: stringtest.LinesLF(
					"s:",
					"  ~: {n: -1}",
					"  b: {n: -2}",
				),
				want: []string{
					"2:10: $.s.'~'.n: negative -1",
					"3:10: $.s.b.n: negative -2",
				},
			},
			"anchored null": {
				input: stringtest.LinesLF(
					"s:",
					"  &k ~: {n: -1}",
				),
				want: []string{"2:13: $.s.'~'.n: negative -1"},
			},
			"tagged null": {
				input: stringtest.LinesLF(
					"s:",
					"  !!null ~: {n: -1}",
				),
				want: []string{"2:17: $.s.'~'.n: negative -1"},
			},
			"anchored, tagged null": {
				input: stringtest.LinesLF(
					"s:",
					"  &k !!null ~: {n: -1}",
				),
				want: []string{"2:20: $.s.'~'.n: negative -1"},
			},
			"explicit null": {
				input: stringtest.LinesLF(
					"i:",
					"  ? ~",
					"  : {n: -1}",
				),
				want: []string{"3:9: $.i.'~'.n: negative -1"},
			},
			// The first key of the walk reads the anchor that the document
			// sets before the mapping.
			"alias of a null": {
				input: stringtest.LinesLF(
					"k: &k ~",
					"s:",
					"  *k : {n: -1}",
				),
				want: []string{"3:12: $.s.'~'.n: negative -1"},
			},
			// The key reads its anchor from a reference document, which
			// the Resolver of the walk does not hold.
			"alias of a null in a reference document": {
				input: stringtest.LinesLF(
					"s:",
					"  *k : {n: -1}",
				),
				opts: []niceyaml.SourceOption{yamltest.References("k: &k ~\n")},
				want: []string{"2:12: $.s.'~'.n: negative -1"},
			},
			"alias of a hexadecimal int in a reference document": {
				input: stringtest.LinesLF(
					"i:",
					"  *k : {n: -1}",
				),
				opts: []niceyaml.SourceOption{yamltest.References("k: &k 0x10\n")},
				want: []string{"2:12: $.i.0x10.n: negative -1"},
			},
			"tagged alias of a null in a reference document": {
				input: stringtest.LinesLF(
					"s:",
					"  !!str *k : {n: -1}",
				),
				opts: []niceyaml.SourceOption{yamltest.References("k: &k ~\n")},
				want: []string{"2:18: $.s.'~'.n: negative -1"},
			},
			// A decode reads both keys as "16", so the source allows
			// duplicate keys.
			"keys of one value": {
				input: stringtest.LinesLF(
					"i:",
					"  0x10: {n: -1}",
					"  16: {n: -2}",
				),
				opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
				want: []string{
					"$.i.16.n: negative -1",
					"$.i.16.n: negative -2",
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, tc.opts...)

				_, err := dd.Decode[pointers](t.Context())
				require.Error(t, err)

				assert.Equal(t, tc.want, validationTexts(err))
			})
		}
	})

	t.Run("a map key validates at the key", func(t *testing.T) {
		t.Parallel()

		type byPort struct {
			M map[port]string `yaml:"m"`
		}

		type portsByPort struct {
			M map[port]port `yaml:"m"`
		}

		tcs := map[string]struct {
			target any
			input  string
			want   []string
		}{
			"top-level map": {
				input:  "70000: x\n",
				target: new(map[port]string),
				want:   []string{"1:1: $.70000~: port out of range"},
			},
			"map in a field": {
				input: stringtest.LinesLF(
					"m:",
					"  70000: x",
				),
				target: new(byPort),
				want:   []string{"2:3: $.m.70000~: port out of range"},
			},
			"key and value both fail": {
				input: stringtest.LinesLF(
					"m:",
					"  70001: 70002",
					"  70000: 1",
				),
				target: new(portsByPort),
				want: []string{
					"2:3: $.m.70001~: port out of range",
					"2:10: $.m.70001: port out of range",
					"3:3: $.m.70000~: port out of range",
				},
			},
			"valid key": {
				input:  "80: x\n",
				target: new(map[port]string),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				err := dd.DecodeInto(t.Context(), tc.target)
				if tc.want == nil {
					require.NoError(t, err)

					return
				}

				assert.Equal(t, tc.want, validationTexts(yamltest.RequireSourceError(t, err)))
			})
		}
	})

	t.Run("an entry under a NaN key validates", func(t *testing.T) {
		t.Parallel()

		// NaN does not equal any value, itself included. So a lookup by
		// the key never finds its entry.
		tcs := map[string]struct {
			input string
			opts  []niceyaml.SourceOption
			// A decode into a new value of each target type reports want.
			targets []func() any
			want    []string
		}{
			"one NaN key": {
				input: stringtest.LinesLF(".nan: {price: -1}", "1.5: {price: -1}"),
				targets: []func() any{
					func() any { return &map[float64]item{} },
					func() any { return &map[any]item{} },
				},
				want: []string{
					"1:15: $.'.nan'.price: negative price",
					"2:14: $.'1.5'.price: negative price",
				},
			},
			// A map holds every NaN key the document spells, and no name
			// tells them apart, so no error takes the line of one key. A
			// decode reads both keys as "NaN", so the source allows
			// duplicate keys.
			"several NaN keys report no position": {
				input: stringtest.LinesLF(".nan: {n: -2}", ".NaN: {n: -1}"),
				opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
				targets: []func() any{
					func() any { return &map[float64]signed{} },
					func() any { return &map[any]signed{} },
				},
				want: []string{
					"$.NaN.n: negative -1",
					"$.NaN.n: negative -2",
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, tc.opts...)

				// The map iterates in a new order on each decode, and the
				// decode returns the errors in one order.
				for _, target := range tc.targets {
					for range 20 {
						v := target()
						err := dd.DecodeInto(t.Context(), v)
						assert.Equal(t, tc.want, errorTexts(yamltest.ProblemsOf(err)), "%T", v)
					}
				}
			})
		}
	})

	t.Run("several NaN keys report no position beside a key spelled NaN", func(t *testing.T) {
		t.Parallel()

		// Every NaN key takes the path segment NaN, which the first key
		// spells, so that path resolves to the first entry alone. A decode
		// reads both keys as "NaN", so the source allows duplicate keys.
		dd := yamltest.FirstDocument(t, stringtest.LinesLF("NaN: {n: -1}", ".nan: {n: -2}"),
			niceyaml.WithAllowDuplicateKeys(true),
		)

		_, err := dd.Decode[map[float64]signed](t.Context())
		require.Error(t, err)

		assert.Equal(t, []string{
			"$.NaN.n: negative -1",
			"$.NaN.n: negative -2",
		}, ambiguousTexts(t, err))
	})

	t.Run("several NaN keys order a value that refers to itself", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "{}\n")

		cyc := map[string]any{}
		cyc["self"] = cyc

		// The document leaves the map as the caller filled it.
		target := struct {
			M map[float64]any `yaml:"m"`
		}{M: map[float64]any{
			math.NaN(): cyc,
			math.NaN(): signed{N: -1},
		}}

		err := dd.DecodeInto(t.Context(), &target)
		require.EqualError(t, err, "$.m.NaN.n: negative -1")
	})

	t.Run("a pointer key that stays a pointer reports its type", func(t *testing.T) {
		t.Parallel()

		// Each call returns a pointer to a new slice that holds itself,
		// which no formatting finishes.
		cycle := func() *[]any {
			s := []any{nil}
			s[0] = s

			return &s
		}

		type pointers struct {
			M map[*[]any]signed `yaml:"m"`
		}

		type pointersToPointers struct {
			M map[**[]any]signed `yaml:"m"`
		}

		type interfaces struct {
			M map[any]signed `yaml:"m"`
		}

		type point struct{ X, Y int }

		// The document leaves each map as the caller filled it.
		tcs := map[string]struct {
			target func() any
			want   string
		}{
			"slice": {
				target: func() any {
					return &pointers{M: map[*[]any]signed{{1, 2}: {N: -1}}}
				},
				want: "1:1: $.m.'(*[]interface {})'.n: negative -1",
			},
			"slices of one type": {
				target: func() any {
					return &pointers{M: map[*[]any]signed{{2}: {N: -2}, {1}: {N: -1}}}
				},
				want: stringtest.JoinLF(
					"$.m.'(*[]interface {})'.n: negative -1",
					"$.m.'(*[]interface {})'.n: negative -2",
				),
			},
			"slice that holds itself": {
				target: func() any {
					return &pointers{M: map[*[]any]signed{cycle(): {N: -1}}}
				},
				want: "1:1: $.m.'(*[]interface {})'.n: negative -1",
			},
			"pointer to a slice that holds itself": {
				target: func() any {
					p := cycle()

					return &pointersToPointers{M: map[**[]any]signed{&p: {N: -1}}}
				},
				want: "1:1: $.m.'(*[]interface {})'.n: negative -1",
			},
			"slice that holds itself behind an interface": {
				target: func() any {
					return &interfaces{M: map[any]signed{cycle(): {N: -1}}}
				},
				want: "1:1: $.m.'(*[]interface {})'.n: negative -1",
			},
			"struct behind an interface": {
				target: func() any {
					return &interfaces{M: map[any]signed{&point{X: 1, Y: 2}: {N: -1}}}
				},
				want: "1:1: $.m.'(*niceyaml_test.point)'.n: negative -1",
			},
			"int behind an interface": {
				target: func() any {
					n := 1

					return &interfaces{M: map[any]signed{&n: {N: -1}}}
				},
				want: "1:1: $.m.'(*int)'.n: negative -1",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, "{}\n")

				err := dd.DecodeInto(t.Context(), tc.target())
				require.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("a node key at a collection reports its type", func(t *testing.T) {
		t.Parallel()

		// No path selects a collection key, so the type stands for it. The
		// text does not hold an address from inside the node.
		tcs := map[string]struct {
			target any
			input  string
			want   string
		}{
			"pointer to a tag at a sequence": {
				input:  "? !!seq [5]\n: {price: -1}\n",
				target: new(map[*ast.TagNode]item),
				want:   "1:10: $.'(*ast.TagNode)'.price: negative price",
			},
			"tag at a sequence": {
				input:  "? !!seq [5]\n: {price: -1}\n",
				target: new(map[ast.TagNode]item),
				want:   "1:10: $.'(ast.TagNode)'.price: negative price",
			},
			"tag at a sequence in an interface": {
				input:  "? !!seq [5]\n: {price: -1}\n",
				target: new(map[ast.Node]item),
				want:   "1:10: $.'(*ast.TagNode)'.price: negative price",
			},
			"pointer to a tag at a mapping": {
				input:  "? !!map {a: 5}\n: {price: -1}\n",
				target: new(map[*ast.TagNode]item),
				want:   "1:10: $.'(*ast.TagNode)'.price: negative price",
			},
			"pointer to a tag above an anchor": {
				input:  "? !!seq &a [5]\n: {price: -1}\n",
				target: new(map[*ast.TagNode]item),
				want:   "1:13: $.'(*ast.TagNode)'.price: negative price",
			},
			"pointer to a tag below an anchor": {
				input:  "? &a !!seq [5]\n: {price: -1}\n",
				target: new(map[*ast.TagNode]item),
				want:   "1:13: $.'(*ast.TagNode)'.price: negative price",
			},
			"pointer to an anchor at a sequence": {
				input:  "? &a [5]\n: {price: -1}\n",
				target: new(map[*ast.AnchorNode]item),
				want:   "1:7: $.'(*ast.AnchorNode)'.price: negative price",
			},
			"anchor at a sequence": {
				input:  "? &a [5]\n: {price: -1}\n",
				target: new(map[ast.AnchorNode]item),
				want:   "1:7: $.'(ast.AnchorNode)'.price: negative price",
			},
			"pointer to a sequence": {
				input:  "? &a [5]\n: {price: -1}\n",
				target: new(map[*ast.SequenceNode]item),
				want:   "1:7: $.'(*ast.SequenceNode)'.price: negative price",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := yamltest.FirstDocument(t, tc.input).DecodeInto(t.Context(), tc.target)
				require.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("time keys of one instant and zone report no position", func(t *testing.T) {
		t.Parallel()

		// Each key decodes to its own location, so the map holds both, and
		// no name tells them apart.
		dd := yamltest.FirstDocument(t, stringtest.Input(`
			2024-01-01T00:00:00+05:30: {price: -1}
			2024-01-01T00:00:00.0+05:30: {price: -2}
		`))

		_, err := dd.Decode[map[time.Time]item](t.Context())

		assert.Equal(t, []string{
			"$.'2024-01-01 00:00:00 +0530 +0530'.price: negative price",
			"$.'2024-01-01 00:00:00 +0530 +0530'.price: negative price",
		}, errorTexts(yamltest.ProblemsOf(err)))
	})

	t.Run("a key below a wide map reports the text the document spells it with", func(t *testing.T) {
		t.Parallel()

		// The walk reads the keys of every map below the wide one from the
		// document, and each of those maps sits among 2000 siblings.
		input := yamltest.GenerateLines(2000, "k%d: {1: {price: 1}}") + "last: {0x10: {price: -1}}\n"
		dd := yamltest.FirstDocument(t, input)

		_, err := dd.Decode[map[string]map[float64]item](t.Context())
		require.EqualError(t, err, "2001:22: $.last.0x10.price: negative price")
	})

	t.Run("a nested map reports its keys as the document spells them", func(t *testing.T) {
		t.Parallel()

		// The walk resolves the node of each value from the node of the
		// value above it. So these maps resolve from a parent node rather
		// than from the root, whether a map, a struct, or a list holds
		// them.
		type link struct {
			Next  map[string]link  `yaml:"next"`
			Items map[float64]item `yaml:"items"`
		}

		type chain struct {
			Next  *chain           `yaml:"next"`
			Items map[float64]item `yaml:"items"`
			Ports map[port]string  `yaml:"ports"`
			List  []chain          `yaml:"list"`
		}

		const depth = 1000

		deep := strings.Repeat("{next: {a: ", depth) + "{items: {0x10: {price: -1}}}" + strings.Repeat("}}", depth)
		deepChain := strings.Repeat("{next: ", depth) + "{items: {0x10: {price: -1}}}" + strings.Repeat("}", depth)

		tcs := map[string]struct {
			target any
			input  string
			at     paths.Path
			want   []string
		}{
			"deep chain": {
				input:  deep,
				target: new(link),
				want: []string{fmt.Sprintf(
					"1:%d: $%s.items.0x10.price: negative price",
					strings.Index(deep, "-1")+1, strings.Repeat(".next.a", depth),
				)},
			},
			"deep struct chain": {
				input:  deepChain,
				target: new(chain),
				want: []string{fmt.Sprintf(
					"1:%d: $%s.items.0x10.price: negative price",
					strings.Index(deepChain, "-1")+1, strings.Repeat(".next", depth),
				)},
			},
			"maps at every link of a chain": {
				input: stringtest.LinesLF(
					"items: {0x10: {price: -1}}",
					"next:",
					"  items: {0x10: {price: -2}}",
					"  next:",
					"    items: {0x10: {price: -3}}",
				),
				target: new(chain),
				want: []string{
					"1:23: $.items.0x10.price: negative price",
					"3:25: $.next.items.0x10.price: negative price",
					"5:27: $.next.next.items.0x10.price: negative price",
				},
			},
			"key below list elements": {
				input: stringtest.LinesLF(
					"list:",
					"  - {}",
					"  - list:",
					"      - ports: {70000: x}",
				),
				target: new(chain),
				want:   []string{"4:17: $.list[1].list[0].ports.70000~: port out of range"},
			},
			"key below two maps": {
				input: stringtest.LinesLF(
					"a:",
					"  b:",
					"    70000: x",
				),
				target: new(map[string]map[string]map[port]string),
				want:   []string{"3:5: $.a.b.70000~: port out of range"},
			},
			"merge below a map": {
				input: stringtest.LinesLF(
					"defs: {base: &b {0x10: {price: -1}}}",
					"m: {n: {<<: *b}}",
				),
				target: new(map[string]map[string]map[float64]item),
				want: []string{
					"1:32: $.defs.base.0x10.price: negative price",
					"1:32: $.m.n.0x10.price: negative price",
				},
			},
			"maps below a node at a path": {
				input: stringtest.LinesLF(
					"spec:",
					"  a:",
					"    0x10: {price: -1}",
				),
				at:     paths.Current().Child("spec"),
				target: new(map[string]map[float64]item),
				want:   []string{"3:19: $.spec.a.0x10.price: negative price"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.AtOrSelf(
					t,
					yamltest.FirstDocument(t, tc.input, niceyaml.WithDepthLimit(niceyaml.NoLimit)),
					tc.at,
				)

				err := dd.DecodeInto(t.Context(), tc.target)

				assert.Equal(t, tc.want, validationTexts(yamltest.RequireSourceError(t, err)))
			})
		}
	})

	t.Run("the walk decodes each key once", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, yamltest.GenerateLines(50, "k%d: {1: {price: 1}}"))

		keys := 0
		count := countStrings(&keys)

		_, err := dd.Decode[map[string]map[float64]item](t.Context(), count, niceyaml.WithSelfValidation(false))
		require.NoError(t, err)
		require.Equal(t, 50, keys)

		keys = 0

		_, err = dd.Decode[map[string]map[float64]item](t.Context(), count)
		require.NoError(t, err)

		// The decode reads each key of the outer map, and the walk reads
		// each one again to spell it.
		assert.Equal(t, 100, keys)
	})

	t.Run("the walk decodes the keys of an aliased mapping once", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input      string
			references string
		}{
			"anchor in the document": {
				input: "- &z {a: {price: 1}, b: {price: 1}}\n- *z\n- !t *z\n",
			},
			"anchor in a reference document": {
				input:      "- *z\n- *z\n- !t *z\n",
				references: "k: &z {a: {price: 1}, b: {price: 1}}\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input, yamltest.References(tc.references))

				keys := 0
				count := countStrings(&keys)

				_, err := dd.Decode[[]map[string]item](t.Context(), count, niceyaml.WithSelfValidation(false))
				require.NoError(t, err)

				want := keys + 2
				keys = 0

				_, err = dd.Decode[[]map[string]item](t.Context(), count)
				require.NoError(t, err)

				// The walk reads the two keys of the mapping again to spell
				// them, however many aliases name the mapping.
				assert.Equal(t, want, keys)
			})
		}
	})

	t.Run("a key decodes with the context of the decode", func(t *testing.T) {
		t.Parallel()

		type spaced struct {
			M map[spacedKey]item `yaml:"m"`
		}

		ctx := context.WithValue(t.Context(), spaceCtxKey{}, "prod")

		tcs := map[string]struct {
			input string
			want  map[spacedKey]item
			err   string
		}{
			"passes": {
				input: stringtest.LinesLF(
					"m:",
					"  web: {price: 1}",
				),
				want: map[spacedKey]item{"prod/web": {Price: 1}},
			},
			"fails": {
				input: stringtest.LinesLF(
					"m:",
					"  web: {price: 1}",
					"  db: {price: -1}",
				),
				err: "3:15: $.m.db.price: negative price",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				got, err := dd.Decode[spaced](ctx)
				if tc.err != "" {
					require.EqualError(t, err, tc.err)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.want, got.M)
			})
		}
	})

	t.Run("a key whose second decode panics reports the entry", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, "db: {price: -1}\n")

		ctx := context.WithValue(t.Context(), onceCtxKey{}, new(atomic.Int32))

		_, err := dd.Decode[map[onceKey]item](ctx)
		require.EqualError(t, err, "1:13: $.db.price: negative price")
	})

	t.Run("a map whose values hold no validator reads no keys", func(t *testing.T) {
		t.Parallel()

		// No entry below the map can fail, so no error needs the key of an
		// entry.
		tcs := map[string]struct {
			target func() any
			input  string
		}{
			// The map validates itself, and its type does not hold a
			// validator below it.
			"map that validates itself": {
				input:  "a: x\nb: y\n",
				target: func() any { return new(labels) },
			},
			// Each map validates itself, and the values go-yaml decodes
			// into its interface values do not hold a validator.
			"list of maps that validate themselves": {
				input:  "- {a: 1}\n- {b: {c: 1}}\n",
				target: func() any { return new([]anyLabels) },
			},
			// The type of the values can hold a validator, but the values
			// go-yaml decodes into an interface do not hold one.
			"map of any": {
				input:  "a: {b: 1}\nc: [{d: 1}]\n",
				target: func() any { return new(map[string]any) },
			},
			"any": {
				input:  "- {a: 1}\n- {b: {c: 1}}\n",
				target: func() any { return new(any) },
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				decoded := 0
				count := countStrings(&decoded)

				require.NoError(t, dd.DecodeInto(t.Context(), tc.target(), count, niceyaml.WithSelfValidation(false)))

				want := decoded
				decoded = 0

				require.NoError(t, dd.DecodeInto(t.Context(), tc.target(), count))

				// The decode reads each key, and the walk reads none
				// again.
				assert.Equal(t, want, decoded)
			})
		}
	})

	t.Run("an unlocated error points at the value that owns it", func(t *testing.T) {
		t.Parallel()

		// The decode root is a value like any other, so its Validate
		// reports at its own node as a field does.
		type withPort struct {
			Port port `yaml:"port"`
		}

		dd := yamltest.FirstDocument(t, "port: 70000\n")

		_, err := dd.Decode[withPort](t.Context())
		require.EqualError(t, err, "1:7: $.port: port out of range")

		scoped := yamltest.At(t, dd, paths.Current().Child("port"))

		_, err = scoped.Decode[port](t.Context())
		require.EqualError(t, err, "1:7: $.port: port out of range")
	})

	t.Run("a value validates whatever its type holds", func(t *testing.T) {
		t.Parallel()

		type withRules struct {
			A rules `yaml:"a"`
			B rules `yaml:"b"`
		}

		type withFlags struct {
			A *flag `yaml:"a"`
			B *flag `yaml:"b"`
		}

		type withEmpty struct {
			A rules `yaml:"a"`
			B rules `yaml:"b"`
			M names `yaml:"m"`
			N names `yaml:"n"`
		}

		type withPort struct {
			Ports []port `yaml:"ports"`
		}

		type withLevels struct {
			Levels []level `yaml:"levels"`
		}

		type withFixed struct {
			Fixed [2]level `yaml:"fixed"`
		}

		type withData struct {
			Data []byte `yaml:"data"`
		}

		type withLabels struct {
			Labels labels `yaml:"labels"`
		}

		type withExtra struct {
			Name  string         `yaml:"name"`
			Extra map[string]any `yaml:"extra"`
		}

		type withAnyKeys struct {
			Name  string      `yaml:"name"`
			Extra map[any]any `yaml:"extra"`
		}

		loop := map[string]any{"v": signed{N: -1}}
		loop["self"] = map[string]any{"back": loop}

		tcs := map[string]struct {
			target any
			input  string
			err    string
		}{
			// Every empty slice, every pointer to a zero-size value, and
			// every nil slice or map of one type can share one address. A
			// shared address must not make them one value.
			"empty slices each validate": {
				target: new(withRules),
				input:  stringtest.LinesLF("a: []", "b: []"),
				err: stringtest.JoinLF(
					"1:1: $.a: no rules",
					"2:1: $.b: no rules",
				),
			},
			"pointers to zero-size values each validate": {
				target: new(withFlags),
				input:  stringtest.LinesLF("a: {}", "b: {}"),
				err: stringtest.JoinLF(
					"1:1: $.a: flag set",
					"2:1: $.b: flag set",
				),
			},
			// A field the document leaves out binds at the mapping that
			// lacks it, and the message lists the errors by position.
			"nil slices and maps each validate": {
				target: new(withEmpty),
				input:  stringtest.LinesLF("a: null", "m: null"),
				err: stringtest.JoinLF(
					"1:1: $.b: no rules",
					"1:1: $.n: no names",
					"1:4: $.a: no rules",
					"2:4: $.m: no names",
				),
			},
			"nil slice at the root": {
				target: new(rules),
				input:  "null\n",
				err:    "1:1: $: no rules",
			},
			"slice of a leaf type": {
				target: &withPort{},
				input:  "ports: [80, 70000]\n",
				err:    "1:13: $.ports[1]: port out of range",
			},
			"slice of a byte-sized leaf type": {
				target: &withLevels{},
				input:  "levels: [1, 9]\n",
				err:    "1:13: $.levels[1]: level above 5",
			},
			"array of a byte-sized leaf type": {
				target: &withFixed{},
				input:  "fixed: [1, 9]\n",
				err:    "1:12: $.fixed[1]: level above 5",
			},
			// The bytes of a plain []byte hold nothing to validate.
			"plain bytes": {
				target: &withData{},
				input:  "data: [1, 9]\n",
			},
			"map of strings": {
				target: &labels{},
				input:  stringtest.LinesLF("a: x", `b: ""`),
				err:    "2:4: $.b: empty label",
			},
			"map of strings behind a field": {
				target: &withLabels{},
				input:  `labels: {a: x, b: ""}` + "\n",
				err:    "1:19: $.labels.b: empty label",
			},
			"map of strings in a map of any the caller filled": {
				target: &withExtra{Extra: map[string]any{"l": labels{"b": ""}}},
				input:  "name: x\n",
				err:    "1:1: $.extra.l.b: empty label",
			},
			"validator deep in a map of any the caller filled": {
				target: &withExtra{Extra: map[string]any{
					"list": []any{map[string]any{"a": 1}, map[string]any{"s": signed{N: -1}}},
					"z":    map[string]any{"b": map[string]any{"c": 2}},
				}},
				input: "name: x\n",
				err:   "1:1: $.extra.list[1].s.n: negative -1",
			},
			"validator key in a map of any the caller filled": {
				target: &withAnyKeys{Extra: map[any]any{"a": 1, port(70000): 2}},
				input:  "name: x\n",
				err:    "1:1: $.extra.70000~: port out of range",
			},
			"validator beside a map of any that holds itself": {
				target: &withExtra{Extra: loop},
				input:  "name: x\n",
				err:    "1:1: $.extra.v.n: negative -1",
			},
			"type that holds itself": {
				target: &tree{},
				input: stringtest.LinesLF(
					"kids:",
					"  - port: 70000",
					"port: 1",
				),
				err: "2:11: $.kids[0].port: port out of range",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := yamltest.FirstDocument(t, tc.input).DecodeInto(t.Context(), tc.target)
				requireValidation(t, err, tc.err)
			})
		}
	})

	t.Run("a join of nil pointers fails at every depth", func(t *testing.T) {
		t.Parallel()

		// The join holds two nil pointers, which is not a nil error, so
		// the value fails at the root and under a field alike.
		dd := yamltest.FirstDocument(t, "open: x\n")

		_, err := dd.Decode[nothingJoined](t.Context())
		require.Error(t, err)

		dd = yamltest.FirstDocument(t, stringtest.LinesLF(
			"hours:",
			"  open: x",
		))

		_, err = dd.Decode[withNothingJoined](t.Context())
		require.Error(t, err)

		assert.Equal(t, "$.hours", yamltest.PathOf(t, yamltest.RequireError(t, err)).String())
	})

	t.Run("the values below a value that decodes itself validate", func(t *testing.T) {
		t.Parallel()

		type withSelfDecoding struct {
			Bytes selfDecodingBytes `yaml:"bytes"`
			Text  selfDecodingText  `yaml:"text"`
		}

		dd := yamltest.FirstDocument(t, stringtest.LinesLF("bytes: anything", "text: anything"))

		var got withSelfDecoding

		// Each unmarshaler fills its hours with a close before its open.
		// The document does not hold a node at the path of that close, so
		// each error binds at the value that decodes itself. That value
		// validates too, after the values below it.
		err := dd.DecodeInto(t.Context(), &got)
		require.EqualError(t, err, stringtest.JoinLF(
			"1:8: $.bytes.inner.close: closes before it opens",
			"2:7: $.text.inner.close: closes before it opens",
		))
		assert.True(t, got.Bytes.validated)
		assert.True(t, got.Text.validated)
		assert.Equal(t, hours{Open: "17:00", Close: "09:00"}, got.Bytes.Inner)
		assert.Equal(t, hours{Open: "17:00", Close: "09:00"}, got.Text.Inner)

		type withOwnFailure struct {
			Bytes failingSelfDecoding `yaml:"bytes"`
		}

		_, err = dd.Decode[withOwnFailure](t.Context())
		require.EqualError(t, err, "1:8: $.bytes: rejected")
	})

	t.Run("the values below a value an option gives an unmarshaler validate", func(t *testing.T) {
		t.Parallel()

		type withOptionDecoded struct {
			Custom optionDecodedHours `yaml:"custom"`
			JSON   jsonDecodedHours   `yaml:"json"`
		}

		// The function fills its hours with a close before its open, as
		// the UnmarshalJSON method does. The document does not hold a node
		// at the path of that close, so each error binds at the value the
		// option gives an unmarshaler.
		opts := niceyaml.DecodeOptions(
			niceyaml.OverrideTypeRules(
				niceyaml.CustomUnmarshaler(func(_ context.Context, o *optionDecodedHours, _ func(any) error) error {
					o.Inner = hours{Open: "17:00", Close: "09:00"}

					return nil
				}),
			),
			niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true)),
		)

		want := stringtest.JoinLF(
			"1:9: $.custom.inner.close: closes before it opens",
			"2:7: $.json.inner.close: closes before it opens",
		)

		dd := yamltest.FirstDocument(t, stringtest.LinesLF("custom: anything", "json: anything"))

		_, err := dd.Decode[withOptionDecoded](t.Context(), opts)
		require.EqualError(t, err, want)

		var got withOptionDecoded

		require.NoError(t, dd.DecodeInto(t.Context(), &got, opts, niceyaml.WithSelfValidation(false)))
		assert.Equal(t, hours{Open: "17:00", Close: "09:00"}, got.Custom.Inner)
		assert.Equal(t, hours{Open: "17:00", Close: "09:00"}, got.JSON.Inner)

		// SelfValidate binds each error at the same value under the same
		// options. Without them, it reads each type as one that decodes
		// field by field. So each error binds at the nearest value the
		// document holds, which is that same value.
		require.EqualError(t, dd.SelfValidate(t.Context(), &got, opts), want)
		require.EqualError(t, dd.SelfValidate(t.Context(), &got), want)
	})

	t.Run("a struct that gets UnmarshalJSON from an embedded field validates the field", func(t *testing.T) {
		t.Parallel()

		// The method of the embedded field decodes the document into that
		// field. So the field validates at the path of the struct, as a
		// field that gives its struct an UnmarshalYAML method does. The
		// hours the method fills thus report under the struct, with no
		// name of the field in their path.
		type embedsJSON struct {
			jsonDecodedHours

			Name string `yaml:"name"`
		}

		dd := yamltest.FirstDocument(t, "shop: anything\n")

		_, err := dd.Decode[map[string]*embedsJSON](
			t.Context(),
			niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(true)),
		)
		require.EqualError(t, err, "1:7: $.shop.inner.close: closes before it opens")
	})

	t.Run("an ast.Node value validates itself alone", func(t *testing.T) {
		t.Parallel()

		type withSpec struct {
			Hours *seenHours `yaml:"hours"`
			Spec  ast.Node   `yaml:"spec"`
		}

		// Go-yaml sets an ast.Node to the node itself, whose tokens link
		// to every other token of the file. So the walk stops at the node
		// rather than read the keys after it.
		opened := `hours: {open: "09:00", close: "17:00"}` + "\n"
		dd := yamltest.FirstDocument(t, opened+stringtest.LinesLF(
			"spec:",
			"  a: 1",
		)+yamltest.GenerateLines(200, "k%d: v"))

		got, err := dd.Decode[withSpec](t.Context())
		require.NoError(t, err)
		require.NotNil(t, got.Hours)
		assert.True(t, got.Hours.seen)
		assert.IsType(t, &ast.MappingNode{}, got.Spec)

		// The walk does not reach any value below a node, such as a
		// validator a tree built by hand holds.
		dd = yamltest.FirstDocument(t, opened)

		built := withSpec{Spec: &ast.MappingNode{
			Values: []*ast.MappingValueNode{{Value: walkedNode{}}},
		}}

		require.NoError(t, dd.DecodeInto(t.Context(), &built))
	})

	t.Run("a struct embedding an ast.Node validates its fields", func(t *testing.T) {
		t.Parallel()

		// Each struct gets the methods of an ast.Node from its embedded
		// field. But go-yaml decodes it field by field, so the walk
		// reaches the fields.
		type embedsNode struct {
			ast.Node `yaml:"-"`

			Hours hours `yaml:"hours"`
		}

		type embedsStringNode struct {
			*ast.StringNode `yaml:"-"`

			Hours hours `yaml:"hours"`
		}

		type parent struct {
			Node       embedsNode       `yaml:"node"`
			StringNode embedsStringNode `yaml:"string"`
		}

		tcs := map[string]struct {
			input string
			err   string
		}{
			"embedded ast.Node": {
				input: `node: {hours: {open: "17:00", close: "09:00"}}` + "\n",
				err:   "1:38: $.node.hours.close: closes before it opens",
			},
			"embedded *ast.StringNode": {
				input: `string: {hours: {open: "17:00", close: "09:00"}}` + "\n",
				err:   "1:40: $.string.hours.close: closes before it opens",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := yamltest.FirstDocument(t, tc.input).Decode[parent](t.Context())
				require.EqualError(t, err, tc.err)
			})
		}
	})
}

func TestDocument_Decode_SelfValidatorInlineAlias(t *testing.T) {
	t.Parallel()

	type base struct {
		X positive `yaml:"x"`
	}

	type service struct {
		Base base `yaml:",inline,alias"`
	}

	type deep struct {
		Base struct {
			X base `yaml:"x"`
		} `yaml:",inline,alias"`
	}

	type twice struct {
		Service service `yaml:",inline,alias"`
	}

	type names struct {
		Values map[string]positive `yaml:",inline,alias"`
	}

	type numbers struct {
		Values map[int]positive `yaml:",inline,alias"`
	}

	type plain struct {
		X int `yaml:"x"`
	}

	type plainService struct {
		Base plain `yaml:",inline,alias"`
	}

	type plainNames struct {
		Values map[string]int `yaml:",inline,alias"`
	}

	type plainNumbers struct {
		Values map[int]int `yaml:",inline,alias"`
	}

	type selfDecoded struct {
		X selfBase `yaml:"x"`
	}

	type selfDecodedService struct {
		Base selfDecoded `yaml:",inline,alias"`
	}

	type selfService struct {
		Base selfBase `yaml:",inline,alias"`
	}

	type anchorBelowService struct {
		Base anchorBelowSelf `yaml:",inline,alias"`
	}

	// The checks locate x from the struct that the anchor sets and from the
	// struct that holds it.
	problems := func() error {
		return errors.Join(
			niceyaml.NewError("path", niceyaml.AtPath(paths.Current().Child("x"))),
			niceyaml.NewError("data", niceyaml.AtData("x")),
			niceyaml.NewError("undeclared", niceyaml.AtData("z")),
			niceyaml.NewError("whole"),
		)
	}
	inner := niceyaml.WithValueCheck(func(context.Context, *plain) error { return problems() })
	outer := niceyaml.WithValueCheck(func(context.Context, *plainService) error {
		return niceyaml.NewError("data", niceyaml.AtData("x"))
	})

	// The wildcard path does not bind, so the error binds at the value that
	// decodes itself.
	wildcard := niceyaml.WithValueCheck(func(ctx context.Context, v *selfDecoded) error {
		return niceyaml.SelfValidateValue(ctx, *v, niceyaml.WithValueCheck(func(context.Context, *selfBase) error {
			return niceyaml.NewError("fallback", niceyaml.AtPath(paths.Current().Child("q").IndexAll()))
		}))
	})

	tcs := map[string]struct {
		target any
		input  string
		err    string
		opts   []niceyaml.DecodeOption
		// Whether the document can repeat a key.
		dupKeys bool
	}{
		"value of the anchor beside a key of the mapping": {
			target: new(service),
			input:  stringtest.LinesLF("b: &b {x: -1}", "a: {<<: *b, x: 3}"),
			err:    "1:11: $.b.x: must be positive",
		},
		"value of the anchor without a key beside it": {
			target: new(service),
			input:  stringtest.LinesLF("b: &b {x: -1}", "a: {<<: *b}"),
			err:    "1:11: $.a.x: must be positive",
		},
		"valid value of the anchor beside an invalid key": {
			target: new(service),
			input:  stringtest.LinesLF("b: &b {x: 1}", "a: {<<: *b, x: -3}"),
		},
		"value below a value of the anchor": {
			target: new(deep),
			input: stringtest.LinesLF(
				"b: &b",
				"  x:",
				"    x: -1",
				"a:",
				"  <<: *b",
				"  x: {x: 3}",
			),
			err: "3:8: $.b.x.x: must be positive",
		},
		"value that the anchor leaves empty": {
			target: new(service),
			input:  stringtest.LinesLF("b: &b", "  x:", "a:", "  <<: *b", "  x: 3"),
			err:    "2:5: $.b.x: must be positive",
		},
		"explicit key that the anchor leaves without a value": {
			target: new(service),
			input:  stringtest.LinesLF("b: &b", "  ? x", "a: {<<: *b, x: 2}"),
			err:    "2:6: $.b.x: must be positive",
		},
		"merged value of the anchor that starts with an explicit key": {
			target: new(deep),
			input: stringtest.LinesLF(
				"b: &b",
				"  <<:",
				"    x:",
				"      ? x",
				"      : -1",
				"a:",
				"  <<: *b",
				"  x: {x: 3}",
			),
			err: "5:9: $.b.x.x: must be positive",
		},
		// The path of both entries selects the first one, so the document
		// does not say what the second one read.
		"anchors of entries that share a path": {
			target: new(map[any]struct {
				Base base `yaml:",inline,alias"`
				X    int  `yaml:"x"`
			}),
			input: stringtest.LinesLF(
				"b: &b {y: 1}",
				"c: &c {x: 7}",
				"a:",
				"  1: {<<: *b, x: 3}",
				`  "1": {<<: *c, x: 4}`,
			),
			dupKeys: true,
		},
		"key that the anchor lacks": {
			target: new(service),
			input:  stringtest.LinesLF("b: &b {y: 1}", "a: {<<: *b, x: 3}"),
			err:    "2:9: $.a.<<.x: must be positive",
		},
		"alias in the anchor and the mapping": {
			target: new(service),
			input:  stringtest.LinesLF("v: &v -1", "b: &b {x: *v}", "a: {<<: *b, x: *v}"),
			err:    "2:11: $.b.x: must be positive",
		},
		"value that the anchor merges": {
			target: new(service),
			input:  stringtest.LinesLF("c: &c {x: -1}", "b: &b {<<: *c}", "a: {<<: *b, x: 3}"),
			err:    "1:11: $.c.x: must be positive",
		},
		"value that the anchor merges in place": {
			target: new(service),
			input:  stringtest.LinesLF("b: &b {<<: {x: -1}}", "a: {<<: *b, x: 3}"),
			err:    "1:16: $.b.x: must be positive",
		},
		"anchor on a merged mapping beside its key": {
			target: new(service),
			input:  stringtest.LinesLF("b: {<<: &b {x: -1}, x: 4}", "a: {<<: *b, x: 3}"),
			err:    "1:16: $.b.<<.x: must be positive",
		},
		// No path spells the key that holds the anchor.
		"anchor on a key": {
			target: new(service),
			input:  stringtest.LinesLF("? &b {x: -1}", ": v", "a: {<<: *b, x: 3}"),
			err:    "1:10: $.a.<<.x: must be positive",
		},
		"anchor inside an anchor": {
			target: new(twice),
			input:  stringtest.LinesLF("c: &c {x: -1}", "b: &b {<<: *c, x: 2}", "a: {<<: *b, x: 3}"),
			err:    "1:11: $.c.x: must be positive",
		},
		"key that an anchor inside an anchor lacks": {
			target: new(twice),
			input:  stringtest.LinesLF("c: &c {}", "b: &b {<<: *c, x: 2}", "a: {<<: *b, x: 3}"),
			err:    "2:12: $.a.<<.<<.x: must be positive",
		},
		"map entry of the anchor": {
			target: new(names),
			input:  stringtest.LinesLF("b: &b {x: -1}", "a: {<<: *b, x: 3}"),
			err:    "1:11: $.b.x: must be positive",
		},
		"map key that the anchor spells another way": {
			target: new(numbers),
			input:  stringtest.LinesLF("b: &b {0x10: -1}", "a: {<<: *b, 16: 3}"),
			err:    "1:14: $.a.0x10: must be positive",
		},
		"locations of the struct": {
			target: new(plainService),
			input:  stringtest.LinesLF("b: &b {x: 1, z: 1}", "a: {<<: *b, x: 3, z: 3}"),
			opts:   []niceyaml.DecodeOption{inner},
			err: stringtest.JoinLF(
				"1:11: $.b.x: path",
				"1:11: $.b.x: data",
				"1:17: $.b.z: undeclared",
				"2:1: $.a: whole",
			),
		},
		"locations of the struct that the anchor lacks": {
			target: new(plainService),
			input:  stringtest.LinesLF("b: &b {y: 1}", "a: {<<: *b, x: 3, z: 3}"),
			opts:   []niceyaml.DecodeOption{inner},
			err: stringtest.JoinLF(
				"2:1: $.a: whole",
				"2:9: $.a.<<.x: path",
				"2:9: $.a.<<.x: data",
				"2:9: $.a.<<.z: undeclared",
			),
		},
		"locations of the struct without a merge key": {
			target: new(plainService),
			input:  "a: {x: 3, z: 3}\n",
			opts:   []niceyaml.DecodeOption{inner},
			err: stringtest.JoinLF(
				"1:1: $.a: whole",
				"1:8: $.a.x: path",
				"1:8: $.a.x: data",
				"1:14: $.a.z: undeclared",
			),
		},
		"decoded name of the outer struct": {
			target: new(plainService),
			input:  stringtest.LinesLF("b: &b {x: 1}", "a: {<<: *b, x: 3}"),
			opts:   []niceyaml.DecodeOption{outer},
			err:    "1:11: $.b.x: data",
		},
		"decoded name of the outer struct that the anchor lacks": {
			target: new(plainService),
			input:  stringtest.LinesLF("b: &b {y: 1}", "a: {<<: *b, x: 3}"),
			opts:   []niceyaml.DecodeOption{outer},
			err:    "2:9: $.a.<<.x: data",
		},
		"decoded name of the struct that holds an inline map": {
			target: new(plainNames),
			input:  stringtest.LinesLF("b: &b {x: 1}", "a: {<<: *b, x: 3}"),
			opts: []niceyaml.DecodeOption{
				niceyaml.WithValueCheck(func(context.Context, *plainNames) error {
					return niceyaml.NewError("data", niceyaml.AtData("x"))
				}),
			},
			err: "1:11: $.b.x: data",
		},
		"decoded name of a map key that the anchor spells another way": {
			target: new(plainNumbers),
			input:  stringtest.LinesLF("b: &b {0x10: 1}", "a: {<<: *b, 16: 3}"),
			opts: []niceyaml.DecodeOption{
				niceyaml.WithValueCheck(func(context.Context, *plainNumbers) error {
					return niceyaml.NewError("data", niceyaml.AtData("16"))
				}),
			},
			err: "1:14: $.a.0x10: data",
		},
		"value of the anchor that decodes itself": {
			target: new(selfDecodedService),
			input:  stringtest.LinesLF("b: &b {x: {port: 1}}", "a: {<<: *b, x: {port: 3}}"),
			opts:   []niceyaml.DecodeOption{wildcard},
			err:    "1:8: $.b.x.q[*]: fallback",
		},
		"inline alias struct that decodes itself": {
			target: new(selfService),
			input:  stringtest.LinesLF("b: &b {port: 1}", "a: {<<: *b, port: 3}"),
			opts: []niceyaml.DecodeOption{
				niceyaml.WithValueCheck(func(context.Context, *selfBase) error {
					path := paths.Current().Child("port", "q").IndexAll()

					return niceyaml.NewError("fallback", niceyaml.AtPath(path))
				}),
			},
			err: "2:1: $.b.port.q[*]: fallback",
		},
		"anchor below a value that decodes itself": {
			target: new(anchorBelowSelf),
			input:  stringtest.LinesLF("b: &b {port: -1}", "a: {inner: {<<: *b, port: 3}}"),
			err:    "1:14: $.b.port: must be positive",
		},
		// The document does not say what a value that decodes itself from
		// text read from an anchor.
		"anchor below a value that decodes itself from text": {
			target: new(anchorBelowText),
			input:  stringtest.LinesLF("b: &b {port: 1}", "a: {inner: {<<: *b, port: 3}}"),
		},
		"anchor below a value of the anchor that decodes itself": {
			target: new(anchorBelowService),
			input: stringtest.LinesLF(
				"b: &b {port: -1}",
				"c: &c {inner: {<<: *b, port: 3}}",
				"a: {<<: *c, inner: 1}",
			),
			err: "1:14: $.b.port: must be positive",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithAllowDuplicateKeys(tc.dupKeys))

			err := yamltest.At(t, doc, paths.Doc().Child("a")).DecodeInto(t.Context(), tc.target, tc.opts...)
			requireValidation(t, err, tc.err)
		})
	}
}

func TestDocument_Decode_SelfValidatorAnchors(t *testing.T) {
	t.Parallel()

	type config struct {
		Spec struct {
			Hours anchoredOpen `yaml:"hours"`
		} `yaml:"spec"`
	}

	tcs := map[string]struct {
		open string
		// The text FormatError gives the error the value returns, and the
		// message of the error a decode returns.
		wantUnbound string
		want        string
	}{
		"relative path": {
			open:        "current",
			wantUnbound: "@.open: bad open",
			want:        "c.yaml:3:11: $.spec.hours.open: bad open",
		},
		"absolute path": {
			open:        "doc",
			wantUnbound: "$.name: bad open",
			want:        "c.yaml:4:7: $.name: bad open",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t,
				stringtest.LinesLF("spec:", "  hours:", "    open: "+tc.open, "name: x"),
				niceyaml.WithName("c.yaml"),
			)

			unbound := anchoredOpen{Open: tc.open}.Validate()
			assert.Equal(t, tc.wantUnbound, niceyaml.FormatError(unbound, niceyaml.WithContextLines(0)))

			_, err := doc.Decode[config](t.Context())
			require.EqualError(t, err, tc.want)

			// A decode of the hours alone reports the same place.
			hours := yamltest.At(t, doc, paths.Doc().Child("spec", "hours"))

			_, err = hours.Decode[anchoredOpen](t.Context())
			require.EqualError(t, err, tc.want)
		})
	}
}

// certsKey keys the [certs] that a [certCheck] reads from the context.
type certsKey struct{}

// certs is the table of known certificates that the context of a call
// carries. It counts the checks that read it, and the check whose number
// is cancelAt cancels the call.
type certs struct {
	cancel   context.CancelFunc
	known    map[string]bool
	calls    atomic.Int32
	cancelAt int32
}

// certCheck validates itself with the context of the call. Its Validate
// fails on every value, so a test sees when the walk calls Validate in
// place of ValidateContext.
type certCheck struct {
	CertFile string `yaml:"certFile"`
}

func (c certCheck) ValidateContext(ctx context.Context) error {
	table, ok := ctx.Value(certsKey{}).(*certs)
	if !ok {
		return errors.New("no certificates in the context")
	}

	if table.calls.Add(1) == table.cancelAt {
		table.cancel()

		return fmt.Errorf("look up certificate: %w", ctx.Err())
	}

	if !table.known[c.CertFile] {
		return yamltest.ErrorAt("unknown certificate", "certFile")
	}

	return nil
}

func (certCheck) Validate() error {
	return errors.New("the walk called Validate")
}

// certOnly is a [certCheck] that declares ValidateContext alone.
type certOnly struct {
	CertFile string `yaml:"certFile"`
}

func (c certOnly) ValidateContext(ctx context.Context) error {
	return certCheck(c).ValidateContext(ctx)
}

// Cert is a [certOnly] that a struct can embed, because the decoder sets
// only an exported embedded field.
type Cert struct {
	CertFile string `yaml:"certFile"`
}

func (c Cert) ValidateContext(ctx context.Context) error {
	return certCheck(c).ValidateContext(ctx)
}

// certEmbed gets ValidateContext from the field it embeds.
type certEmbed struct {
	Cert `yaml:",inline"`

	Name string `yaml:"name"`
}

// certNamed declares Validate and gets ValidateContext from the field it
// embeds.
type certNamed struct {
	Cert `yaml:",inline"`

	Name string `yaml:"name"`
}

func (c certNamed) Validate() error {
	if c.Name != "ok" {
		return yamltest.ErrorAt("bad name", "name")
	}

	return nil
}

func TestSelfValidatorContext(t *testing.T) {
	t.Parallel()

	input := stringtest.LinesLF(
		"- certFile: a.pem",
		"- certFile: b.pem",
		"- certFile: c.pem",
	)

	tcs := map[string]struct {
		run      func(t *testing.T, ctx context.Context) error
		known    []string
		cancelAt int32
		calls    int32
		is       error
		err      string
	}{
		"a decode runs ValidateContext with its context": {
			run: func(t *testing.T, ctx context.Context) error {
				t.Helper()

				_, err := yamltest.FirstDocument(t, input, niceyaml.WithName("tls.yaml")).Decode[[]certOnly](ctx)

				return err
			},
			known: []string{"a.pem", "c.pem"},
			calls: 3,
			err:   "tls.yaml:2:13: $[1].certFile: unknown certificate",
		},
		"a decode runs ValidateContext alone on a type that declares both": {
			run: func(t *testing.T, ctx context.Context) error {
				t.Helper()

				_, err := yamltest.FirstDocument(t, input, niceyaml.WithName("tls.yaml")).Decode[[]certCheck](ctx)

				return err
			},
			known: []string{"a.pem", "b.pem", "c.pem"},
			calls: 3,
		},
		"a decode runs a promoted ValidateContext once, on the field": {
			run: func(t *testing.T, ctx context.Context) error {
				t.Helper()

				_, err := yamltest.FirstDocument(t, input, niceyaml.WithName("tls.yaml")).Decode[[]certEmbed](ctx)

				return err
			},
			known: []string{"a.pem", "c.pem"},
			calls: 3,
			err:   "tls.yaml:2:13: $[1].certFile: unknown certificate",
		},
		"a decode runs Validate beside a promoted ValidateContext": {
			run: func(t *testing.T, ctx context.Context) error {
				t.Helper()

				named := stringtest.LinesLF(
					"- certFile: a.pem",
					"  name: bad",
					"- certFile: b.pem",
					"  name: ok",
				)

				_, err := yamltest.FirstDocument(t, named, niceyaml.WithName("tls.yaml")).Decode[[]certNamed](ctx)

				return err
			},
			known: []string{"a.pem"},
			calls: 2,
			err:   "tls.yaml:2:9: $[0].name: bad name\ntls.yaml:3:13: $[1].certFile: unknown certificate",
		},
		"Node.SelfValidate runs ValidateContext": {
			run: func(t *testing.T, ctx context.Context) error {
				t.Helper()

				doc := yamltest.FirstDocument(t, input, niceyaml.WithName("tls.yaml"))
				got := []certOnly{{CertFile: "a.pem"}, {CertFile: "b.pem"}, {CertFile: "d.pem"}}

				return doc.SelfValidate(ctx, &got)
			},
			known: []string{"a.pem", "b.pem", "c.pem"},
			calls: 3,
			err:   "tls.yaml:3:13: $[2].certFile: unknown certificate",
		},
		"SelfValidateValue runs ValidateContext": {
			run: func(_ *testing.T, ctx context.Context) error {
				return niceyaml.SelfValidateValue(ctx, []certOnly{{CertFile: "a.pem"}, {CertFile: "d.pem"}})
			},
			known: []string{"a.pem"},
			calls: 2,
			err:   "$[1].certFile: unknown certificate",
		},
		"a ValidateContext that ends the context of the call stops the walk": {
			run: func(t *testing.T, ctx context.Context) error {
				t.Helper()

				_, err := yamltest.FirstDocument(t, input, niceyaml.WithName("tls.yaml")).Decode[[]certOnly](ctx)

				return err
			},
			cancelAt: 2,
			calls:    2,
			is:       context.Canceled,
			err:      "tls.yaml: context canceled",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			table := &certs{cancel: cancel, known: map[string]bool{}, cancelAt: tc.cancelAt}
			for _, name := range tc.known {
				table.known[name] = true
			}

			err := tc.run(t, context.WithValue(ctx, certsKey{}, table))
			assert.Equal(t, tc.calls, table.calls.Load())

			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.err)

			if tc.is != nil {
				require.ErrorIs(t, err, tc.is)
			}
		})
	}
}

func TestNode_Decode_SelfValidatorEndedContext(t *testing.T) {
	t.Parallel()

	canceled := func(context.CancelFunc) error { return context.Canceled }
	unknown := func(context.CancelFunc) error { return niceyaml.NewError("unknown name") }
	passes := func(context.CancelFunc) error { return nil }

	// Each of the four elements runs the next step of the probe when it
	// validates. Only the context of the decode stops the walk. The decode
	// then returns the error of that context alone, with no location. The
	// error of any other context is a problem at the value whose Validate
	// returned it, and the document is not at fault for it. A join with
	// such an error loses the presumed fault of each branch, and a branch
	// that declares its own fault keeps it.
	tcs := map[string]struct {
		steps        []func(cancel context.CancelFunc) error
		cancelBefore bool
		calls        int32
		is           error
		err          string
		// Whether the document is at fault for each problem, in the order
		// of err. It is nil when the context of the decode ended.
		invalid []bool
	}{
		"a Validate returns the error of another context": {
			steps:   []func(context.CancelFunc) error{canceled},
			calls:   4,
			is:      context.Canceled,
			err:     "cfg.yaml:1:3: $[0]: context canceled",
			invalid: []bool{false},
		},
		"a Validate wraps the error of another context": {
			steps: []func(context.CancelFunc) error{
				func(context.CancelFunc) error {
					return fmt.Errorf("look up name: %w", context.DeadlineExceeded)
				},
			},
			calls:   4,
			is:      context.DeadlineExceeded,
			err:     "cfg.yaml:1:3: $[0]: look up name: context deadline exceeded",
			invalid: []bool{false},
		},
		"failures around the error of another context": {
			steps: []func(context.CancelFunc) error{unknown, canceled, unknown},
			calls: 4,
			is:    context.Canceled,
			err: stringtest.JoinLF(
				"cfg.yaml:1:3: $[0]: unknown name",
				"cfg.yaml:2:3: $[1]: context canceled",
				"cfg.yaml:3:3: $[2]: unknown name",
			),
			invalid: []bool{true, false, true},
		},
		"a Validate joins a plain error and the error of another context": {
			steps: []func(context.CancelFunc) error{
				func(context.CancelFunc) error {
					return errors.Join(
						errors.New("unknown name"),
						fmt.Errorf("look up name: %w", context.DeadlineExceeded),
					)
				},
			},
			calls: 4,
			is:    context.DeadlineExceeded,
			err: stringtest.JoinLF(
				"cfg.yaml:1:3: $[0]: unknown name",
				"cfg.yaml:1:3: $[0]: look up name: context deadline exceeded",
			),
			invalid: []bool{false, false},
		},
		"a Validate joins a declared fault and the error of another context": {
			steps: []func(context.CancelFunc) error{
				func(context.CancelFunc) error {
					return errors.Join(
						niceyaml.NewError("unknown name"),
						fmt.Errorf("look up name: %w", context.DeadlineExceeded),
					)
				},
			},
			calls: 4,
			is:    context.DeadlineExceeded,
			err: stringtest.JoinLF(
				"cfg.yaml:1:3: $[0]: unknown name",
				"cfg.yaml:1:3: $[0]: look up name: context deadline exceeded",
			),
			invalid: []bool{true, false},
		},
		"a Validate joins a plain error and an Unchecked error of another context": {
			steps: []func(context.CancelFunc) error{
				func(context.CancelFunc) error {
					return errors.Join(
						errors.New("unknown name"),
						niceyaml.Unchecked(fmt.Errorf("look up name: %w", context.DeadlineExceeded)),
					)
				},
			},
			calls: 4,
			is:    context.DeadlineExceeded,
			err: stringtest.JoinLF(
				"cfg.yaml:1:3: $[0]: unknown name",
				"cfg.yaml:1:3: $[0]: look up name: context deadline exceeded",
			),
			invalid: []bool{false, false},
		},
		"the context ends during the walk": {
			steps: []func(context.CancelFunc) error{
				func(cancel context.CancelFunc) error {
					cancel()

					return nil
				},
			},
			calls: 1,
			is:    context.Canceled,
			err:   "cfg.yaml: context canceled",
		},
		"a Validate wraps the error of the context that ended": {
			steps: []func(context.CancelFunc) error{
				func(cancel context.CancelFunc) error {
					cancel()

					return fmt.Errorf("look up name: %w", context.Canceled)
				},
			},
			calls: 1,
			is:    context.Canceled,
			err:   "cfg.yaml: context canceled",
		},
		"a failure before the context ends": {
			steps: []func(context.CancelFunc) error{
				unknown,
				func(cancel context.CancelFunc) error {
					cancel()

					return niceyaml.NewError("unknown name")
				},
			},
			calls: 2,
			is:    context.Canceled,
			err:   "cfg.yaml: context canceled",
		},
		"the last Validate ends the context and fails": {
			steps: []func(context.CancelFunc) error{
				unknown,
				passes,
				passes,
				func(cancel context.CancelFunc) error {
					cancel()

					return niceyaml.NewError("unknown name")
				},
			},
			calls: 4,
			is:    context.Canceled,
			err:   "cfg.yaml: context canceled",
		},
		"the context ends before the decode": {
			cancelBefore: true,
			calls:        0,
			is:           context.Canceled,
			err:          "cfg.yaml: context canceled",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, stringtest.LinesLF(
				"- a",
				"- b",
				"- c",
				"- d",
			), niceyaml.WithName("cfg.yaml"))

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			p := &probe{steps: tc.steps, cancel: cancel}
			ctx = context.WithValue(ctx, probeCtxKey{}, p)

			if tc.cancelBefore {
				cancel()
			}

			_, err := doc.Decode[[]probed](ctx)
			require.ErrorIs(t, err, tc.is)
			require.EqualError(t, err, tc.err)
			assert.Equal(t, tc.calls, p.calls.Load())
			assert.False(t, niceyaml.IsInvalid(err))

			if tc.invalid != nil {
				var invalid []bool

				for problem := range niceyaml.Problems(err) {
					invalid = append(invalid, problem.IsInvalid())
				}

				assert.Equal(t, tc.invalid, invalid)

				return
			}

			bound := yamltest.RequireSourceError(t, err)

			_, ok := bound.Position()
			assert.False(t, ok)
			assert.Empty(t, yamltest.ProblemsOf(bound))
		})
	}
}

func ExampleNode_SelfValidate() {
	ctx := context.Background()

	doc, err := niceyaml.NewSourceFromString(
		stringtest.LinesLF(
			"db:",
			"  host: localhost",
		),
		niceyaml.WithName("app.yaml"),
	).Document()
	if err != nil {
		log.Fatal(err)
	}

	var cfg layeredConfig

	err = doc.DecodeInto(ctx, &cfg, niceyaml.WithSelfValidation(false))
	if err != nil {
		log.Fatal(err)
	}

	// The file leaves the password to the environment.
	fmt.Println(doc.SelfValidate(ctx, &cfg))

	applyEnv(&cfg, map[string]string{"DB_PASSWORD": "s3cret"})

	fmt.Println(doc.SelfValidate(ctx, &cfg))

	// Output:
	// app.yaml:1:1: $.db.password: password is required
	// <nil>
}

func TestNode_SelfValidate(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		db:
		  host: localhost
		upstreams:
		  a:
		    url: http://a
		items:
		  - url: http://x
		  - url: http://y
		port: 80
	`)

	// Each layer changes the value a decode with the walk off filled from
	// the file, as the environment, the flags, or the defaults of a
	// program would.
	tcs := map[string]struct {
		layer  func(cfg *layeredConfig)
		target func(cfg *layeredConfig) any
		cancel bool
		err    string
	}{
		"the file lacks a value no layer sets": {
			err: "app.yaml:1:1: $.db.password: password is required",
		},
		"a layer sets the value the file lacks": {
			layer: func(cfg *layeredConfig) {
				cfg.DB.Password = "s3cret"
			},
		},
		"an added map entry binds at the key of its map": {
			layer: func(cfg *layeredConfig) {
				cfg.DB.Password = "s3cret"
				cfg.Upstreams["c"] = upstream{URL: "ftp://c"}
			},
			err: `app.yaml:3:1: $.upstreams.c.url: url "ftp://c" is not http`,
		},
		"an added field binds at the mapping that lacks it": {
			layer: func(cfg *layeredConfig) {
				cfg.DB.Password = "s3cret"
				cfg.Backup = &database{Host: "backup"}
			},
			err: "app.yaml:1:1: $.backup.password: password is required",
		},
		"an appended element binds at the key of its sequence": {
			layer: func(cfg *layeredConfig) {
				cfg.DB.Password = "s3cret"
				cfg.Items = append(cfg.Items, upstream{URL: "ftp://z"})
			},
			err: `app.yaml:6:1: $.items[2].url: url "ftp://z" is not http`,
		},
		"a prepended element marks the element the document holds there": {
			layer: func(cfg *layeredConfig) {
				cfg.DB.Password = "s3cret"
				cfg.Items = append([]upstream{{URL: "ftp://w"}}, cfg.Items...)
			},
			err: `app.yaml:7:10: $.items[0].url: url "ftp://w" is not http`,
		},
		"an overridden scalar marks the value the document holds": {
			layer: func(cfg *layeredConfig) {
				cfg.DB.Password = "s3cret"
				cfg.Port = 70000
			},
			err: "app.yaml:9:7: $.port: port out of range",
		},
		"a field go-yaml ignores does not validate": {
			layer: func(cfg *layeredConfig) {
				cfg.DB.Password = "s3cret"
				cfg.Ignored = database{}
			},
		},
		"a value that is no pointer validates": {
			target: func(cfg *layeredConfig) any {
				return *cfg
			},
			err: "app.yaml:1:1: $.db.password: password is required",
		},
		"a pointer to a nil pointer validates nothing": {
			target: func(*layeredConfig) any {
				var cfg *layeredConfig

				return &cfg
			},
		},
		"a context that ended stops the walk": {
			cancel: true,
			err:    "app.yaml: context canceled",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, input, niceyaml.WithName("app.yaml"))

			var cfg layeredConfig

			err := doc.DecodeInto(t.Context(), &cfg, niceyaml.WithSelfValidation(false))
			require.NoError(t, err)

			if tc.layer != nil {
				tc.layer(&cfg)
			}

			var target any = &cfg

			if tc.target != nil {
				target = tc.target(&cfg)
			}

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			if tc.cancel {
				cancel()
			}

			err = doc.SelfValidate(ctx, target)
			requireValidation(t, err, tc.err)
		})
	}
}

func TestSelfValidate_Target(t *testing.T) {
	t.Parallel()

	doc := yamltest.FirstDocument(t, "port: 80\n", niceyaml.WithName("app.yaml"))

	throughNode := func(ctx context.Context, v any, opts ...niceyaml.DecodeOption) error {
		return doc.SelfValidate(ctx, v, opts...)
	}

	// Each entry point refuses a target that does not hold a value, and
	// binds the error without a position.
	tcs := map[string]struct {
		validate func(ctx context.Context, v any, opts ...niceyaml.DecodeOption) error
		v        any
		err      string
		// Whether the binding stands in the document, as one through a
		// Node does.
		inDocument bool
	}{
		"Node.SelfValidate of nil": {
			validate:   throughNode,
			v:          nil,
			err:        "app.yaml: self-validation target is nil",
			inDocument: true,
		},
		"Node.SelfValidate of a nil pointer": {
			validate:   throughNode,
			v:          (*layeredConfig)(nil),
			err:        "app.yaml: self-validation target is nil: got *niceyaml_test.layeredConfig",
			inDocument: true,
		},
		"SelfValidateValue of nil": {
			validate: niceyaml.SelfValidateValue,
			v:        nil,
			err:      "self-validation target is nil",
		},
		"SelfValidateValue of a nil pointer": {
			validate: niceyaml.SelfValidateValue,
			v:        (*layeredConfig)(nil),
			err:      "self-validation target is nil: got *niceyaml_test.layeredConfig",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.validate(t.Context(), tc.v)
			require.ErrorIs(t, err, niceyaml.ErrSelfValidateTarget)
			require.EqualError(t, err, tc.err)
			assert.False(t, niceyaml.IsInvalid(err))

			bound := yamltest.RequireSourceError(t, err)

			_, ok := bound.Node()
			assert.Equal(t, tc.inDocument, ok)

			_, ok = bound.Position()
			assert.False(t, ok)
		})
	}
}

func TestNode_SelfValidate_Node(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		db:
		  host: localhost
		upstreams:
		  a:
		    url: http://a
	`)

	// The function scoped returns a function that scopes the document of
	// the input to one of its keys.
	scoped := func(key string) func(t *testing.T) *niceyaml.Node {
		return func(t *testing.T) *niceyaml.Node {
			t.Helper()

			doc := yamltest.FirstDocument(t, input, niceyaml.WithName("app.yaml"))

			return yamltest.At(t, doc, paths.Current().Child(key))
		}
	}

	tcs := map[string]struct {
		node       func(t *testing.T) *niceyaml.Node
		v          any
		unresolved error
		err        string
	}{
		"a scoped Node puts its path in front": {
			node: scoped("db"),
			v:    &database{Host: "localhost"},
			err:  "app.yaml:1:1: $.db.password: password is required",
		},
		"an entry added under a scoped Node binds at the key of its map": {
			node: scoped("upstreams"),
			v: &map[string]upstream{
				"a": {URL: "http://a"},
				"c": {URL: "ftp://c"},
			},
			err: `app.yaml:3:1: $.upstreams.c.url: url "ftp://c" is not http`,
		},
		"an empty document binds with no position": {
			node: func(t *testing.T) *niceyaml.Node {
				t.Helper()

				return yamltest.FirstDocument(t, "", niceyaml.WithName("env"))
			},
			v:          &layeredConfig{},
			unresolved: paths.ErrNotFound,
			err:        "env: $.db.password: password is required",
		},
		"a document that did not parse binds with no position": {
			node: func(t *testing.T) *niceyaml.Node {
				t.Helper()

				broken := yamltest.UnparsedDocument(t, "db: [\n", niceyaml.WithName("bad.yaml"))
				require.ErrorIs(t, broken.Err(), niceyaml.ErrSyntax)

				return broken
			},
			v:          &layeredConfig{},
			unresolved: niceyaml.ErrPathNeedsDocument,
			err:        "bad.yaml: $.db.password: password is required",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.node(t).SelfValidate(t.Context(), tc.v)
			require.EqualError(t, err, tc.err)

			if tc.unresolved == nil {
				return
			}

			bound := yamltest.RequireSourceError(t, err)

			_, ok := bound.Position()
			assert.False(t, ok)
			require.ErrorIs(t, bound.Unresolved(), tc.unresolved)
		})
	}
}

func TestNode_SelfValidate_KeyOptions(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		by_grade:
		  high: {url: http://h}
	`)

	// A grade decodes from its name only under gradeNames, so the key of
	// the document matches the key of the map only under that option.
	tcs := map[string]struct {
		opts []niceyaml.DecodeOption
		err  string
	}{
		"the options of the decode match the key of the document": {
			opts: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(gradeNames)},
			err:  `app.yaml:2:15: $.by_grade.high.url: url "ftp://h" is not http`,
		},
		"without them, the error binds at the key of the map": {
			err: `app.yaml:1:1: $.by_grade.3.url: url "ftp://h" is not http`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, input, niceyaml.WithName("app.yaml"))

			var cfg gradedConfig

			err := doc.DecodeInto(
				t.Context(),
				&cfg,
				niceyaml.OverrideTypeRules(gradeNames),
				niceyaml.WithSelfValidation(false),
			)
			require.NoError(t, err)

			cfg.ByGrade[gradeHigh] = upstream{URL: "ftp://h"}

			err = doc.SelfValidate(t.Context(), &cfg, tc.opts...)
			require.EqualError(t, err, tc.err)
		})
	}
}

func TestNode_SelfValidate_MatchesDecode(t *testing.T) {
	t.Parallel()

	// A decode skips the field pool tags `-`, so the Validate of pool
	// walks its upstreams. That walk does not hold a document, and the
	// decode places what it returns at the pool.
	type pools struct {
		Pool  *pool  `yaml:"pool"`
		Pools []pool `yaml:"pools"`
	}

	named := []niceyaml.SourceOption{niceyaml.WithName("app.yaml")}

	// A decode with the walk on fills one new value, and a decode with the
	// walk off fills another, which SelfValidate then checks. Both report
	// err for the node the at path leads to.
	tcs := map[string]struct {
		value  func() any
		input  string
		at     paths.Path
		source []niceyaml.SourceOption
		opts   []niceyaml.DecodeOption
		err    string
	}{
		"nested fields, elements, and entries": {
			value: func() any { return new(nested) },
			input: stringtest.Input(`
				hours: {open: "09:00", close: "08:00"}
				items:
				  - price: -1
				by_name:
				  scone: {price: -2}
				by_id:
				  0x10: {price: -3}
			`),
			err: stringtest.JoinLF(
				"1:31: $.hours.close: closes before it opens",
				"3:12: $.items[0].price: negative price",
				"5:18: $.by_name.scone.price: negative price",
				"7:17: $.by_id.0x10.price: negative price",
			),
		},
		"keys the document spells in another form": {
			value: func() any { return new(gradedConfig) },
			input: stringtest.Input(`
				by_weight:
				  1.50: {url: ftp://w}
				  2e0: {url: ftp://x}
			`),
			err: stringtest.JoinLF(
				`2:15: $.by_weight.'1.50'.url: url "ftp://w" is not http`,
				`3:14: $.by_weight.2e0.url: url "ftp://x" is not http`,
			),
		},
		"keys that share a path": {
			value: func() any { return new(gradedConfig) },
			input: stringtest.Input(`
				base: &base {1: {url: ftp://a}}
				by_any:
				  <<: *base
				  "1": {url: ftp://b}
			`),
			err: stringtest.JoinLF(
				`$.by_any.1.url: url "ftp://b" is not http`,
				`$.by_any.1.url: url "ftp://a" is not http`,
			),
		},
		"keys that a custom unmarshaler decodes": {
			value: func() any { return new(gradedConfig) },
			input: stringtest.Input(`
				by_grade:
				  high: {url: ftp://h}
			`),
			opts: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(gradeNames)},
			err:  `2:15: $.by_grade.high.url: url "ftp://h" is not http`,
		},
		// SelfValidate decodes the keys with the references of the source,
		// as the decode does, and the caller passes them to neither.
		"keys beside a merge of a reference document": {
			value: func() any { return new(nested) },
			input: stringtest.Input(`
				by_id:
				  <<: *r
				  0x10: {price: -1}
			`),
			source: []niceyaml.SourceOption{yamltest.References("r: &r {16: {price: 1}, 32: {price: -2}}\n")},
			err: stringtest.JoinLF(
				"2:7: $.by_id.32.price: negative price",
				"3:17: $.by_id.0x10.price: negative price",
			),
		},
		"key an alias reads from a reference document": {
			value: func() any { return new(nested) },
			input: stringtest.LinesLF(
				"by_id:",
				"  *k : {price: -1}",
			),
			source: []niceyaml.SourceOption{yamltest.References("k: &k 0x10\n")},
			err:    "2:16: $.by_id.0x10.price: negative price",
		},
		// The document does not hold a line for the value, so the error
		// binds at the alias.
		"values an alias reads from a reference document": {
			value:  func() any { return new(nested) },
			input:  "by_id: *ids\n",
			source: []niceyaml.SourceOption{yamltest.References("ids: &ids {0x10: {price: -3}}\n")},
			err:    "1:8: $.by_id.0x10.price: negative price",
		},
		// A merge brings in the key of the reference document by its text,
		// and the error binds at the merge alias.
		"key a merge brings in from a reference document": {
			value:  func() any { return new(nested) },
			input:  "by_id:\n  <<: *ids\n",
			source: []niceyaml.SourceOption{yamltest.References("ids: &ids {0x10: {price: -3}}\n")},
			err:    "2:7: $.by_id.0x10.price: negative price",
		},
		"key a merge sequence brings in from a reference document": {
			value:  func() any { return new(nested) },
			input:  "by_id:\n  <<: [*ids]\n",
			source: []niceyaml.SourceOption{yamltest.References("ids: &ids {0x10: {price: -3}}\n")},
			err:    "2:8: $.by_id.0x10.price: negative price",
		},
		"null key a merge brings in from a reference document": {
			value:  func() any { return new(nested) },
			input:  "by_name:\n  <<: *n\n",
			source: []niceyaml.SourceOption{yamltest.References("n: &n {~: {price: -3}}\n")},
			err:    "2:7: $.by_name.'~'.price: negative price",
		},
		"a scoped Node": {
			value: func() any { return new(nested) },
			input: stringtest.Input(`
				spec:
				  hours: {open: "09:00", close: "08:00"}
			`),
			at:  paths.Current().Child("spec"),
			err: "2:33: $.spec.hours.close: closes before it opens",
		},
		"nothing fails": {
			value: func() any { return new(nested) },
			input: `hours: {open: "09:00", close: "17:00"}` + "\n",
		},
		"upstreams a Validate walks pass": {
			value: func() any { return new(pools) },
			input: stringtest.Input(`
				pool:
				  spec:
				    upstreams:
				      - url: http://a
			`),
			source: named,
		},
		"an upstream a Validate walks reports its line and the path from the root": {
			value: func() any { return new(pools) },
			input: stringtest.Input(`
				pool:
				  spec:
				    upstreams:
				      - url: http://a
				      - url: ftp://b
			`),
			source: named,
			err:    `app.yaml:5:14: $.pool.spec.upstreams[1].url: url "ftp://b" is not http`,
		},
		"each pool of a sequence reports under its own index": {
			value: func() any { return new(pools) },
			input: stringtest.Input(`
				pools:
				  - spec:
				      upstreams:
				        - url: ftp://a
				  - spec:
				      upstreams:
				        - url: http://b
				        - url: ftp://c
			`),
			source: named,
			err: stringtest.JoinLF(
				`app.yaml:4:16: $.pools[0].spec.upstreams[0].url: url "ftp://a" is not http`,
				`app.yaml:8:16: $.pools[1].spec.upstreams[1].url: url "ftp://c" is not http`,
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			n := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input, tc.source...), tc.at)

			decoded := n.DecodeInto(t.Context(), tc.value(), tc.opts...)

			v := tc.value()
			off := append([]niceyaml.DecodeOption{niceyaml.WithSelfValidation(false)}, tc.opts...)
			require.NoError(t, n.DecodeInto(t.Context(), v, off...))

			validated := n.SelfValidate(t.Context(), v, tc.opts...)
			if tc.err == "" {
				require.NoError(t, decoded)
				require.NoError(t, validated)

				return
			}

			require.EqualError(t, decoded, tc.err)
			assert.True(t, niceyaml.IsInvalid(decoded))
			require.Error(t, validated)
			assert.Equal(t, decoded.Error(), validated.Error())
			assert.Equal(
				t,
				niceyaml.FormatError(decoded, niceyaml.WithContextLines(1)),
				niceyaml.FormatError(validated, niceyaml.WithContextLines(1)),
			)
		})
	}
}

func TestNode_SelfValidate_ValueChecks(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString(stringtest.Input(`
		services:
		  0x10:
		    addr: 127.0.0.1
	`), niceyaml.WithName("app.yaml"))

	doc := yamltest.Document(t, source)
	noLoopback := niceyaml.WithValueCheck(rejectLoopback)

	// The decode turns the walk off, so it does not run a check either.
	var cfg checkedServices

	err := doc.DecodeInto(t.Context(), &cfg, noLoopback, niceyaml.WithSelfValidation(false))
	require.NoError(t, err)

	tcs := map[string]struct {
		validate func(ctx context.Context) error
		err      string
	}{
		"Node.SelfValidate with the check": {
			validate: func(ctx context.Context) error { return doc.SelfValidate(ctx, &cfg, noLoopback) },
			err:      "app.yaml:3:11: $.services.0x10.addr: loopback address 127.0.0.1",
		},
		"Node.SelfValidate without the check": {
			validate: func(ctx context.Context) error { return doc.SelfValidate(ctx, &cfg) },
		},
		"Source.SelfValidate with the check": {
			validate: func(ctx context.Context) error { return source.SelfValidate(ctx, &cfg, noLoopback) },
			err:      "app.yaml:3:11: $.services.0x10.addr: loopback address 127.0.0.1",
		},
		"Source.SelfValidate without the check": {
			validate: func(ctx context.Context) error { return source.SelfValidate(ctx, &cfg) },
		},
		"a scoped Node with the check": {
			validate: func(ctx context.Context) error {
				svc := cfg.Services[16]

				return yamltest.At(t, doc, paths.Doc().Child("services", "0x10")).SelfValidate(ctx, &svc, noLoopback)
			},
			err: "app.yaml:3:11: $.services.0x10.addr: loopback address 127.0.0.1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.validate(t.Context())
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.err)
			assert.True(t, niceyaml.IsInvalid(err))
		})
	}
}

func ExampleSelfValidateValue() {
	ctx := context.Background()

	// The value came from no document, as the body of a request does.
	cfg := layeredConfig{
		DB:    database{Host: "localhost", Password: "s3cret"},
		Items: []upstream{{URL: "http://x"}, {URL: "ftp://y"}},
	}

	err := niceyaml.SelfValidateValue(ctx, &cfg)
	fmt.Println(err)

	// A document that holds the value under a key places the error later.
	doc, docErr := niceyaml.NewSourceFromString(
		stringtest.LinesLF(
			"config:",
			"  items:",
			"    - url: http://x",
			"    - url: ftp://y",
		),
		niceyaml.WithName("app.yaml"),
	).Document()
	if docErr != nil {
		log.Fatal(docErr)
	}

	fmt.Println(doc.Bind(niceyaml.Rebase(err, paths.Doc().Child("config"))))

	// Output:
	// $.items[1].url: url "ftp://y" is not http
	// app.yaml:4:12: $.config.items[1].url: url "ftp://y" is not http
}

func TestSelfValidateValue(t *testing.T) {
	t.Parallel()

	// A value that passes every check, which each case changes.
	valid := func() *layeredConfig {
		return &layeredConfig{DB: database{Host: "localhost", Password: "s3cret"}}
	}

	tcs := map[string]struct {
		value  func() any
		cancel bool
		err    string
	}{
		"a value that passes": {
			value: func() any { return valid() },
		},
		"a field reports its path from the value": {
			value: func() any {
				cfg := valid()
				cfg.DB.Password = ""

				return cfg
			},
			err: "$.db.password: password is required",
		},
		"an element reports its index": {
			value: func() any {
				cfg := valid()
				cfg.Items = []upstream{{URL: "http://x"}, {URL: "ftp://y"}}

				return cfg
			},
			err: `$.items[1].url: url "ftp://y" is not http`,
		},
		"a map entry reports the text of its Go key": {
			value: func() any {
				return &gradedConfig{ByGrade: map[grade]upstream{gradeHigh: {URL: "ftp://g"}}}
			},
			err: `$.by_grade.3.url: url "ftp://g" is not http`,
		},
		"several values report together": {
			value: func() any {
				cfg := valid()
				cfg.DB.Password = ""
				cfg.Upstreams = map[string]upstream{"a": {URL: "ftp://a"}}
				cfg.Port = 70000

				return cfg
			},
			err: stringtest.JoinLF(
				"$.db.password: password is required",
				`$.upstreams.a.url: url "ftp://a" is not http`,
				"$.port: port out of range",
			),
		},
		"a field go-yaml ignores does not validate": {
			value: func() any {
				cfg := valid()
				cfg.Ignored = database{}

				return cfg
			},
		},
		"the values below a type that decodes itself report their paths": {
			value: func() any {
				return map[string]any{
					"servers": []defaultedServer{{Host: "a"}, {Host: "b", Port: 70000}},
					"limits":  sortedLimits{{N: 1}, {N: -1}},
				}
			},
			err: stringtest.JoinLF(
				"$.limits[1].n: negative -1",
				"$.servers[1].port: port out of range",
			),
		},
		"a value that is no pointer validates": {
			value: func() any {
				cfg := valid()
				cfg.DB.Password = ""

				return *cfg
			},
			err: "$.db.password: password is required",
		},
		"a pointer to a nil pointer validates nothing": {
			value: func() any {
				var cfg *layeredConfig

				return &cfg
			},
		},
		"a context that ended stops the walk": {
			value: func() any {
				cfg := valid()
				cfg.DB.Password = ""

				return cfg
			},
			cancel: true,
			err:    "context canceled",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			if tc.cancel {
				cancel()
			}

			err := niceyaml.SelfValidateValue(ctx, tc.value())
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.EqualError(t, err, tc.err)
			assert.Equal(t, !tc.cancel, niceyaml.IsInvalid(err))

			// The result stands in no document, as one from BindValue
			// does.
			for _, bound := range yamltest.BoundIn(err) {
				_, ok := bound.Node()
				assert.False(t, ok)

				_, ok = bound.Document()
				assert.False(t, ok)

				_, ok = bound.Position()
				assert.False(t, ok)
			}
		})
	}
}

func TestSelfValidateValue_SharedPath(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value func() any
		want  []string
	}{
		"keys of two types with one text": {
			value: func() any {
				return map[any]signed{1: {N: -1}, "1": {N: -2}}
			},
			want: []string{"$.1.n: negative -1", "$.1.n: negative -2"},
		},
		"several NaN keys": {
			value: func() any {
				m := map[float64]signed{}
				m[math.NaN()] = signed{N: -1}
				m[math.NaN()] = signed{N: -2}

				return m
			},
			want: []string{"$.NaN.n: negative -1", "$.NaN.n: negative -2"},
		},
		"a map below such a key": {
			value: func() any {
				return map[any]map[string]signed{
					1:   {"a": {N: -1}},
					"1": {"a": {N: -2}},
				}
			},
			want: []string{"$.1.a.n: negative -1", "$.1.a.n: negative -2"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The map iterates in a new order on each walk.
			for range 20 {
				err := niceyaml.SelfValidateValue(t.Context(), tc.value())
				require.Error(t, err)
				assert.Equal(t, tc.want, ambiguousTexts(t, err))
			}
		})
	}
}

func TestSelfValidateValue_Place(t *testing.T) {
	t.Parallel()

	// Each value stands under the request key of its document. The walk
	// did not hold a document, so Rebase and Bind place its errors there.
	type request struct {
		ByPort map[int]upstream    `yaml:"by_port"`
		ByName map[string]upstream `yaml:"by_name"`
		ByAny  map[any]signed      `yaml:"by_any"`
		Items  []upstream          `yaml:"items"`
	}

	tcs := map[string]struct {
		input string
		// The error through the Node of the value, which reads each key as
		// the document spells it, when it differs from want.
		through string
		want    string
		opts    []niceyaml.SourceOption
		value   request
		shared  bool
	}{
		"an element places at its line": {
			input: stringtest.LinesLF(
				"request:",
				"  items:",
				"    - url: http://x",
				"    - url: ftp://y",
			),
			value: request{Items: []upstream{{URL: "http://x"}, {URL: "ftp://y"}}},
			want:  `app.yaml:4:12: $.request.items[1].url: url "ftp://y" is not http`,
		},
		"an element the document lacks places at the key of its sequence": {
			input: stringtest.LinesLF(
				"request:",
				"  items:",
				"    - url: http://x",
			),
			value: request{Items: []upstream{{URL: "http://x"}, {URL: "ftp://y"}}},
			want:  `app.yaml:2:3: $.request.items[1].url: url "ftp://y" is not http`,
		},
		"a key the document spells as the Go value places at its line": {
			input: stringtest.LinesLF(
				"request:",
				"  by_port:",
				"    16:",
				"      url: ftp://y",
			),
			value: request{ByPort: map[int]upstream{16: {URL: "ftp://y"}}},
			want:  `app.yaml:4:12: $.request.by_port.16.url: url "ftp://y" is not http`,
		},
		"a key the document spells another way places at its entry": {
			input: stringtest.LinesLF(
				"request:",
				"  by_port:",
				"    0x10:",
				"      url: ftp://y",
			),
			value: request{ByPort: map[int]upstream{16: {URL: "ftp://y"}}},
			want:  `app.yaml:4:12: $.request.by_port.0x10.url: url "ftp://y" is not http`,
		},
		"a string key the decoder respells places at its entry": {
			input: stringtest.LinesLF(
				"request:",
				"  by_name:",
				"    1.10:",
				"      url: ftp://y",
			),
			value: request{ByName: map[string]upstream{"1.1": {URL: "ftp://y"}}},
			want:  `app.yaml:4:12: $.request.by_name.'1.10'.url: url "ftp://y" is not http`,
		},
		"keys that share a path place with no position": {
			input: stringtest.LinesLF(
				"request:",
				"  by_any:",
				"    1: {n: -1}",
				`    "1": {n: -2}`,
			),
			opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			value: request{ByAny: map[any]signed{1: {N: -1}, "1": {N: -2}}},
			want: stringtest.JoinLF(
				"app.yaml: $.request.by_any.1.n: negative -1",
				"app.yaml: $.request.by_any.1.n: negative -2",
			),
			shared: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := append([]niceyaml.SourceOption{niceyaml.WithName("app.yaml")}, tc.opts...)
			doc := yamltest.FirstDocument(t, tc.input, opts...)
			base := paths.Doc().Child("request")

			err := niceyaml.SelfValidateValue(t.Context(), &tc.value)
			require.Error(t, err)

			placed := doc.Bind(niceyaml.Rebase(err, base))
			require.EqualError(t, placed, tc.want)
			assert.True(t, niceyaml.IsInvalid(placed))

			for _, bound := range yamltest.BoundIn(placed) {
				assert.Same(t, doc.Source(), bound.Source())

				if _, ok := bound.Path(); ok && tc.shared {
					require.ErrorIs(t, bound.Unresolved(), niceyaml.ErrAmbiguousPath)
				}
			}

			// Placing leaves the result as it is, so it still names each
			// path from the value.
			assert.NotContains(t, err.Error(), "app.yaml")

			through := yamltest.At(t, doc, base).SelfValidate(t.Context(), &tc.value)
			require.EqualError(t, through, cmp.Or(tc.through, tc.want))
		})
	}
}

func TestSelfValidateValue_Options(t *testing.T) {
	t.Parallel()

	// A checkedRing leads from each element to the next, and the last
	// element leads back to the first.
	type checkedRing struct {
		Next   *checkedRing  `yaml:"next"`
		Mirror checkedMirror `yaml:"mirror"`
	}

	t.Run("runs the checks it gets", func(t *testing.T) {
		t.Parallel()

		// The value of the first two cases, which holds one mirror.
		services := func() any {
			return &checkedServices{Services: map[int]checkedService{16: {Mirror: checkedMirror{URL: "ftp://m"}}}}
		}

		tcs := map[string]struct {
			value func() any
			err   string
			calls int
			check bool
		}{
			"a map entry reports the text of its Go key": {
				value: services,
				check: true,
				err:   `$.services.16.mirror.url: url "ftp://m" is not http`,
				calls: 1,
			},
			"no check without the option": {
				value: services,
			},
			"a value two paths share checks once, under the first": {
				value: func() any {
					m := &checkedMirror{URL: "ftp://m"}

					return &struct {
						A *checkedMirror `yaml:"a"`
						B *checkedMirror `yaml:"b"`
					}{A: m, B: m}
				},
				check: true,
				err:   `$.a.url: url "ftp://m" is not http`,
				calls: 1,
			},
			"a cycle checks each value once": {
				value: func() any {
					first := &checkedRing{Mirror: checkedMirror{URL: "ftp://a"}}
					first.Next = &checkedRing{Mirror: checkedMirror{URL: "http://b"}, Next: first}

					return first
				},
				check: true,
				err:   `$.mirror.url: url "ftp://a" is not http`,
				calls: 2,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var (
					calls int
					opts  []niceyaml.DecodeOption
				)

				if tc.check {
					opts = append(opts, niceyaml.WithValueCheck(func(ctx context.Context, m *checkedMirror) error {
						calls++

						return requireHTTP(ctx, m)
					}))
				}

				err := niceyaml.SelfValidateValue(t.Context(), tc.value(), opts...)
				assert.Equal(t, tc.calls, calls)

				if tc.err == "" {
					require.NoError(t, err)

					return
				}

				require.EqualError(t, err, tc.err)
				assert.True(t, niceyaml.IsInvalid(err))
			})
		}
	})

	t.Run("presumes a fault for an error from a check", func(t *testing.T) {
		t.Parallel()

		errLookup := fmt.Errorf("look up mirrors: %w", fs.ErrNotExist)
		urlPath := paths.Current().Child("url")

		// The walk presumes the value at fault for an error from the check
		// that declares nothing, as it does for a Validate method.
		tcs := map[string]struct {
			err  error
			want string
			// Whether IsInvalid reports the error.
			invalid bool
		}{
			"errors.New": {
				err:     errors.New("mirror is retired"),
				want:    "$.mirror: mirror is retired",
				invalid: true,
			},
			"I/O error": {
				err:     errLookup,
				want:    "$.mirror: look up mirrors: file does not exist",
				invalid: true,
			},
			"Unchecked of an I/O error": {
				err:  niceyaml.Unchecked(errLookup, niceyaml.AtPath(urlPath)),
				want: "$.mirror.url: look up mirrors: file does not exist",
			},
			"Locate of an I/O error": {
				err:     niceyaml.Locate(errLookup, niceyaml.AtPath(urlPath)),
				want:    "$.mirror.url: look up mirrors: file does not exist",
				invalid: true,
			},
			"Locate of Unchecked of an I/O error": {
				err:  niceyaml.Locate(niceyaml.Unchecked(errLookup), niceyaml.AtPath(urlPath)),
				want: "$.mirror.url: look up mirrors: file does not exist",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				value := &struct {
					Mirror checkedMirror `yaml:"mirror"`
				}{Mirror: checkedMirror{URL: "http://m"}}

				err := niceyaml.SelfValidateValue(t.Context(), value,
					niceyaml.WithValueCheck(func(context.Context, *checkedMirror) error {
						return tc.err
					}))

				require.EqualError(t, err, tc.want)
				assert.Equal(t, tc.invalid, niceyaml.IsInvalid(err))
			})
		}
	})

	// A function from CustomUnmarshaler sorts the numbers, so their
	// indices need not match the document, and an error below them binds
	// at the list.
	t.Run("reads the unmarshalers it gets", func(t *testing.T) {
		t.Parallel()

		type sortedNums []int

		type request struct {
			Nums sortedNums `yaml:"nums"`
		}

		sorted := niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler(func(_ context.Context, s *sortedNums, decode func(any) error) error {
				var nums []int

				err := decode(&nums)
				if err != nil {
					return err
				}

				slices.Sort(nums)

				*s = nums

				return nil
			}),
		)

		small := niceyaml.WithValueCheck(func(_ context.Context, n *int) error {
			if *n > 2 {
				return niceyaml.NewError(fmt.Sprintf("%d is more than 2", *n))
			}

			return nil
		})

		tcs := map[string]struct {
			want string
			opts []niceyaml.DecodeOption
		}{
			"with the unmarshaler": {
				opts: []niceyaml.DecodeOption{small, sorted},
				want: "app.yaml:2:3: $.request.nums[2]: 3 is more than 2",
			},
			"without the unmarshaler": {
				opts: []niceyaml.DecodeOption{small},
				want: "app.yaml:2:16: $.request.nums[2]: 3 is more than 2",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, "request:\n  nums: [3, 1, 2]\n", niceyaml.WithName("app.yaml"))
				value := request{Nums: sortedNums{1, 2, 3}}

				err := niceyaml.SelfValidateValue(t.Context(), &value, tc.opts...)
				require.EqualError(t, err, "$.nums[2]: 3 is more than 2")

				placed := doc.Bind(niceyaml.Rebase(err, paths.Doc().Child("request")))
				require.EqualError(t, placed, tc.want)
			})
		}
	})
}

func TestNode_Decode_SelfDecoding(t *testing.T) {
	t.Parallel()

	type nestedFleet struct {
		Servers []defaultedServer `yaml:"servers"`
	}

	type withFleet struct {
		Fleet growingFleet `yaml:"fleet"`
	}

	type withReversed struct {
		Fleet reversedFleet `yaml:"fleet"`
	}

	type withAddr struct {
		Name string   `yaml:"name"`
		Addr hostPort `yaml:"addr"`
	}

	type withPeers struct {
		Peers hostPorts `yaml:"peers"`
	}

	type withLazy struct {
		Lazy lazyServer `yaml:"lazy"`
	}

	type withHours struct {
		Label string     `yaml:"label"`
		Hours rangeHours `yaml:"hours"`
	}

	type withShared struct {
		Label string         `yaml:"label"`
		Hours sharedKeysList `yaml:"hours"`
	}

	type withSpec struct {
		Spec nodeSpec `yaml:"spec"`
	}

	// A fleet whose servers fail four checks, at four lines.
	fleetInput := stringtest.Input(`
		servers:
		  - {host: a, limit: {n: -1}}
		  - host: b
		    port: 70000
		    limit:
		      n: -2
		  - host: c
		    hours:
		      open: "17:00"
		      close: "09:00"
	`)

	fleetErr := stringtest.JoinLF(
		"app.yaml:2:26: $.servers[0].limit.n: negative -1",
		"app.yaml:4:11: $.servers[1].port: port out of range",
		"app.yaml:6:10: $.servers[1].limit.n: negative -2",
		"app.yaml:10:14: $.servers[2].hours.close: closes before it opens",
	)

	// Two stores, each a mapping whose type key names its type.
	storesInput := stringtest.Input(`
		stores:
		  - type: bucket
		    name: ""
		  - type: bucket
		    name: b
		    limit:
		      n: -3
	`)

	// The stores report at the box when no tag says where the store sits.
	boxErr := stringtest.JoinLF(
		"app.yaml:2:3: $.stores[0].store.name: name is required",
		"app.yaml:4:3: $.stores[1].store.limit.n: negative -3",
	)

	boxNearest := map[string]string{
		"$.stores[0].store.name":    "$.stores[0]",
		"$.stores[1].store.limit.n": "$.stores[1]",
	}

	storesErr := stringtest.JoinLF(
		"app.yaml:3:11: $.stores[0].name: name is required",
		"app.yaml:7:10: $.stores[1].limit.n: negative -3",
	)

	// Each target holds a value whose type decodes itself. The nearest
	// paths are those SourceError.Nearest returns, by the path of each
	// error that bound at a value above the one its path names.
	tcs := map[string]struct {
		target  func() any
		nearest map[string]string
		input   string
		err     string
	}{
		"a struct that decodes field by field": {
			target: func() any { return new(fleet) },
			input:  fleetInput,
			err:    fleetErr,
		},
		"a defaults method below a list reports the same lines": {
			target: func() any { return new(nestedFleet) },
			input:  fleetInput,
			err:    fleetErr,
		},
		"a defaults method at the root reports the same lines": {
			target: func() any { return new(defaultedFleet) },
			input:  fleetInput,
			err:    fleetErr,
		},
		"a Validate that walks the fields the decode walks reports each again": {
			target: func() any { return new(map[string][]rewalkedServer) },
			input:  fleetInput,
			err: stringtest.JoinLF(
				"app.yaml:2:26: $.servers[0].limit.n: negative -1",
				"app.yaml:2:26: $.servers[0].limit.n: negative -1",
				"app.yaml:4:11: $.servers[1].port: port out of range",
				"app.yaml:4:11: $.servers[1].port: port out of range",
				"app.yaml:6:10: $.servers[1].limit.n: negative -2",
				"app.yaml:6:10: $.servers[1].limit.n: negative -2",
				"app.yaml:10:14: $.servers[2].hours.close: closes before it opens",
				"app.yaml:10:14: $.servers[2].hours.close: closes before it opens",
			),
		},
		"values that pass": {
			target: func() any { return new(nestedFleet) },
			input: stringtest.LinesLF(
				"servers:",
				"  - {host: a, limit: {n: 1}}",
			),
		},
		"a struct parsed from text reports its own error at the text": {
			target:  func() any { return new(withAddr) },
			input:   stringtest.LinesLF("name: x", "addr: db:0"),
			err:     "app.yaml:2:7: $.addr.port: port must be at least 1",
			nearest: map[string]string{"$.addr.port": "$.addr"},
		},
		"a value below a struct parsed from text binds at the text": {
			target:  func() any { return new(withAddr) },
			input:   stringtest.LinesLF("name: x", "addr: db:70000"),
			err:     "app.yaml:2:7: $.addr.port: port out of range",
			nearest: map[string]string{"$.addr.port": "$.addr"},
		},
		"a value binds at the nearest value above it that the document holds": {
			target:  func() any { return new(withPeers) },
			input:   "peers: a:1,b:0\n",
			err:     "app.yaml:1:8: $.peers.addrs[1].port: port must be at least 1",
			nearest: map[string]string{"$.peers.addrs[1].port": "$.peers"},
		},
		// The document holds the sequence, so the nearest node it holds
		// wins over the struct that decodes itself.
		"an element the method adds binds at the key of its sequence": {
			target: func() any { return new(withFleet) },
			input: stringtest.LinesLF(
				"fleet:",
				"  servers:",
				"    - host: a",
			),
			err:     "app.yaml:2:3: $.fleet.servers[1].port: port out of range",
			nearest: map[string]string{"$.fleet.servers[1].port": "$.fleet.servers"},
		},
		"an element the method moves reports at the element of its index": {
			target: func() any { return new(withReversed) },
			input: stringtest.LinesLF(
				"fleet:",
				"  servers:",
				"    - {host: a, port: 80}",
				"    - {host: b, port: 70000}",
			),
			err: "app.yaml:3:23: $.fleet.servers[0].port: port out of range",
		},
		"a field the method leaves unset validates": {
			target:  func() any { return new(withLazy) },
			input:   "lazy: later\n",
			err:     "app.yaml:1:7: $.lazy.server.password: password is required",
			nearest: map[string]string{"$.lazy.server.password": "$.lazy"},
		},
		"a summary, a detail, and a path from the root": {
			target: func() any { return new(withHours) },
			input:  stringtest.LinesLF("label: x", "hours: 17-09"),
			err: stringtest.JoinLF(
				"app.yaml: invalid hours",
				"app.yaml:1:8: $.label: see the label",
				"app.yaml:2:8: $.hours.open: opens late",
				"app.yaml:2:8: $.hours: closes early",
			),
			nearest: map[string]string{"$.hours.open": "$.hours", "$.hours.close": "$.hours"},
		},
		"a sorted list binds at the list": {
			target: func() any { return new(map[string]sortedLimits) },
			input: stringtest.LinesLF(
				"limits:",
				"  - {n: 3}",
				"  - {n: -1}",
			),
			err:     "app.yaml:1:1: $.limits[0].n: negative -1",
			nearest: map[string]string{"$.limits[0].n": "$.limits"},
		},
		"a list with an element in front binds at the list": {
			target: func() any { return new(map[string]leadingLimits) },
			input: stringtest.LinesLF(
				"limits:",
				"  - {n: 2}",
				"  - {n: -1}",
			),
			err:     "app.yaml:1:1: $.limits[2].n: negative -1",
			nearest: map[string]string{"$.limits[2].n": "$.limits"},
		},
		"a swapped array binds at the array": {
			target:  func() any { return new(map[string]swappedLimits) },
			input:   "limits: [{n: -1}, {n: 2}]\n",
			err:     "app.yaml:1:1: $.limits[1].n: negative -1",
			nearest: map[string]string{"$.limits[1].n": "$.limits"},
		},
		"a map built from a list binds at the list": {
			target: func() any { return new(map[string]serversByHost) },
			input: stringtest.LinesLF(
				"servers:",
				"  - {host: a, port: 70000}",
			),
			err:     "app.yaml:1:1: $.servers.a.port: port out of range",
			nearest: map[string]string{"$.servers.a.port": "$.servers"},
		},
		"keys that share a path below a map bind at the map": {
			target: func() any { return new(map[string]limitsByAny) },
			input: stringtest.LinesLF(
				"limits:",
				"  - {n: -1}",
				"  - {n: -2}",
			),
			err: stringtest.JoinLF(
				"app.yaml:1:1: $.limits.1.n: negative -1",
				"app.yaml:1:1: $.limits.1.n: negative -2",
			),
			nearest: map[string]string{"$.limits.1.n": "$.limits"},
		},
		"keys that share a path below a Validate of a list bind at the list": {
			target: func() any { return new(withShared) },
			input: stringtest.LinesLF(
				"label: x",
				"hours:",
				"  - 17-09,-2",
			),
			err: stringtest.JoinLF(
				"app.yaml:2:1: $.hours[0].1.n: negative -2",
				"app.yaml: invalid hours",
				"app.yaml:1:8: $.label: see the label",
				"app.yaml:2:1: $.hours[0].1.open: opens late",
				"app.yaml:2:1: $.hours[0].1: closes early",
			),
			nearest: map[string]string{
				"$.hours[0].1":       "$.hours",
				"$.hours[0].1.open":  "$.hours",
				"$.hours[0].1.close": "$.hours",
				"$.hours[0].1.n":     "$.hours",
			},
		},
		"a store in a field with no tag binds at the box": {
			target:  func() any { return new(map[string][]storeBox) },
			input:   storesInput,
			err:     boxErr,
			nearest: boxNearest,
		},
		"a store in an inline field reports its lines": {
			target: func() any { return new(map[string][]inlineStoreBox) },
			input:  storesInput,
			err:    storesErr,
		},
		"a store in a skipped field reports the lines its Validate finds": {
			target: func() any { return new(map[string][]skippedStoreBox) },
			input:  storesInput,
			err:    storesErr,
		},
		"a node below a struct that decodes itself validates nothing": {
			target: func() any {
				return &withSpec{Spec: nodeSpec{Node: &ast.MappingNode{
					Values: []*ast.MappingValueNode{{Value: walkedNode{}}},
				}}}
			},
			input: `spec: {hours: {open: "09:00", close: "17:00"}}` + "\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("app.yaml"))

			// A walk on its own checks a value that a decode with the walk
			// off filled.
			v := tc.target()
			require.NoError(t, doc.DecodeInto(t.Context(), v, niceyaml.WithSelfValidation(false)))

			err := doc.DecodeInto(t.Context(), tc.target())
			if tc.err == "" {
				require.NoError(t, err)
				require.NoError(t, doc.SelfValidate(t.Context(), v))
				require.NoError(t, niceyaml.SelfValidateValue(t.Context(), v))

				return
			}

			require.EqualError(t, err, tc.err)
			assert.True(t, niceyaml.IsInvalid(err))

			var nearest map[string]string

			for _, bound := range yamltest.BoundIn(err) {
				near, ok := bound.Nearest()
				if !ok {
					continue
				}

				// The error has a position, and no reason it lacks one.
				_, located := bound.Position()
				assert.True(t, located)
				require.NoError(t, bound.Unresolved())

				if nearest == nil {
					nearest = map[string]string{}
				}

				nearest[yamltest.PathOf(t, bound).String()] = near.String()
			}

			assert.Equal(t, tc.nearest, nearest)

			// Node.SelfValidate reports what the decode reports, and so
			// does a document that places the result of SelfValidateValue.
			require.EqualError(t, doc.SelfValidate(t.Context(), v), tc.err)

			unplaced := niceyaml.SelfValidateValue(t.Context(), v)
			require.Error(t, unplaced)
			assert.NotContains(t, unplaced.Error(), "app.yaml")
			require.EqualError(t, doc.Bind(unplaced), tc.err)
		})
	}
}

// selfDecodingBytes decodes itself from the YAML bytes, so its fields need
// not mirror the document. It fills Inner with hours that close before
// they open, at a path the document does not hold.
type selfDecodingBytes struct {
	Inner     hours
	validated bool
}

func (s *selfDecodingBytes) UnmarshalYAML([]byte) error {
	s.Inner = hours{Open: "17:00", Close: "09:00"}

	return nil
}

func (s *selfDecodingBytes) Validate() error {
	s.validated = true

	return nil
}

// selfDecodingText is selfDecodingBytes through encoding.TextUnmarshaler.
type selfDecodingText struct {
	Inner     hours
	validated bool
}

func (s *selfDecodingText) UnmarshalText([]byte) error {
	s.Inner = hours{Open: "17:00", Close: "09:00"}

	return nil
}

func (s *selfDecodingText) Validate() error {
	s.validated = true

	return nil
}

// optionDecodedHours has no unmarshaler method. A function from
// niceyaml.CustomUnmarshaler decodes it, so its fields need not mirror the
// document.
type optionDecodedHours struct {
	Inner hours `yaml:"inner"`
}

// jsonDecodedHours decodes itself from JSON under
// niceyaml.JSONUnmarshalers, so its fields need not mirror the document.
// It fills Inner with hours that close before they open, at a path the
// document does not hold.
type jsonDecodedHours struct {
	Inner hours `yaml:"inner"`
}

func (j *jsonDecodedHours) UnmarshalJSON([]byte) error {
	j.Inner = hours{Open: "17:00", Close: "09:00"}

	return nil
}

// failingSelfDecoding decodes itself and rejects itself, so its own
// Validate reports at its own path.
type failingSelfDecoding struct {
	Inner hours
}

func (f *failingSelfDecoding) UnmarshalYAML([]byte) error {
	f.Inner = hours{Open: "09:00", Close: "17:00"}

	return nil
}

func (failingSelfDecoding) Validate() error {
	return niceyaml.NewError("rejected")
}

// walkedNode is a syntax tree node that reports any walk that reaches it.
type walkedNode struct {
	ast.Node
}

func (walkedNode) Validate() error {
	return errors.New("walked below an ast.Node")
}

// nothingJoined validates itself with a join of two nil pointers, which is
// not a nil error.
type nothingJoined struct {
	Open string `yaml:"open"`
}

func (nothingJoined) Validate() error {
	var openErr, closeErr *niceyaml.Error

	return errors.Join(openErr, closeErr)
}

// withNothingJoined holds a nothingJoined under a field.
type withNothingJoined struct {
	Hours nothingJoined `yaml:"hours"`
}

// ordered validates after its fields, and reports errOrder when a field
// had not run yet.
type ordered struct {
	Hours  hours      `yaml:"hours"`
	Backup *seenHours `yaml:"backup"`
}

func (o ordered) Validate() error {
	if o.Backup != nil && !o.Backup.seen {
		return errOrder
	}

	return errors.New("parent ran last")
}

// seenHours records that its Validate ran.
type seenHours struct {
	Hours `yaml:",inline"`

	seen bool
}

func (h *seenHours) Validate() error {
	h.seen = true

	return h.Hours.Validate()
}

// sharedParent validates after its field, which an alias can make the same
// pointer as the field of another sharedParent, and reports that it ran.
type sharedParent struct {
	X *item `yaml:"x"`
}

func (sharedParent) Validate() error {
	return errors.New("parent ran")
}

// chain holds two links to the node before it.
type chain struct {
	A *chain `yaml:"a"`
	B *chain `yaml:"b"`
}

// ring points at itself after a decode, and reports errRing from each
// Validate that runs.
type ring struct {
	Name string `yaml:"name"`
	Next *ring  `yaml:"next"`
}

func (r *ring) Validate() error {
	return errRing
}

// mesh links to other meshes, and holds a port.
type mesh struct {
	Next []*mesh `yaml:"next"`
	Port *port   `yaml:"port"`
}

// requireValidation requires err to have the message want, and to be nil
// when want is empty.
func requireValidation(t *testing.T, err error, want string) {
	t.Helper()

	if want == "" {
		require.NoError(t, err)

		return
	}

	require.EqualError(t, err, want)
}

// validationTexts returns the message of each problem that err heads, or
// the message of err when it heads none.
func validationTexts(err error) []string {
	if texts := errorTexts(yamltest.ProblemsOf(err)); texts != nil {
		return texts
	}

	return []string{err.Error()}
}

// ambiguousTexts returns the message of each binding in the tree of err
// that carries a path, and requires that no path selects one node alone.
func ambiguousTexts(t *testing.T, err error) []string {
	t.Helper()

	var texts []string

	for _, bound := range yamltest.BoundIn(err) {
		if _, ok := bound.Path(); !ok {
			continue
		}

		require.ErrorIs(t, bound.Unresolved(), niceyaml.ErrAmbiguousPath)

		texts = append(texts, bound.Error())
	}

	return texts
}

// meshChain returns n0 of the meshes n0 to nk. Each mesh links to the next
// one twice, and nk links back to n0 and holds the port last.
func meshChain(k int, last *port) *mesh {
	nodes := make([]*mesh, k+1)
	for i := range nodes {
		nodes[i] = &mesh{}
	}

	for i := range k {
		nodes[i].Next = []*mesh{nodes[i+1], nodes[i+1]}
	}

	nodes[k].Next = []*mesh{nodes[0]}
	nodes[k].Port = last

	return nodes[0]
}

// mapMesh is a node of a graph that links to other nodes through a map,
// and holds a port that validates itself.
type mapMesh struct {
	Next map[string]*mapMesh `yaml:"next"`
	Port *port               `yaml:"port"`
}

// mapMeshChain returns n0 of the meshes n0 to nk. Each mesh links to the
// next one under the keys a and b, and nk links back to n0 and holds the
// port last.
func mapMeshChain(k int, last *port) *mapMesh {
	nodes := make([]*mapMesh, k+1)
	for i := range nodes {
		nodes[i] = &mapMesh{}
	}

	for i := range k {
		nodes[i].Next = map[string]*mapMesh{"a": nodes[i+1], "b": nodes[i+1]}
	}

	nodes[k].Next = map[string]*mapMesh{"a": nodes[0]}
	nodes[k].Port = last

	return nodes[0]
}

// loop is a list of stops that fails.
type loop []*stop

func (loop) Validate() error {
	return errLoop
}

// stop leads back to a loop.
type stop struct {
	Back loop `yaml:"back"`
}

// stops is a list of stops that reports that it ran.
type stops []*stop

func (stops) Validate() error {
	return errors.New("stops ran")
}

// cycleHead leads through a link back to itself, and holds a port it walks
// after the link.
type cycleHead struct {
	Link *cycleLink `yaml:"link"`
	Port port       `yaml:"port"`
}

// cycleLink leads back to the head of its cycle.
type cycleLink struct {
	Back *cycleHead `yaml:"back"`
}

// cycleParent holds a link of a cycle and reports that it ran.
type cycleParent struct {
	Link *cycleLink `yaml:"link"`
}

func (cycleParent) Validate() error {
	return errors.New("parent ran")
}

// port is a scalar that validates itself.
type port int

func (p port) Validate() error {
	if p < 0 || p > 65535 {
		return fmt.Errorf("port out of range")
	}

	return nil
}

// selfBase decodes itself through a second type with the same fields. Its
// port validates itself.
type selfBase struct {
	Port positive `yaml:"port"`
}

func (b *selfBase) UnmarshalYAML(unmarshal func(any) error) error {
	type plain selfBase

	return unmarshal((*plain)(b))
}

// anchorSelf decodes itself from its text through a second type with the
// same fields. Its inline field reads an anchor and shares a key with it.
type anchorSelf struct {
	Base struct {
		Port positive `yaml:"port"`
	} `yaml:",inline,alias"`
	Port int `yaml:"port"`
}

func (a *anchorSelf) UnmarshalYAML(ctx context.Context, b []byte) error {
	type plain anchorSelf

	//nolint:wrapcheck // The test reads the error as it is.
	return niceyaml.NewSourceFromString(string(b)).DecodeInto(ctx, (*plain)(a))
}

// anchorCallback has the fields of [anchorSelf] and decodes itself through a
// decode function, which reads the alias.
type anchorCallback struct {
	Base struct {
		Port positive `yaml:"port"`
	} `yaml:",inline,alias"`
	Port int `yaml:"port"`
}

func (a *anchorCallback) UnmarshalYAML(unmarshal func(any) error) error {
	type plain anchorCallback

	return unmarshal((*plain)(a))
}

// anchorCustom has the fields of [anchorSelf] and no method, so a function
// from [niceyaml.CustomUnmarshaler] decodes it.
type anchorCustom struct {
	Base struct {
		Port positive `yaml:"port"`
	} `yaml:",inline,alias"`
	Port int `yaml:"port"`
}

// anchorCallbackContext is an [anchorCallback] whose method also takes a
// context.
type anchorCallbackContext struct {
	Base struct {
		Port positive `yaml:"port"`
	} `yaml:",inline,alias"`
	Port int `yaml:"port"`
}

func (a *anchorCallbackContext) UnmarshalYAML(_ context.Context, unmarshal func(any) error) error {
	type plain anchorCallbackContext

	return unmarshal((*plain)(a))
}

// anchorCallbackEmbedded decodes itself through the method of the field that
// it embeds.
type anchorCallbackEmbedded struct {
	anchorCallback
}

// anchorBelowText decodes itself from its text. Its inner struct decodes
// itself through a decode function, which reads that text.
type anchorBelowText struct {
	Inner anchorCallback `yaml:"inner"`
}

func (a *anchorBelowText) UnmarshalYAML(ctx context.Context, b []byte) error {
	type plain anchorBelowText

	//nolint:wrapcheck // The test reads the error as it is.
	return niceyaml.NewSourceFromString(string(b)).DecodeInto(ctx, (*plain)(a))
}

// anchorReversed decodes itself through a decode function and reverses its
// elements.
type anchorReversed []anchorCallback

func (a *anchorReversed) UnmarshalYAML(unmarshal func(any) error) error {
	type plain anchorReversed

	err := unmarshal((*plain)(a))
	slices.Reverse(*a)

	return err
}

// anchorItem has the fields of [anchorCallback] and does not decode itself.
type anchorItem struct {
	Base struct {
		Port positive `yaml:"port"`
	} `yaml:",inline,alias"`
	Port int `yaml:"port"`
}

// anchorItemsReversed decodes itself through a decode function and reverses
// the elements of its slice.
type anchorItemsReversed struct {
	Items []anchorItem `yaml:"items"`
}

func (a *anchorItemsReversed) UnmarshalYAML(unmarshal func(any) error) error {
	type plain anchorItemsReversed

	err := unmarshal((*plain)(a))
	slices.Reverse(a.Items)

	return err
}

// anchorMapSwapped decodes itself through a decode function and swaps the
// entries "x" and "y" of its map.
type anchorMapSwapped struct {
	Items map[string]anchorItem `yaml:"items"`
}

func (a *anchorMapSwapped) UnmarshalYAML(unmarshal func(any) error) error {
	type plain anchorMapSwapped

	err := unmarshal((*plain)(a))
	if err != nil {
		return err
	}

	a.Items["x"], a.Items["y"] = a.Items["y"], a.Items["x"]

	return nil
}

// anchorBelowSelf decodes itself through a second type with the same
// fields. The inline field of its inner struct reads an anchor and shares a
// key with that struct.
type anchorBelowSelf struct {
	Inner struct {
		Base struct {
			Port positive `yaml:"port"`
		} `yaml:",inline,alias"`
		Port int `yaml:"port"`
	} `yaml:"inner"`
}

func (a *anchorBelowSelf) UnmarshalYAML(unmarshal func(any) error) error {
	type plain anchorBelowSelf

	return unmarshal((*plain)(a))
}

// positive is a scalar that requires a value greater than zero.
type positive int

func (p positive) Validate() error {
	if p <= 0 {
		return errors.New("must be positive")
	}

	return nil
}

// level is a byte-sized scalar that validates itself.
type level uint8

func (l level) Validate() error {
	if l > 5 {
		return niceyaml.NewError("level above 5")
	}

	return nil
}

// rules is a list that must not be empty.
type rules []int

func (r rules) Validate() error {
	if len(r) == 0 {
		return niceyaml.NewError("no rules")
	}

	return nil
}

// names is a map that must not be empty.
type names map[string]int

func (n names) Validate() error {
	if len(n) == 0 {
		return niceyaml.NewError("no names")
	}

	return nil
}

// anyLabels is a map of strings without an empty value. It does not hold a
// validator below it.
type anyLabels map[string]any

func (anyLabels) Validate() error {
	return nil
}

type labels map[string]string

func (l labels) Validate() error {
	for k, v := range l {
		if v == "" {
			return yamltest.ErrorAt("empty label", k)
		}
	}

	return nil
}

// tree holds trees like itself, and a port that validates itself.
type tree struct {
	Kids []tree `yaml:"kids"`
	Port port   `yaml:"port"`
}

// flag is a zero-size value that always reports itself.
type flag struct{}

func (flag) Validate() error {
	return niceyaml.NewError("flag set")
}

// spaceCtxKey keys the namespace a [spacedKey] reads from the context.
type spaceCtxKey struct{}

// spacedKey prefixes its text with the namespace the context of the decode
// holds, and panics when the context holds none.
type spacedKey string

func (k *spacedKey) UnmarshalYAML(ctx context.Context, b []byte) error {
	ns, ok := ctx.Value(spaceCtxKey{}).(string)
	if !ok {
		panic("no namespace in the context")
	}

	*k = spacedKey(ns + "/" + strings.TrimSpace(string(b)))

	return nil
}

// bytesKey holds the YAML text go-yaml hands it.
type bytesKey string

func (k *bytesKey) UnmarshalYAML(b []byte) error {
	*k = bytesKey(b)

	return nil
}

// nodeKey holds the text of the node go-yaml hands it.
type nodeKey string

func (k *nodeKey) UnmarshalYAML(node ast.Node) error {
	*k = nodeKey(node.String())

	return nil
}

// textKey holds the text that UnmarshalText gets.
type textKey string

func (k *textKey) UnmarshalText(b []byte) error {
	*k = textKey(b)

	return nil
}

// onceCtxKey keys the counter an [onceKey] reads from the context.
type onceCtxKey struct{}

// onceKey decodes its text once per counter in the context, and panics
// when it decodes again.
type onceKey string

func (k *onceKey) UnmarshalYAML(ctx context.Context, b []byte) error {
	calls, ok := ctx.Value(onceCtxKey{}).(*atomic.Int32)
	if !ok || calls.Add(1) > 1 {
		panic("decoded twice")
	}

	*k = onceKey(strings.TrimSpace(string(b)))

	return nil
}

// probeCtxKey keys the [probe] a [probed] reads from the context.
type probeCtxKey struct{}

// probe runs one step for each Validate of a [probed] that holds it, in
// order, and counts the calls. A call past the last step passes. It also
// counts the Validate calls of each [probedParent] above such a value.
type probe struct {
	cancel  context.CancelFunc
	steps   []func(cancel context.CancelFunc) error
	calls   atomic.Int32
	parents atomic.Int32
}

// probed takes the [probe] of the decode context, so its Validate runs a
// step that the test chose.
type probed struct {
	probe *probe
}

func (p *probed) UnmarshalYAML(ctx context.Context, _ []byte) error {
	pr, ok := ctx.Value(probeCtxKey{}).(*probe)
	if !ok {
		return errors.New("no probe in the context")
	}

	p.probe = pr

	return nil
}

func (p probed) Validate() error {
	n := int(p.probe.calls.Add(1))
	if n > len(p.probe.steps) {
		return nil
	}

	return p.probe.steps[n-1](p.probe.cancel)
}

// probedParent holds a [probed] and counts its own Validate calls on the
// [probe] of that value.
type probedParent struct {
	Child probed `yaml:"child"`
}

func (p probedParent) Validate() error {
	p.Child.probe.parents.Add(1)

	return nil
}

// database requires a password, which a layer after the file can set.
type database struct {
	Host     string `yaml:"host"`
	Password string `yaml:"password"`
}

func (d database) Validate() error {
	if d.Password == "" {
		return yamltest.ErrorAt("password is required", "password")
	}

	return nil
}

// upstream requires a URL with an http scheme.
type upstream struct {
	URL string `yaml:"url"`
}

func (u upstream) Validate() error {
	if !strings.HasPrefix(u.URL, "http") {
		return yamltest.ErrorAt(fmt.Sprintf("url %q is not http", u.URL), "url")
	}

	return nil
}

// layeredConfig is a configuration that the layers after the file can
// change before it validates.
type layeredConfig struct {
	DB        database            `yaml:"db"`
	Backup    *database           `yaml:"backup"`
	Upstreams map[string]upstream `yaml:"upstreams"`
	Items     []upstream          `yaml:"items"`
	Ignored   database            `yaml:"-"`
	Port      port                `yaml:"port"`
}

// applyEnv sets the fields of cfg that env names, as a program sets them
// from its environment.
func applyEnv(cfg *layeredConfig, env map[string]string) {
	if password, ok := env["DB_PASSWORD"]; ok {
		cfg.DB.Password = password
	}
}

// grade is a level that a document names, and that only gradeNames
// decodes.
type grade int

// gradeHigh is the grade a document names high.
const gradeHigh grade = 3

// gradedConfig holds maps whose keys the document spells in a form that
// differs from the text of their Go values.
type gradedConfig struct {
	ByGrade  map[grade]upstream   `yaml:"by_grade"`
	ByWeight map[float64]upstream `yaml:"by_weight"`
	ByAny    map[any]upstream     `yaml:"by_any"`
}

// pool decodes its upstreams from the upstreams key under spec, a place no
// tag names. It tags the field `-`, so a decode leaves the field to its
// Validate, which walks the upstreams and puts them under that key.
type pool struct {
	Upstreams []upstream `yaml:"-"`
}

func (p *pool) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Spec struct {
			Upstreams []upstream `yaml:"upstreams"`
		} `yaml:"spec"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	p.Upstreams = raw.Spec.Upstreams

	return nil
}

func (p *pool) Validate() error {
	err := niceyaml.SelfValidateValue(context.Background(), p.Upstreams)

	//nolint:wrapcheck // The decode places the error as it is.
	return niceyaml.Rebase(err, paths.Current().Child("spec", "upstreams"))
}

// server holds values that validate themselves, and decodes field by
// field.
type server struct {
	Host  string `yaml:"host"`
	Port  port   `yaml:"port"`
	Hours hours  `yaml:"hours"`
	Limit signed `yaml:"limit"`
}

// defaultedServer is a server that sets a default port and then decodes
// its fields, as a type that declares its defaults does.
type defaultedServer server

func (s *defaultedServer) UnmarshalYAML(unmarshal func(any) error) error {
	type plain defaultedServer

	*s = defaultedServer{Port: 8080}

	return unmarshal((*plain)(s))
}

// rewalkedServer is a defaultedServer whose Validate walks its own fields,
// which a decode walks too, so each of their errors reports twice.
type rewalkedServer server

func (s *rewalkedServer) UnmarshalYAML(unmarshal func(any) error) error {
	type plain rewalkedServer

	*s = rewalkedServer{Port: 8080}

	return unmarshal((*plain)(s))
}

func (s rewalkedServer) Validate() error {
	//nolint:wrapcheck // The decode places the error as it is.
	return niceyaml.SelfValidateValue(context.Background(), server(s))
}

// fleet holds servers under a name, and decodes field by field.
type fleet struct {
	Name    string   `yaml:"name"`
	Servers []server `yaml:"servers"`
}

// defaultedFleet is a fleet that sets a default name and then decodes its
// fields.
type defaultedFleet fleet

func (f *defaultedFleet) UnmarshalYAML(unmarshal func(any) error) error {
	type plain defaultedFleet

	*f = defaultedFleet{Name: "main"}

	return unmarshal((*plain)(f))
}

// growingFleet is a fleet that decodes its fields and then adds a server
// the document does not hold.
type growingFleet fleet

func (f *growingFleet) UnmarshalYAML(unmarshal func(any) error) error {
	type plain growingFleet

	err := unmarshal((*plain)(f))
	if err != nil {
		return err
	}

	f.Servers = append(f.Servers, server{Host: "spare", Port: 70000})

	return nil
}

// reversedFleet is a fleet that decodes its fields and then reverses its
// servers, so each index names another server of the document.
type reversedFleet fleet

func (f *reversedFleet) UnmarshalYAML(unmarshal func(any) error) error {
	type plain reversedFleet

	err := unmarshal((*plain)(f))
	if err != nil {
		return err
	}

	slices.Reverse(f.Servers)

	return nil
}

// nodeSpec decodes its hours and keeps a syntax tree beside them, which
// holds a value that reports any walk that reaches it.
type nodeSpec struct {
	Node  ast.Node `yaml:"node"`
	Hours hours    `yaml:"hours"`
}

func (s *nodeSpec) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Hours hours `yaml:"hours"`
	}

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	s.Hours = raw.Hours
	s.Node = &ast.MappingNode{Values: []*ast.MappingValueNode{{Value: walkedNode{}}}}

	return nil
}

// hostPort parses itself from the text "host:port", so the document holds
// a scalar where its fields name keys. It requires a port.
type hostPort struct {
	Host string `yaml:"host"`
	Port port   `yaml:"port"`
}

func (a *hostPort) UnmarshalText(text []byte) error {
	host, portText, ok := strings.Cut(string(text), ":")
	if !ok {
		return errors.New("want host:port")
	}

	n, err := strconv.Atoi(portText)
	if err != nil {
		return fmt.Errorf("port: %w", err)
	}

	a.Host, a.Port = host, port(n)

	return nil
}

func (a hostPort) Validate() error {
	if a.Port < 1 {
		return yamltest.ErrorAt("port must be at least 1", "port")
	}

	return nil
}

// hostPorts parses a list of hostPort values from one text, with a comma
// between them.
type hostPorts struct {
	Addrs []hostPort `yaml:"addrs"`
}

func (h *hostPorts) UnmarshalText(text []byte) error {
	for part := range strings.SplitSeq(string(text), ",") {
		var addr hostPort

		err := addr.UnmarshalText([]byte(part))
		if err != nil {
			return err
		}

		h.Addrs = append(h.Addrs, addr)
	}

	return nil
}

// sortedLimits decodes a list and sorts it, so its indexes are not those
// of the document.
type sortedLimits []signed

func (s *sortedLimits) UnmarshalYAML(unmarshal func(any) error) error {
	var raw []signed

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	slices.SortFunc(raw, func(a, b signed) int { return cmp.Compare(a.N, b.N) })

	*s = raw

	return nil
}

// leadingLimits decodes a list behind a limit the document does not hold,
// so the list holds one element more than the document.
type leadingLimits []signed

func (l *leadingLimits) UnmarshalYAML(unmarshal func(any) error) error {
	var raw []signed

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	*l = append(leadingLimits{{N: 1}}, raw...)

	return nil
}

// swappedLimits decodes two limits and swaps them.
type swappedLimits [2]signed

func (s *swappedLimits) UnmarshalYAML(unmarshal func(any) error) error {
	var raw [2]signed

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	s[0], s[1] = raw[1], raw[0]

	return nil
}

// serversByHost decodes a list of servers into a map that keys each by its
// host.
type serversByHost map[string]server

func (m *serversByHost) UnmarshalYAML(unmarshal func(any) error) error {
	var raw []server

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	*m = serversByHost{}
	for _, s := range raw {
		(*m)[s.Host] = s
	}

	return nil
}

// firstByID decodes the first map of a sequence of maps.
type firstByID map[int]item

func (m *firstByID) UnmarshalYAML(unmarshal func(any) error) error {
	var raw []map[int]item

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	*m = raw[0]

	return nil
}

// limit is an entry of [checkedLimits].
type limit struct {
	N int `yaml:"n"`
}

// checkedLimits decodes two limits from a sequence into a map whose keys
// share a path, as [limitsByAny] does. Its check names an entry by its
// decoded key.
type checkedLimits map[any]limit

func (m *checkedLimits) UnmarshalYAML(unmarshal func(any) error) error {
	var raw [2]limit

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	*m = checkedLimits{1: raw[0], "1": raw[1]}

	return nil
}

func (m checkedLimits) Validate() error {
	if m["1"].N < 0 {
		return niceyaml.NewError("negative string-one", niceyaml.AtData("1", "n"))
	}

	return nil
}

// portName is an entry of [checkedPorts].
type portName struct {
	Name string `yaml:"name"`
}

// checkedPorts decodes itself through a plain copy of its type. Its check
// names an entry by its decoded key.
type checkedPorts map[int]portName

func (m *checkedPorts) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal((*map[int]portName)(m))
}

func (m checkedPorts) Validate() error {
	for k, p := range m {
		if p.Name == "" {
			return niceyaml.NewError("name is empty", niceyaml.AtData(strconv.Itoa(k), "name"))
		}
	}

	return nil
}

// rebasedPorts checks the entries of its map in the parent. Each error
// names the entry by its decoded key, below the map that a
// [niceyaml.Rebase] names as base. With byKey set, the base names the
// entry too, by its decoded key.
type rebasedPorts struct {
	Ports map[int]portName `yaml:"ports"`
	byKey bool
}

func (c rebasedPorts) Validate() error {
	var errs []error

	for k, p := range c.Ports {
		if p.Name != "" {
			continue
		}

		if c.byKey {
			errs = append(errs, niceyaml.Rebase(niceyaml.NewError("name is empty", niceyaml.AtData("name")),
				paths.Current().Child("ports", strconv.Itoa(k))))

			continue
		}

		errs = append(errs,
			niceyaml.Rebase(niceyaml.NewError("name is empty", niceyaml.AtData(strconv.Itoa(k), "name")),
				paths.Current().Child("ports")),
			niceyaml.Rebase(niceyaml.NewError("port is empty", niceyaml.AtData(strconv.Itoa(k))),
				paths.Current().Child("ports")),
		)
	}

	return errors.Join(errs...)
}

// rebasedItems checks the entries of the maps of its list in the parent.
// Each error names the entry by its decoded key, below the element that a
// [niceyaml.Rebase] names as base.
type rebasedItems struct {
	Items []map[int]string `yaml:"items"`
}

func (c rebasedItems) Validate() error {
	var errs []error

	for i, m := range c.Items {
		for k, v := range m {
			if v == "" {
				errs = append(
					errs,
					niceyaml.Rebase(niceyaml.NewError("item is empty", niceyaml.AtData(strconv.Itoa(k))),
						paths.Current().Child("items").Index(i)),
				)
			}
		}
	}

	return errors.Join(errs...)
}

// wildItems names a member of each element of its list, below a
// [niceyaml.Rebase] whose base selects every element.
type wildItems struct {
	Items []portName `yaml:"items"`
}

func (wildItems) Validate() error {
	//nolint:wrapcheck // The walk places the error as the check returns it.
	return niceyaml.Rebase(niceyaml.NewError("wild", niceyaml.AtData("name")),
		paths.Current().Child("items").IndexAll())
}

// checkedKey is a map key that checks itself.
type checkedKey int

func (k checkedKey) Validate() error {
	if k == 16 {
		return errors.New("bad key")
	}

	return nil
}

// limitsByAny decodes two limits into a map whose keys share a path.
type limitsByAny map[any]signed

func (m *limitsByAny) UnmarshalYAML(unmarshal func(any) error) error {
	var raw [2]signed

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	*m = limitsByAny{1: raw[0], "1": raw[1]}

	return nil
}

// bucket is the one kind of store a document names, and requires a name.
type bucket struct {
	Type  string `yaml:"type"`
	Name  string `yaml:"name"`
	Limit signed `yaml:"limit"`
}

func (b bucket) Validate() error {
	if b.Name == "" {
		return yamltest.ErrorAt("name is required", "name")
	}

	return nil
}

// decodeStore decodes the store a mapping holds, by the type its type key
// names.
func decodeStore(unmarshal func(any) error) (any, error) {
	var head struct {
		Type string `yaml:"type"`
	}

	err := unmarshal(&head)
	if err != nil {
		return nil, err
	}

	if head.Type != "bucket" {
		return nil, fmt.Errorf("unknown store type %q", head.Type)
	}

	var b bucket

	err = unmarshal(&b)
	if err != nil {
		return nil, err
	}

	return b, nil
}

// storeBox holds the store its mapping names in a field with no tag. So a
// decode looks for the store under a key the mapping does not hold.
type storeBox struct {
	Store any
}

func (b *storeBox) UnmarshalYAML(unmarshal func(any) error) error {
	store, err := decodeStore(unmarshal)
	b.Store = store

	return err
}

// inlineStoreBox holds its store in a field tagged inline, so a decode
// reads the store from the mapping of the box.
type inlineStoreBox struct {
	Store any `yaml:",inline"`
}

func (b *inlineStoreBox) UnmarshalYAML(unmarshal func(any) error) error {
	store, err := decodeStore(unmarshal)
	b.Store = store

	return err
}

// skippedStoreBox holds its store in a field tagged `-`, so a decode
// leaves the store to its Validate, which validates the store with
// [niceyaml.SelfValidateValue].
type skippedStoreBox struct {
	Store any `yaml:"-"`
}

func (b *skippedStoreBox) UnmarshalYAML(unmarshal func(any) error) error {
	store, err := decodeStore(unmarshal)
	b.Store = store

	return err
}

func (b skippedStoreBox) Validate() error {
	//nolint:wrapcheck // The decode places the error as it is.
	return niceyaml.SelfValidateValue(context.Background(), b.Store)
}

// lazyServer decodes its name from a scalar and leaves its server unset.
type lazyServer struct {
	Name   string   `yaml:"name"`
	Server database `yaml:"server"`
}

func (l *lazyServer) UnmarshalYAML(unmarshal func(any) error) error {
	return unmarshal(&l.Name)
}

// rangeHours parses hours from the text "open-close", and reports them
// with a summary, a detail, and an error at a path from the root.
type rangeHours struct {
	Open  string `yaml:"open"`
	Close string `yaml:"close"`
}

func (r *rangeHours) UnmarshalText(text []byte) error {
	r.Open, r.Close, _ = strings.Cut(string(text), "-")

	return nil
}

func (r rangeHours) Validate() error {
	if r.Close >= r.Open {
		return nil
	}

	return niceyaml.NewSummary("invalid hours",
		yamltest.ErrorAt("opens late", "open"),
		niceyaml.NewError("closes early", niceyaml.WithDetails(
			yamltest.ErrorAt("closes here", "close"),
		)),
		niceyaml.NewError("see the label", niceyaml.AtPath(paths.Doc().Child("label"))),
	)
}

// sharedKeys parses a rangeHours and a limit from one text, with a comma
// between them, and holds them under keys that share a path. A decode
// skips the field, and the Validate of sharedKeys walks it.
type sharedKeys struct {
	ByKey map[any]any `yaml:"-"`
}

func (s *sharedKeys) UnmarshalText(text []byte) error {
	first, second, _ := strings.Cut(string(text), ",")

	var h rangeHours

	err := h.UnmarshalText([]byte(first))
	if err != nil {
		return err
	}

	n, err := strconv.Atoi(second)
	if err != nil {
		return fmt.Errorf("limit: %w", err)
	}

	s.ByKey = map[any]any{1: h, "1": signed{N: n}}

	return nil
}

func (s sharedKeys) Validate() error {
	//nolint:wrapcheck // The decode places the error as it is.
	return niceyaml.SelfValidateValue(context.Background(), s.ByKey)
}

// sharedKeysList decodes a list of sharedKeys, as a list that decodes
// itself.
type sharedKeysList []sharedKeys

func (l *sharedKeysList) UnmarshalYAML(unmarshal func(any) error) error {
	var raw []sharedKeys

	err := unmarshal(&raw)
	if err != nil {
		return err
	}

	*l = raw

	return nil
}

// TestValidator_DirectCall calls the Check method of every validator the
// library ships. Every one of them returns its errors bound at the Node
// that Check got, as [niceyaml.Node.Validate] returns them. A validator of
// a type of its own can still return its errors as it wrote them.
func TestValidator_DirectCall(t *testing.T) {
	t.Parallel()

	itemPath := paths.Doc().Child("items").Index(1)

	// A rule of a type of its own that leaves its error unbound, as
	// [niceyaml.Validator] allows.
	rule := &fieldValidator{
		err: yamltest.ErrorAt("reserved name", "name"),
	}

	nameSchema := schema.MustCompile([]byte(`{
		"type": "object",
		"properties": {"name": {"not": {"const": "admin"}}}
	}`))
	reg := schema.NewRegistry(schema.WithResolvers(nameSchema))

	input := stringtest.Input(`
		name: admin
		items:
		  - name: soup
		  - name: admin
	`)

	tcs := map[string]struct {
		v niceyaml.Validator
		// The Node the validator runs on.
		path paths.Path
		// The message of the error that a direct call to Check and
		// Node.Validate both return.
		want string
	}{
		"Schema": {
			v:    nameSchema,
			path: itemPath,
			want: "c.yaml:4:11: $.items[1].name: should not validate against the schema",
		},
		"Registry refuses a scoped Node": {
			v:    reg,
			path: itemPath,
			want: "c.yaml: registry needs a whole document: node is not the root of its document: $.items[1]",
		},
		"Registry at the root": {
			v:    reg,
			path: paths.Doc(),
			want: "c.yaml:1:7: $.name: should not validate against the schema",
		},
		"ValidatorFunc": {
			v:    niceyaml.ValidatorFunc(rule.Check),
			path: itemPath,
			want: "c.yaml:4:11: $.items[1].name: reserved name",
		},
		"MultiValidator": {
			v:    niceyaml.MultiValidator(rule, nameSchema),
			path: itemPath,
			want: stringtest.JoinLF(
				"c.yaml:4:11: $.items[1].name: reserved name",
				"c.yaml:4:11: $.items[1].name: should not validate against the schema",
			),
		},
		"ChainValidator": {
			v:    niceyaml.ChainValidator(rule, nameSchema),
			path: itemPath,
			want: "c.yaml:4:11: $.items[1].name: reserved name",
		},
		"SkipEmpty": {
			v:    niceyaml.SkipEmpty(rule),
			path: itemPath,
			want: "c.yaml:4:11: $.items[1].name: reserved name",
		},
		"Each": {
			v:    niceyaml.Each(paths.Current().Child("items").IndexAll(), rule),
			path: paths.Doc(),
			want: stringtest.JoinLF(
				"c.yaml:3:11: $.items[0].name: reserved name",
				"c.yaml:4:11: $.items[1].name: reserved name",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, input, niceyaml.WithName("c.yaml"))
			node := yamltest.At(t, doc, tc.path)

			got := tc.v.Check(t.Context(), node)
			require.EqualError(t, got, tc.want)
			require.EqualError(t, node.Validate(t.Context(), tc.v), tc.want)

			// The result is bound already, so a Node that binds it again
			// returns it as it is, from the root as from the Node itself.
			assert.Same(t, got, node.Bind(got))
			assert.Same(t, got, doc.Bind(got))
		})
	}

	t.Run("a type of its own returns its error as it wrote it", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, input, niceyaml.WithName("c.yaml"))
		node := yamltest.At(t, doc, itemPath)

		require.Same(t, rule.err, rule.Check(t.Context(), node))
		require.EqualError(
			t,
			node.Validate(t.Context(), rule),
			"c.yaml:4:11: $.items[1].name: reserved name",
		)
	})

	// Node.Bind places a warning and keeps it in its result. A
	// ValidatorFunc around the same body hands the warning to the
	// collector.
	t.Run("a type of its own that binds its result returns its warnings", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, input, niceyaml.WithName("c.yaml"))
		node := yamltest.At(t, doc, itemPath)

		old := &bindingValidator{
			err: niceyaml.NewWarning("old name", niceyaml.AtPath(paths.Current().Child("name"))),
		}
		want := "c.yaml:4:11: warning: $.items[1].name: old name"

		warnings := niceyaml.NewWarnings()

		require.EqualError(t, old.Check(warnings.Context(t.Context()), node), want)
		require.NoError(t, warnings.Err())

		require.NoError(t, niceyaml.ValidatorFunc(old.Check).Check(warnings.Context(t.Context()), node))
		require.EqualError(t, warnings.Err(), want)
	})
}

// bindingValidator returns its error for every Node, bound at the Node. It
// is a validator of a type of its own that binds in Check.
type bindingValidator struct {
	err error
}

func (v *bindingValidator) Check(_ context.Context, n *niceyaml.Node) error {
	return n.Bind(v.err) //nolint:wrapcheck // The test inspects the error as it is.
}

// negativePrice rejects a price less than zero. It is a validator of a
// type of its own, with a body a [niceyaml.ValidatorFunc] can hold as it
// is.
type negativePrice struct{}

func (negativePrice) Check(ctx context.Context, n *niceyaml.Node) error {
	pricePath := paths.Current().Child("price")

	node, err := n.At(pricePath)
	if err != nil {
		return err //nolint:wrapcheck // The test inspects the error as it is.
	}

	price, err := node.Decode[int](ctx)
	if err != nil {
		return err
	}

	if price < 0 {
		return niceyaml.NewError("negative price", niceyaml.AtPath(pricePath))
	}

	return nil
}

func TestValidatorFunc_Check(t *testing.T) {
	t.Parallel()

	doc := yamltest.FirstDocument(t, stringtest.Input(`
		price: 5
		items:
		  - price: 1
		  - price: -2
	`), niceyaml.WithName("menu.yaml"))

	other := yamltest.FirstDocument(t, stringtest.LinesLF("# other", "price: 0"), niceyaml.WithName("other.yaml"))

	item := yamltest.At(t, doc, paths.Current().Child("items").Index(1))
	negative := yamltest.ErrorAt("negative price", "price")

	var (
		nilError       *niceyaml.Error
		nilSourceError *niceyaml.SourceError
	)

	tcs := map[string]struct {
		// The error the function returns, and the node it runs on, or none
		// for doc.
		returns error
		node    *niceyaml.Node
		// The message of the bound error, or none for no error.
		want string
		// Whether the function bound the error itself.
		bound bool
	}{
		"an unbound error binds through the node": {
			returns: negative,
			want:    "menu.yaml:1:8: $.price: negative price",
		},
		"a scoped node puts its path in front": {
			returns: negative,
			node:    item,
			want:    "menu.yaml:4:12: $.items[1].price: negative price",
		},
		"an error with no location names the source": {
			returns: errNameRequired,
			want:    "menu.yaml: name is required",
		},
		"an error bound through another node stays as it is": {
			returns: item.Bind(negative),
			want:    "menu.yaml:4:12: $.items[1].price: negative price",
			bound:   true,
		},
		"an error bound to another source stays as it is": {
			returns: other.Bind(negative),
			want:    "other.yaml:2:8: $.price: negative price",
			bound:   true,
		},
		"no error is no error":                  {},
		"a nil Error pointer is no error":       {returns: nilError},
		"a nil SourceError pointer is no error": {returns: nilSourceError},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := cmp.Or(tc.node, doc)
			validator := rejectingValidator(tc.returns)

			// A direct call returns what Node.Validate returns, which is
			// the failure bound at the Node, and nil for a pass.
			got := validator.Check(t.Context(), node)
			err := node.Validate(t.Context(), validator)

			if tc.want == "" {
				require.NoError(t, got)
				require.NoError(t, err)

				return
			}

			require.EqualError(t, got, tc.want)
			require.EqualError(t, err, tc.want)
			assert.Equal(t, niceyaml.FormatError(err), niceyaml.FormatError(got))

			bound := yamltest.RequireSourceError(t, got)

			if tc.bound {
				assert.Same(t, tc.returns, got)

				return
			}

			assert.Same(t, node, yamltest.BoundNode(t, bound))
		})
	}

	t.Run("hands its warnings to the collector and returns its errors", func(t *testing.T) {
		t.Parallel()

		old := niceyaml.NewWarning("old price", niceyaml.AtPath(paths.Current().Child("price")))

		tcs := map[string]struct {
			returns error
			// The message of the error that Check returns, or none for a
			// pass.
			want string
		}{
			"warnings alone pass": {
				returns: old,
			},
			"a warning beside an error": {
				returns: errors.Join(negative, old),
				want:    "menu.yaml:4:12: $.items[1].price: negative price",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				warnings := niceyaml.NewWarnings()

				got := rejectingValidator(tc.returns).Check(warnings.Context(t.Context()), item)
				if tc.want == "" {
					require.NoError(t, got)
				} else {
					require.EqualError(t, got, tc.want)
					require.NotErrorIs(t, got, old)
				}

				assert.Equal(t, "menu.yaml:4:12: warning: $.items[1].price: old price", warnings.Err().Error())
			})
		}
	})

	t.Run("binds what the same body returns as the method of a type", func(t *testing.T) {
		t.Parallel()

		method := negativePrice{}
		fn := niceyaml.ValidatorFunc(method.Check)

		tcs := map[string]struct {
			node *niceyaml.Node
		}{
			"a value the rule accepts":     {node: doc},
			"a value the rule rejects":     {node: item},
			"a value that does not decode": {node: yamltest.FirstDocument(t, "price: high\n")},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				want := tc.node.Validate(t.Context(), method)

				for _, got := range []error{
					fn.Check(t.Context(), tc.node),
					tc.node.Validate(t.Context(), fn),
					tc.node.Bind(method.Check(t.Context(), tc.node)),
				} {
					if want == nil {
						require.NoError(t, got)

						continue
					}

					require.EqualError(t, got, want.Error())
					assert.Equal(t, niceyaml.FormatError(want), niceyaml.FormatError(got))
				}
			})
		}
	})

	t.Run("a validator that runs another on each element reports the element", func(t *testing.T) {
		t.Parallel()

		perItem := niceyaml.ValidatorFunc(negativePrice{}.Check)
		want := "menu.yaml:4:12: $.items[1].price: negative price"

		tcs := map[string]struct {
			// Runs perItem on one element.
			run func(ctx context.Context, it *niceyaml.Node) error
		}{
			"through the Validate method of the element": {
				run: func(ctx context.Context, it *niceyaml.Node) error {
					return it.Validate(ctx, perItem)
				},
			},
			"through a direct call to Check": {
				run: perItem.Check,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				each := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
					items, err := n.Nodes(paths.Current().Child("items").IndexAll())
					if err != nil {
						return err //nolint:wrapcheck // The test inspects the error as it is.
					}

					for _, it := range items {
						err := tc.run(ctx, it)
						if err != nil {
							return err
						}
					}

					return nil
				})

				require.EqualError(t, doc.Validate(t.Context(), each), want)
				require.EqualError(t, each.Check(t.Context(), doc), want)

				_, err := doc.Decode[map[string]any](t.Context(), niceyaml.WithValidator(each))
				require.EqualError(t, err, want)
			})
		}
	})

	t.Run("a validator that checks another document names that document", func(t *testing.T) {
		t.Parallel()

		zero := rejectingValidator(yamltest.ErrorAt("no price", "price"))
		include := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
			return other.Validate(ctx, zero)
		})

		require.EqualError(t, doc.Validate(t.Context(), include), "other.yaml:2:8: $.price: no price")
	})

	t.Run("context a wrapper adds stands in front of the position", func(t *testing.T) {
		t.Parallel()

		inner := rejectingValidator(negative)

		tcs := map[string]struct {
			// Runs inner on the Node.
			run func(ctx context.Context, n *niceyaml.Node) error
		}{
			"around the result of Node.Validate": {
				run: func(ctx context.Context, n *niceyaml.Node) error {
					return n.Validate(ctx, inner)
				},
			},
			"around the result of a direct call to Check": {
				run: inner.Check,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				wrapped := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
					return fmt.Errorf("menu check: %w", tc.run(ctx, n))
				})

				err := doc.Validate(t.Context(), wrapped)
				require.EqualError(t, err, "menu check: menu.yaml:1:8: $.price: negative price")

				bound := yamltest.RequireSourceError(t, err)
				assert.Same(t, doc, yamltest.BoundNode(t, bound))
			})
		}
	})

	t.Run("context a wrapper adds in a join stands behind the path", func(t *testing.T) {
		t.Parallel()

		inner := rejectingValidator(negative)
		want := stringtest.JoinLF(
			"menu.yaml:3:12: $.items[0].price: item 0: negative price",
			"menu.yaml:4:12: $.items[1].price: item 1: negative price",
		)

		tcs := map[string]struct {
			// Runs inner on one element.
			run func(ctx context.Context, it *niceyaml.Node) error
		}{
			"around the result of Node.Validate": {
				run: func(ctx context.Context, it *niceyaml.Node) error {
					return it.Validate(ctx, inner)
				},
			},
			"around the result of a direct call to Check": {
				run: inner.Check,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				joined := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
					items, err := n.Nodes(paths.Current().Child("items").IndexAll())
					if err != nil {
						return err //nolint:wrapcheck // The test inspects the error as it is.
					}

					var errs []error

					for i, it := range items {
						errs = append(errs, fmt.Errorf("item %d: %w", i, tc.run(ctx, it)))
					}

					return errors.Join(errs...)
				})

				require.EqualError(t, doc.Validate(t.Context(), joined), want)
				require.EqualError(t, joined.Check(t.Context(), doc), want)
			})
		}
	})
}

func TestNoValidator(t *testing.T) {
	t.Parallel()

	docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(stringtest.LinesLF(
		"name: test",
		"---",
		"name: [",
	), niceyaml.WithName("f.yaml")), 2)
	require.NoError(t, docs[0].Err())
	require.EqualError(t, docs[1].Err(), "f.yaml:3:7: sequence end token ']' not found")

	t.Run("passes every Node of a document that parsed", func(t *testing.T) {
		t.Parallel()

		name := yamltest.At(t, docs[0], paths.Current().Child("name"))
		empty := yamltest.FirstDocument(t, "")

		for _, n := range []*niceyaml.Node{docs[0], name, empty} {
			require.NoError(t, niceyaml.NoValidator().Check(t.Context(), n))
			require.NoError(t, n.Validate(t.Context(), niceyaml.NoValidator()))
		}
	})

	t.Run("returns the error of a document that did not parse", func(t *testing.T) {
		t.Parallel()

		assert.Same(t, docs[1].Err(), niceyaml.NoValidator().Check(t.Context(), docs[1]))
	})

	t.Run("passes inside each combinator", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]niceyaml.Validator{
			"MultiValidator": niceyaml.MultiValidator(niceyaml.NoValidator(), niceyaml.NoValidator()),
			"ChainValidator": niceyaml.ChainValidator(niceyaml.NoValidator()),
			"SkipEmpty":      niceyaml.SkipEmpty(niceyaml.NoValidator()),
			"Each":           niceyaml.Each(paths.Current().ChildAll(), niceyaml.NoValidator()),
		}

		for name, v := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				require.NoError(t, docs[0].Validate(t.Context(), v))
			})
		}
	})

	t.Run("a program compares a Validator with it", func(t *testing.T) {
		t.Parallel()

		// The comparison of two interface values panics when both hold a
		// func, so it runs here as a program writes it.
		off := func(v niceyaml.Validator) bool { return v == niceyaml.NoValidator() }

		assert.True(t, off(niceyaml.NoValidator()))
		assert.False(t, off(typedNilValidator()))
		assert.False(t, off(&fieldValidator{}))
	})
}

// nilValidators returns each value that a function of the package rejects
// as a nil [niceyaml.Validator], under the name of its kind.
func nilValidators() map[string]niceyaml.Validator {
	return map[string]niceyaml.Validator{
		"nil interface": nil,
		"nil pointer":   (*fieldValidator)(nil),
		"nil func":      niceyaml.ValidatorFunc(nil),
	}
}

func TestMultiValidator(t *testing.T) {
	t.Parallel()

	errB := errors.New("bad b")
	errC := errors.New("bad c")

	badB := rejectingValidator(niceyaml.Invalid(errB, niceyaml.AtPath(paths.Current().Child("a", "b"))))
	badC := niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
		// A validator that binds its own error, as [niceyaml.Validator]
		// allows.
		return n.Bind(niceyaml.Invalid(errC, niceyaml.AtPath(paths.Current().Child("a", "c"))))
	})
	// A validator of a type of its own that leaves its error unbound.
	unboundB := &fieldValidator{err: niceyaml.Invalid(errB, niceyaml.AtPath(paths.Current().Child("a", "b")))}
	passing := passingValidator()
	input := stringtest.LinesLF(
		"a:",
		"  b: 1",
		"  c: 2",
	)
	dd := yamltest.FirstDocument(t, input)
	// The same document under a file path.
	doc := yamltest.FirstDocumentWithPath(t, input, "x.yaml")

	t.Run("runs every validator and reports every failure in order", func(t *testing.T) {
		t.Parallel()

		var order []string

		multi := niceyaml.MultiValidator(
			recordingValidator(&order, "first"),
			badB,
			recordingValidator(&order, "second"),
			badC,
		)

		err := dd.Validate(t.Context(), multi)
		require.ErrorIs(t, err, errB)
		require.ErrorIs(t, err, errC)
		assert.Equal(t, []string{"first", "second"}, order)

		var got []string

		for _, b := range yamltest.BoundIn(err) {
			if rng, ok := b.Range(); ok {
				got = append(got, rng.Start.String()+" "+b.Message())
			}
		}

		assert.Equal(t, []string{"1:5 bad b", "2:5 bad c"}, got)
	})

	t.Run("renders as one tree", func(t *testing.T) {
		t.Parallel()

		err := dd.Validate(t.Context(), niceyaml.MultiValidator(badB, badC))
		require.Error(t, err)

		assert.Equal(t, stringtest.JoinLF(
			"|-- 2:6: $.a.b: bad b",
			"`-- 3:6: $.a.c: bad c",
		), report(err))
	})

	t.Run("no failure is no error", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, dd.Validate(t.Context(), niceyaml.MultiValidator(passing, passing)))
		require.NoError(t, dd.Validate(t.Context(), niceyaml.MultiValidator()))

		// A typed nil pointer does not report a failure, the same as from
		// a validator given alone.
		typedNil := typedNilValidator()

		require.NoError(t, dd.Validate(t.Context(), typedNil))
		require.NoError(t, dd.Validate(t.Context(), niceyaml.MultiValidator(typedNil, passing)))
	})

	t.Run("panics for a nil validator", func(t *testing.T) {
		t.Parallel()

		for name, v := range nilValidators() {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t, "niceyaml.MultiValidator: validator at index 0 is nil", func() {
					niceyaml.MultiValidator(v)
				})
				assert.PanicsWithValue(t, "niceyaml.MultiValidator: validator at index 1 is nil", func() {
					niceyaml.MultiValidator(badB, v, nil)
				})
			})
		}
	})

	t.Run("keeps its validators when the caller edits the slice", func(t *testing.T) {
		t.Parallel()

		vs := []niceyaml.Validator{badB}
		multi := niceyaml.MultiValidator(vs...)
		vs[0] = passing

		err := dd.Validate(t.Context(), multi)
		require.ErrorIs(t, err, errB)
	})

	t.Run("WithValidator carries it to a decode", func(t *testing.T) {
		t.Parallel()

		multi := niceyaml.WithValidator(niceyaml.MultiValidator(badB, badC))

		_, err := dd.Decode[map[string]any](t.Context(), multi)
		require.ErrorIs(t, err, errB)
		require.ErrorIs(t, err, errC)
	})

	t.Run("each line of the message carries its source and position", func(t *testing.T) {
		t.Parallel()

		want := stringtest.JoinLF(
			"x.yaml:2:6: $.a.b: bad b",
			"x.yaml:3:6: $.a.c: bad c",
		)

		tcs := map[string]struct {
			first niceyaml.Validator
		}{
			"a ValidatorFunc whose function leaves its error unbound": {first: badB},
			"a type of its own that leaves its error unbound":         {first: unboundB},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				multi := niceyaml.MultiValidator(tc.first, badC)

				require.EqualError(t, doc.Validate(t.Context(), multi), want)

				// A direct call binds each failure too, the one that its
				// validator left unbound as the one that badC bound.
				require.EqualError(t, multi.Check(t.Context(), doc), want)

				// The failures read in the order of their positions,
				// whatever the order of their validators.
				reversed := niceyaml.MultiValidator(badC, tc.first)

				require.EqualError(t, doc.Validate(t.Context(), reversed), want)
				require.EqualError(t, reversed.Check(t.Context(), doc), want)
			})
		}
	})

	// Each level returns a binding of a join that holds the binding of the
	// level below. A run whose time doubles with each level does not
	// finish at this depth.
	t.Run("a deep nest of MultiValidators reports the failure of every level", func(t *testing.T) {
		t.Parallel()

		const depth = 64

		var nested niceyaml.Validator = badC

		for range depth {
			nested = niceyaml.MultiValidator(nested, badB)
		}

		// The failures read in the order of their positions.
		want := append(slices.Repeat([]string{"x.yaml:2:6: $.a.b: bad b"}, depth), "x.yaml:3:6: $.a.c: bad c")

		_, decodeErr := doc.Decode[map[string]any](t.Context(), niceyaml.WithValidator(nested))

		tcs := map[string]error{
			"Validate": doc.Validate(t.Context(), nested),
			"Check":    nested.Check(t.Context(), doc),
			"Decode":   decodeErr,
		}

		for name, err := range tcs {
			var got []string

			for _, problem := range yamltest.ProblemsOf(err) {
				got = append(got, problem.Err.Error())
			}

			assert.Equal(t, want, got, name)
		}
	})

	t.Run("a lone failure keeps its position", func(t *testing.T) {
		t.Parallel()

		err := doc.Validate(t.Context(), niceyaml.MultiValidator(badB, passing))
		require.ErrorIs(t, err, errB)
		assert.Equal(t, "x.yaml:2:6: $.a.b: bad b", err.Error())

		serr := yamltest.RequireSourceError(t, err)
		assert.Equal(t, yamltest.LineRange(1, 5, 6), yamltest.RangeOf(t, serr))
		assert.Empty(t, yamltest.ProblemsOf(serr))

		// A validator that binds its own error names the source once.
		err = doc.Validate(t.Context(), niceyaml.MultiValidator(passing, badC))
		require.ErrorIs(t, err, errC)
		assert.Equal(t, "x.yaml:3:6: $.a.c: bad c", err.Error())

		// A validator that leaves its error unbound reads the same.
		err = doc.Validate(t.Context(), niceyaml.MultiValidator(passing, unboundB))
		require.ErrorIs(t, err, errB)
		assert.Equal(t, "x.yaml:2:6: $.a.b: bad b", err.Error())
	})

	t.Run("a sentinel around a binding joins its message", func(t *testing.T) {
		t.Parallel()

		errInvalid := errors.New("invalid")
		classified := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			return fmt.Errorf("%w: %w", errInvalid, badC.Check(ctx, n))
		})

		err := doc.Validate(t.Context(), niceyaml.MultiValidator(classified, badB))
		require.ErrorIs(t, err, errInvalid)
		assert.Equal(t, stringtest.JoinLF(
			"x.yaml:2:6: $.a.b: bad b",
			"x.yaml:3:6: $.a.c: invalid: bad c",
		), err.Error())
	})

	t.Run("a context that ends stops the run", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())

		calls := 0
		canceling := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
			calls++

			cancel()

			return ctx.Err()
		})

		err := dd.Validate(ctx, niceyaml.MultiValidator(badB, canceling, badC))
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, errB)
		assert.Equal(t, 1, calls)

		require.ErrorIs(t, dd.Validate(ctx, niceyaml.MultiValidator(canceling)), context.Canceled)
		assert.Equal(t, 1, calls, "an ended context runs no validator")
	})
}

func TestChainValidator(t *testing.T) {
	t.Parallel()

	errFirst := errors.New("first rule")
	errSecond := errors.New("second rule")

	namePath := paths.Current().Child("name")

	// Both validators fail at the same value, as a schema and a check that
	// decodes the node do.
	first := rejectingValidator(niceyaml.Invalid(errFirst, niceyaml.AtPath(namePath)))
	second := rejectingValidator(niceyaml.Invalid(errSecond, niceyaml.AtPath(namePath)))
	passing := passingValidator()

	// The message of both failures, as a MultiValidator joins them.
	both := stringtest.JoinLF(
		"x.yaml:3:7: $.name: first rule",
		"x.yaml:3:7: $.name: second rule",
	)
	doc := yamltest.FirstDocument(t, stringtest.LinesLF(
		"meta:",
		"  name: 5",
		"name: 7",
	), niceyaml.WithName("x.yaml"))
	meta := yamltest.At(t, doc, paths.Current().Child("meta"))

	t.Run("runs the validators in order and stops at the first that fails", func(t *testing.T) {
		t.Parallel()

		var order []string

		chain := niceyaml.ChainValidator(
			recordingValidator(&order, "before"),
			first,
			recordingValidator(&order, "unreached"),
			second,
		)

		err := doc.Validate(t.Context(), chain)
		require.EqualError(t, err, "x.yaml:3:7: $.name: first rule")
		require.NotErrorIs(t, err, errSecond)
		assert.Equal(t, []string{"before"}, order)
	})

	t.Run("reports the first of two failures where MultiValidator reports both", func(t *testing.T) {
		t.Parallel()

		err := doc.Validate(t.Context(), niceyaml.ChainValidator(first, second))
		require.EqualError(t, err, "x.yaml:3:7: $.name: first rule")

		err = doc.Validate(t.Context(), niceyaml.ChainValidator(second, first))
		require.EqualError(t, err, "x.yaml:3:7: $.name: second rule")

		err = doc.Validate(t.Context(), niceyaml.MultiValidator(first, second))
		require.EqualError(t, err, both)
	})

	t.Run("a later validator runs once the ones before it pass", func(t *testing.T) {
		t.Parallel()

		var order []string

		// A typed nil pointer is not a failure, so the chain continues.
		err := doc.Validate(t.Context(), niceyaml.ChainValidator(
			recordingValidator(&order, "before"),
			typedNilValidator(),
			niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
				var e *niceyaml.SourceError

				return e
			}),
			recordingValidator(&order, "after"),
			second,
		))
		require.EqualError(t, err, "x.yaml:3:7: $.name: second rule")
		assert.Equal(t, []string{"before", "after"}, order)
	})

	t.Run("no failure is no error", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, doc.Validate(t.Context(), niceyaml.ChainValidator()))
		require.NoError(t, niceyaml.ChainValidator().Check(t.Context(), doc))
		require.NoError(t, doc.Validate(t.Context(), niceyaml.ChainValidator(passing, passing)))
		require.NoError(t, doc.Validate(t.Context(), niceyaml.ChainValidator(typedNilValidator())))
	})

	t.Run("panics for a nil validator", func(t *testing.T) {
		t.Parallel()

		for name, v := range nilValidators() {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t, "niceyaml.ChainValidator: validator at index 0 is nil", func() {
					niceyaml.ChainValidator(v)
				})
				assert.PanicsWithValue(t, "niceyaml.ChainValidator: validator at index 1 is nil", func() {
					niceyaml.ChainValidator(first, v, nil)
				})
			})
		}
	})

	t.Run("keeps its validators when the caller edits the slice", func(t *testing.T) {
		t.Parallel()

		vs := []niceyaml.Validator{first}
		chain := niceyaml.ChainValidator(vs...)
		vs[0] = passing

		require.ErrorIs(t, doc.Validate(t.Context(), chain), errFirst)
	})

	t.Run("a document that did not parse returns its syntax error", func(t *testing.T) {
		t.Parallel()

		broken := yamltest.UnparsedDocument(t, "a: [\n")
		require.ErrorIs(t, broken.Err(), niceyaml.ErrSyntax)

		var order []string

		chain := niceyaml.ChainValidator(recordingValidator(&order, "unreached"))

		assert.Same(t, broken.Err(), broken.Validate(t.Context(), chain))
		assert.Same(t, broken.Err(), chain.Check(t.Context(), broken))
		assert.Empty(t, order)
	})

	t.Run("binds the failure as the Node binds it for the validator alone", func(t *testing.T) {
		t.Parallel()

		located := niceyaml.Invalid(errFirst, niceyaml.AtPath(namePath))

		tcs := map[string]struct {
			v    niceyaml.Validator
			node *niceyaml.Node
			want string
		}{
			"a ValidatorFunc whose function leaves its error unbound": {
				v:    first,
				node: doc,
				want: "x.yaml:3:7: $.name: first rule",
			},
			"a type of its own that leaves its error unbound": {
				v:    &fieldValidator{err: located},
				node: doc,
				want: "x.yaml:3:7: $.name: first rule",
			},
			"an unbound error with an @ path on a scoped Node": {
				v:    &fieldValidator{err: located},
				node: meta,
				want: "x.yaml:2:9: $.meta.name: first rule",
			},
			"an unbound error with no location on a scoped Node": {
				v:    &fieldValidator{err: niceyaml.Invalid(errFirst)},
				node: meta,
				want: "x.yaml:1:1: $.meta: first rule",
			},
			"an unbound plain error on a scoped Node": {
				v:    &fieldValidator{err: errFirst},
				node: meta,
				want: "x.yaml:1:1: $.meta: first rule",
			},
			"an unbound plain error on the root": {
				v:    &fieldValidator{err: errFirst},
				node: doc,
				want: "x.yaml: first rule",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				alone := tc.node.Validate(t.Context(), tc.v)
				require.EqualError(t, alone, tc.want)

				chain := niceyaml.ChainValidator(passing, tc.v, second)

				// A direct call returns the failure bound at the Node.
				direct := chain.Check(t.Context(), tc.node)
				require.EqualError(t, direct, tc.want)
				assert.Equal(t, niceyaml.FormatError(alone), niceyaml.FormatError(direct))
				assert.Same(t, tc.node, yamltest.BoundNode(t, yamltest.RequireSourceError(t, direct)))

				err := tc.node.Validate(t.Context(), chain)
				require.EqualError(t, err, tc.want)
				assert.Equal(t, niceyaml.IsInvalid(alone), niceyaml.IsInvalid(err))
				assert.Equal(t, niceyaml.FormatError(alone), niceyaml.FormatError(err))

				bound := yamltest.RequireSourceError(t, err)
				assert.Same(t, tc.node, yamltest.BoundNode(t, bound))
			})
		}
	})

	t.Run("returns a bound error as it is", func(t *testing.T) {
		t.Parallel()

		want := meta.Bind(niceyaml.Invalid(errFirst, niceyaml.AtPath(namePath)))

		assert.Same(t, want, doc.Validate(t.Context(), niceyaml.ChainValidator(&fieldValidator{err: want})))
		assert.Same(t, want, doc.Validate(t.Context(), niceyaml.ChainValidator(rejectingValidator(want))))
	})

	t.Run("takes the warning out of a bound error", func(t *testing.T) {
		t.Parallel()

		bound := doc.Bind(errors.Join(
			niceyaml.Invalid(errFirst, niceyaml.AtPath(namePath)),
			niceyaml.NewWarning("short name", niceyaml.AtPath(namePath)),
		))
		warnings := niceyaml.NewWarnings()

		err := doc.Validate(warnings.Context(t.Context()), niceyaml.ChainValidator(&fieldValidator{err: bound}))
		require.EqualError(t, err, "x.yaml:3:7: $.name: first rule")
		require.EqualError(t, warnings.Err(), "x.yaml:3:7: warning: $.name: short name")
	})

	t.Run("a decode runs repeated WithValidator options the same way", func(t *testing.T) {
		t.Parallel()

		unboundFirst := &fieldValidator{err: niceyaml.Invalid(errFirst, niceyaml.AtPath(namePath))}
		unboundSecond := &fieldValidator{err: niceyaml.Invalid(errSecond, niceyaml.AtPath(namePath))}

		tcs := map[string]struct {
			a, b niceyaml.Validator
			want string
			// Whether the Node at $.meta decodes, and not the root.
			scoped bool
		}{
			"both fail": {
				a:    first,
				b:    second,
				want: "x.yaml:3:7: $.name: first rule",
			},
			"both fail and leave their errors unbound": {
				a:    unboundFirst,
				b:    unboundSecond,
				want: "x.yaml:3:7: $.name: first rule",
			},
			"the second fails": {
				a:    passing,
				b:    second,
				want: "x.yaml:3:7: $.name: second rule",
			},
			"the second fails and leaves its error unbound": {
				a:    typedNilValidator(),
				b:    unboundSecond,
				want: "x.yaml:3:7: $.name: second rule",
			},
			"the first is NoValidator()": {
				a:    niceyaml.NoValidator(),
				b:    second,
				want: "x.yaml:3:7: $.name: second rule",
			},
			"an unbound error with an @ path on a scoped Node": {
				a:      unboundFirst,
				b:      unboundSecond,
				scoped: true,
				want:   "x.yaml:2:9: $.meta.name: first rule",
			},
			"an unbound plain error on a scoped Node": {
				a:      passing,
				b:      &fieldValidator{err: errSecond},
				scoped: true,
				want:   "x.yaml:1:1: $.meta: second rule",
			},
			"neither fails": {
				a: passing,
				b: typedNilValidator(),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				node := doc
				if tc.scoped {
					node = meta
				}

				chain := niceyaml.ChainValidator(tc.a, tc.b)

				_, chainedDecode := node.Decode[map[string]any](t.Context(), niceyaml.WithValidator(chain))
				_, repeatedDecode := node.Decode[map[string]any](t.Context(),
					niceyaml.WithValidator(tc.a),
					niceyaml.WithValidator(tc.b),
				)

				pairs := map[string][2]error{
					"Decode":   {chainedDecode, repeatedDecode},
					"Validate": {node.Validate(t.Context(), chain), repeatedDecode},
				}

				for step, pair := range pairs {
					t.Run(step, func(t *testing.T) {
						t.Parallel()

						got, want := pair[0], pair[1]

						if tc.want == "" {
							require.NoError(t, got)
							require.NoError(t, want)

							return
						}

						require.EqualError(t, want, tc.want)
						require.EqualError(t, got, tc.want)
						assert.Equal(t, niceyaml.FormatError(want), niceyaml.FormatError(got))
						assert.Equal(t, fmt.Sprintf("%+v", want), fmt.Sprintf("%+v", got))
						assert.Equal(t, niceyaml.IsInvalid(want), niceyaml.IsInvalid(got))

						gotBound := yamltest.RequireSourceError(t, got)
						wantBound := yamltest.RequireSourceError(t, want)
						assert.Same(t, node, yamltest.BoundNode(t, wantBound))
						assert.Same(t, node, yamltest.BoundNode(t, gotBound))
						assert.Equal(t, yamltest.PathOf(t, wantBound).String(), yamltest.PathOf(t, gotBound).String())
					})
				}
			})
		}
	})

	t.Run("takes its place inside MultiValidator and SkipEmpty", func(t *testing.T) {
		t.Parallel()

		// Inside a MultiValidator, the chain reports its first failure
		// beside the failures of the validators around it.
		multi := niceyaml.MultiValidator(niceyaml.ChainValidator(first, second), second)
		require.EqualError(t, doc.Validate(t.Context(), multi), both)

		// Around one, the chain stops when the MultiValidator fails.
		var order []string

		chain := niceyaml.ChainValidator(
			niceyaml.MultiValidator(first, second),
			recordingValidator(&order, "unreached"),
		)
		require.EqualError(t, doc.Validate(t.Context(), chain), both)
		assert.Empty(t, order)

		// A chain inside a chain runs as one chain.
		nested := niceyaml.ChainValidator(niceyaml.ChainValidator(passing, second), first)
		require.EqualError(t, doc.Validate(t.Context(), nested), "x.yaml:3:7: $.name: second rule")

		empty := yamltest.FirstDocument(t, "# only a comment\n")

		// Inside a SkipEmpty, no validator of the chain runs on a document
		// with no content.
		require.NoError(t, empty.Validate(t.Context(), niceyaml.SkipEmpty(niceyaml.ChainValidator(first, second))))
		require.ErrorIs(
			t,
			doc.Validate(t.Context(), niceyaml.SkipEmpty(niceyaml.ChainValidator(first, second))),
			errFirst,
		)

		// Around one, the validators after it still run.
		skipFirst := niceyaml.ChainValidator(niceyaml.SkipEmpty(first), second)
		require.ErrorIs(t, empty.Validate(t.Context(), skipFirst), errSecond)
		require.ErrorIs(t, doc.Validate(t.Context(), skipFirst), errFirst)
	})

	t.Run("a context that ends stops the run at the validator that reports it", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())

		var order []string

		canceling := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
			cancel()

			return ctx.Err()
		})

		err := doc.Validate(ctx, niceyaml.ChainValidator(canceling, recordingValidator(&order, "unreached")))
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, order)
	})
}

func TestSkipEmpty(t *testing.T) {
	t.Parallel()

	errBad := errors.New("bad")

	// The function rejecting returns a validator that fails every Node and
	// counts its runs.
	rejecting := func(calls *int) niceyaml.Validator {
		return niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
			*calls++

			return niceyaml.Invalid(errBad)
		})
	}

	t.Run("runs the validator only on a Node that holds a value", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			// The Node the validator runs on, or none for the document.
			at paths.Path
			// Whether the Node holds a value, so the validator runs.
			runs bool
		}{
			"empty file":           {input: ""},
			"whitespace":           {input: "\n"},
			"comments alone":       {input: "# only a comment\n"},
			"header alone":         {input: "---\n"},
			"header and comment":   {input: "---\n# Source: chart/templates/empty.yaml\n"},
			"directive and header": {input: "%YAML 1.2\n---\n"},
			"end marker alone":     {input: "...\n"},
			"null":                 {input: "null\n", runs: true},
			"tilde":                {input: "~\n", runs: true},
			"null below a header":  {input: "--- null\n", runs: true},
			"empty mapping":        {input: "{}\n", runs: true},
			"empty sequence":       {input: "[]\n", runs: true},
			"empty string":         {input: `""` + "\n", runs: true},
			"alias with no anchor": {input: "--- *nope\n", runs: true},
			"mapping":              {input: "a: 1\n", runs: true},
			// The key does not hold a value of its own, and its Node is
			// not a document.
			"scoped Node": {input: "a:\n", at: paths.Current().Child("a"), runs: true},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				node := yamltest.AtOrSelf(t, yamltest.FirstDocument(t, tc.input), tc.at)

				var calls int

				skip := niceyaml.SkipEmpty(rejecting(&calls))

				err := node.Validate(t.Context(), skip)
				if tc.runs {
					require.ErrorIs(t, err, errBad)
					assert.Equal(t, 1, calls)

					return
				}

				require.NoError(t, err)
				require.NoError(t, skip.Check(t.Context(), node))
				assert.Zero(t, calls)

				// The validator alone still runs on the document.
				require.ErrorIs(t, node.Validate(t.Context(), rejecting(&calls)), errBad)
				assert.Equal(t, 1, calls)
			})
		}
	})

	t.Run("a document that did not parse returns its syntax error", func(t *testing.T) {
		t.Parallel()

		for _, input := range []string{"a: [\n", "---\na: [\n"} {
			broken := yamltest.UnparsedDocument(t, input)
			require.ErrorIs(t, broken.Err(), niceyaml.ErrSyntax, input)

			var calls int

			skip := niceyaml.SkipEmpty(rejecting(&calls))

			assert.Same(t, broken.Err(), broken.Validate(t.Context(), skip), input)
			assert.Same(t, broken.Err(), skip.Check(t.Context(), broken), input)
			assert.Zero(t, calls, input)
		}
	})

	t.Run("runs the validator and binds its error", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocumentWithPath(t, stringtest.LinesLF("a:", "  b: 1"), "x.yaml")

		located := niceyaml.Invalid(errBad, niceyaml.AtPath(paths.Current().Child("a", "b")))
		want := "x.yaml:2:6: $.a.b: bad"

		tcs := map[string]struct {
			v niceyaml.Validator
		}{
			"a type of its own": {v: &fieldValidator{err: located}},
			"a ValidatorFunc":   {v: rejectingValidator(located)},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				skip := niceyaml.SkipEmpty(tc.v)

				// A direct call returns the error bound at the Node, as
				// Node.Validate returns it.
				got := skip.Check(t.Context(), doc)
				require.EqualError(t, got, want)
				require.ErrorIs(t, got, errBad)
				assert.Same(t, doc, yamltest.BoundNode(t, yamltest.RequireSourceError(t, got)))
				require.EqualError(t, doc.Validate(t.Context(), skip), want)
			})
		}
	})

	t.Run("panics for a nil validator", func(t *testing.T) {
		t.Parallel()

		for name, v := range nilValidators() {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t, "niceyaml.SkipEmpty: validator is nil", func() {
					niceyaml.SkipEmpty(v)
				})
			})
		}
	})

	t.Run("a nil error pointer is no failure", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "a: 1\n")

		// A typed nil pointer does not report a failure, the same as from
		// a validator given alone.
		typedNil := &fieldValidator{err: (*niceyaml.Error)(nil)}

		require.NoError(t, doc.Validate(t.Context(), niceyaml.SkipEmpty(typedNil)))
	})

	t.Run("a decode of an empty document returns the zero value", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Name string `yaml:"name"`
		}

		named := schema.MustCompile([]byte(`{"type": "object", "required": ["name"]}`))

		for name, input := range map[string]string{
			"empty file":     "",
			"comments alone": "# Defaults apply.\n",
			"header alone":   "---\n",
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, input)

				got, err := doc.Decode[config](t.Context(), niceyaml.WithValidator(niceyaml.SkipEmpty(named)))
				require.NoError(t, err)
				assert.Equal(t, config{}, got)

				// The schema alone rejects the null the document decodes
				// to.
				_, err = doc.Decode[config](t.Context(), niceyaml.WithValidator(named))
				require.ErrorContains(t, err, `expected "object", got "null"`)
				assert.True(t, niceyaml.IsInvalid(err))
			})
		}

		// A file with content still answers to the schema.
		_, err := yamltest.FirstDocument(t, "port: 1\n").
			Decode[config](t.Context(), niceyaml.WithValidator(niceyaml.SkipEmpty(named)))
		require.ErrorContains(t, err, `missing required property "name"`)
	})

	t.Run("wraps one validator and takes its place among several", func(t *testing.T) {
		t.Parallel()

		empty := yamltest.FirstDocument(t, "# only a comment\n")

		var first, second int

		// Around a MultiValidator, it passes the document for all of them.
		all := niceyaml.SkipEmpty(niceyaml.MultiValidator(rejecting(&first), rejecting(&second)))
		require.NoError(t, empty.Validate(t.Context(), all))
		assert.Zero(t, first)
		assert.Zero(t, second)

		// Inside one, the validators beside it still run.
		one := niceyaml.MultiValidator(niceyaml.SkipEmpty(rejecting(&first)), rejecting(&second))
		require.ErrorIs(t, empty.Validate(t.Context(), one), errBad)
		assert.Zero(t, first)
		assert.Equal(t, 1, second)
	})
}

func TestEach(t *testing.T) {
	t.Parallel()

	errBad := errors.New("bad")

	namePath := paths.Current().Child("name")
	items := paths.Current().Child("items").IndexAll()

	// The validator reserved rejects a Node named admin, with an `@` path
	// that reads from the Node it gets.
	reserved := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
		name, err := n.DecodeAt[string](ctx, namePath)
		if err != nil {
			return err
		}

		if name == "admin" {
			return niceyaml.NewError("reserved name", niceyaml.AtPath(namePath))
		}

		return nil
	})

	doc := yamltest.FirstDocument(t, stringtest.Input(`
		name: admin
		items:
		  - name: web
		  - name: admin
		  - name: admin
	`), niceyaml.WithName("svc.yaml"))

	both := stringtest.JoinLF(
		"svc.yaml:4:11: $.items[1].name: reserved name",
		"svc.yaml:5:11: $.items[2].name: reserved name",
	)

	t.Run("binds each failure at the Node that v checked", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			// The Node that runs Each, or none for the document.
			at paths.Path
			// The path Each selects its Nodes with.
			path paths.Path
			// The message of the error, or none for a pass.
			want string
		}{
			"every element": {
				path: items,
				want: both,
			},
			"one element": {
				path: paths.Current().Child("items").Index(1),
				want: "svc.yaml:4:11: $.items[1].name: reserved name",
			},
			"an element that passes": {
				path: paths.Current().Child("items").Index(0),
			},
			"a path that selects nothing": {
				path: paths.Current().Child("missing").IndexAll(),
			},
			"an @ path reads from a scoped Node": {
				at:   paths.Current().Child("items"),
				path: paths.Current().IndexAll(),
				want: both,
			},
			"a $ path reads from the root": {
				at:   paths.Current().Child("items").Index(0),
				path: paths.Doc().Child("items").IndexAll(),
				want: both,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				node := yamltest.AtOrSelf(t, doc, tc.at)
				each := niceyaml.Each(tc.path, reserved)

				validated := node.Validate(t.Context(), each)
				checked := each.Check(t.Context(), node)
				_, decoded := node.Decode[any](t.Context(), niceyaml.WithValidator(each))

				if tc.want == "" {
					require.NoError(t, validated)
					require.NoError(t, checked)
					require.NoError(t, decoded)

					return
				}

				require.EqualError(t, validated, tc.want)
				require.EqualError(t, decoded, tc.want)

				// A direct call returns the failures bound at their Nodes.
				require.EqualError(t, checked, tc.want)
			})
		}
	})

	t.Run("a key path runs v on the keys alone", func(t *testing.T) {
		t.Parallel()

		// The rule rejects any text with an underscore, so it fails on a
		// sequence element or a mapping that Each hands it as a key.
		camelCase := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			key, err := n.Decode[string](ctx)
			if err != nil {
				return niceyaml.NewError("key must be a string")
			}

			if strings.Contains(key, "_") {
				return niceyaml.NewError("key must be camelCase")
			}

			return nil
		})

		keyed := yamltest.FirstDocument(t, stringtest.Input(`
			name: x
			tags: [snake_case_value, other]
			items:
			  - one
			  - k: v
			  - bad_key: v
		`), niceyaml.WithName("t.yaml"))

		tcs := map[string]struct {
			path paths.Path
			want string
		}{
			"every key at any depth": {
				path: paths.Doc().RecursiveAll().Key(),
				want: "t.yaml:6:5: $.items[2].bad_key~: key must be camelCase",
			},
			"the keys of the elements select nothing": {
				path: paths.Doc().Child("items").IndexAll().Key(),
			},
			"the key of the root selects nothing": {
				path: paths.Doc().Key(),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := keyed.Validate(t.Context(), niceyaml.Each(tc.path, camelCase))
				if tc.want == "" {
					require.NoError(t, err)

					return
				}

				require.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("a lone failure comes back as the Node bound it", func(t *testing.T) {
		t.Parallel()

		err := doc.Validate(t.Context(), niceyaml.Each(paths.Current().Child("items").Index(1), reserved))
		require.Error(t, err)

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, yamltest.LineRange(3, 10, 15), yamltest.RangeOf(t, bound))
		assert.Equal(t, "$.items[1]", yamltest.BoundNode(t, bound).Path().String())
	})

	t.Run("binds a failure with no location at each element", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			err error
		}{
			"an Error": {
				err: niceyaml.NewError("bad"),
			},
			"an unchecked error": {
				err: niceyaml.Unchecked(errBad),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := doc.Validate(t.Context(), niceyaml.Each(items, rejectingValidator(tc.err)))
				require.Error(t, err)

				// The call returns one problem for each element, bound at
				// the value of the element.
				problems := yamltest.ProblemsOf(err)
				assert.Equal(t, []string{
					"svc.yaml:3:3: $.items[0]: bad",
					"svc.yaml:4:3: $.items[1]: bad",
					"svc.yaml:5:3: $.items[2]: bad",
				}, errorTexts(problems))

				for i, problem := range problems {
					bound := yamltest.RequireSourceError(t, problem.Err)
					assert.Equal(t, fmt.Sprintf("$.items[%d]", i), yamltest.BoundNode(t, bound).Path().String())
				}
			})
		}
	})

	t.Run("binds at the element whatever a returned Check result does", func(t *testing.T) {
		t.Parallel()

		second := paths.Current().Child("items").Index(1)
		want := "svc.yaml:4:11: $.items[1].name: reserved name"

		tcs := map[string]struct {
			v niceyaml.Validator
			// The message when a validator of the root returns the result
			// of Check on the element as its own.
			byHand string
		}{
			"a ValidatorFunc binds its result at the element": {
				v:      reserved,
				byHand: want,
			},
			"a type of its own returns an error that reads from the root": {
				v:      &fieldValidator{err: yamltest.ErrorAt("reserved name", "name")},
				byHand: "svc.yaml:1:7: $.name: reserved name",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				byHand := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
					return tc.v.Check(ctx, yamltest.At(t, n, second))
				})

				require.EqualError(t, doc.Validate(t.Context(), byHand), tc.byHand)
				require.EqualError(t, doc.Validate(t.Context(), niceyaml.Each(second, tc.v)), want)
			})
		}
	})

	t.Run("runs beside a validator of the root", func(t *testing.T) {
		t.Parallel()

		multi := niceyaml.MultiValidator(reserved, niceyaml.Each(items, reserved))

		require.EqualError(t, doc.Validate(t.Context(), multi), stringtest.JoinLF(
			"svc.yaml:1:7: $.name: reserved name",
			both,
		))
	})

	t.Run("hands the warnings of the validator to the collector", func(t *testing.T) {
		t.Parallel()

		old := niceyaml.NewWarning("old name", niceyaml.AtPath(namePath))

		tcs := map[string]struct {
			v niceyaml.Validator
		}{
			"a returned warning": {
				v: rejectingValidator(old),
			},
			"a warning handed to the context": {
				v: niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
					n.Warn(ctx, old)

					return nil
				}),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				warnings := niceyaml.NewWarnings()
				each := niceyaml.Each(items, tc.v)

				require.NoError(t, doc.Validate(warnings.Context(t.Context()), each))
				require.EqualError(t, warnings.Err(), stringtest.JoinLF(
					"svc.yaml: 3 warnings",
					"svc.yaml:3:11: warning: $.items[0].name: old name",
					"svc.yaml:4:11: warning: $.items[1].name: old name",
					"svc.yaml:5:11: warning: $.items[2].name: old name",
				))
			})
		}
	})

	t.Run("panics for a nil validator", func(t *testing.T) {
		t.Parallel()

		for name, v := range nilValidators() {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.PanicsWithValue(t, "niceyaml.Each: validator is nil", func() {
					niceyaml.Each(items, v)
				})
			})
		}
	})

	t.Run("a nil error pointer is no failure", func(t *testing.T) {
		t.Parallel()

		// A typed nil pointer does not report a failure, the same as from
		// a validator given alone.
		require.NoError(t, doc.Validate(t.Context(), niceyaml.Each(items, typedNilValidator())))
	})

	t.Run("a wrapper around the error of a Node method names one location", func(t *testing.T) {
		t.Parallel()

		// The validator decodePrice wraps the error of DecodeAt, which is
		// bound already, as a caller adds context to an error.
		decodePrice := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			_, err := n.DecodeAt[int](ctx, paths.Current().Child("price"))
			if err != nil {
				return fmt.Errorf("decode price: %w", err)
			}

			return nil
		})

		const (
			message = "expected integer, got string"
			row     = "decode price: " + message
		)

		tcs := map[string]struct {
			input string
			want  []string
		}{
			"one item fails": {
				input: "menu:\n  - item: a\n    price: free\n  - item: b\n    price: 2\n",
				want:  []string{"f.yaml:3:12: $.menu[0].price: " + row},
			},
			"two items fail": {
				input: "menu:\n  - item: a\n    price: free\n  - item: b\n    price: free\n",
				want: []string{
					"f.yaml:3:12: $.menu[0].price: " + row,
					"f.yaml:5:12: $.menu[1].price: " + row,
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				menu := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("f.yaml"))
				err := menu.Validate(t.Context(), niceyaml.Each(paths.Current().Child("menu").IndexAll(), decodePrice))
				require.Error(t, err)

				var labels []string

				for problem := range niceyaml.Problems(err) {
					assert.Equal(t, message, problem.Message())
					assert.Equal(t, "decode price", problem.Context())

					labels = append(labels, problem.Label())
				}

				assert.Equal(t, tc.want, labels)

				// The excerpt marks each location, and no caret repeats
				// it.
				formatted := niceyaml.FormatError(err)
				assert.Contains(t, formatted, "    price: free\n     |            ^^^^")
				assert.Equal(t, 1, strings.Count(formatted, "f.yaml:3:12:"))
			})
		}
	})

	t.Run("returns the error of Nodes", func(t *testing.T) {
		t.Parallel()

		dangling := yamltest.FirstDocument(t, "items: *nope\n", niceyaml.WithName("svc.yaml"))

		_, want := dangling.Nodes(items)
		require.ErrorIs(t, want, paths.ErrAlias)

		calls := 0
		counting := niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
			calls++

			return nil
		})

		err := dangling.Validate(t.Context(), niceyaml.Each(items, counting))
		require.ErrorIs(t, err, paths.ErrAlias)
		assert.Equal(t, want.Error(), err.Error())
		assert.Zero(t, calls)
	})

	t.Run("runs v at an alias to a reference among the elements", func(t *testing.T) {
		t.Parallel()

		type item struct {
			Item  string `yaml:"item"`
			Price int    `yaml:"price"`
		}

		// The first element reads its value from the reference, and the
		// other two hold their own.
		order := yamltest.FirstDocument(t, stringtest.LinesLF(
			"items:",
			"  - *kaffe",
			"  - {item: Te, price: 30}",
			"  - {item: Bulle, price: 45}",
		), niceyaml.WithName("order.yaml"), yamltest.References("kaffe: &kaffe {item: Kaffe, price: 35}\n"))

		// The validator decodes the Node it gets, so it reads the price
		// behind the alias.
		priced := func(highest int) niceyaml.Validator {
			return niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
				got, err := n.Decode[item](ctx)
				if err != nil {
					return err
				}

				if got.Price > highest {
					return niceyaml.NewError("too expensive", niceyaml.AtPath(paths.Current().Child("price")))
				}

				return nil
			})
		}

		tcs := map[string]struct {
			validator niceyaml.Validator
			// The message of the error, or none for a pass.
			want string
		}{
			"every element passes": {
				validator: priced(50),
			},
			"the alias and an element of the document fail": {
				// The document does not hold a line for the price behind
				// the alias, so that failure binds at the alias.
				validator: priced(32),
				want: stringtest.JoinLF(
					"order.yaml:2:5: $.items[0].price: too expensive",
					"order.yaml:4:26: $.items[2].price: too expensive",
				),
			},
			"a path through the alias": {
				// DecodeAt resolves its path in the document, so it does
				// not enter the alias.
				validator: niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
					_, err := n.DecodeAt[int](ctx, paths.Current().Child("price"))

					return err
				}),
				want: "order.yaml:2:5: $.items[0]: resolve $.items[0].price: alias reads a reference document: *kaffe",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				each := niceyaml.Each(items, tc.validator)

				validated := order.Validate(t.Context(), each)
				_, decoded := order.Decode[any](t.Context(), niceyaml.WithValidator(each))

				if tc.want == "" {
					require.NoError(t, validated)
					require.NoError(t, decoded)

					return
				}

				require.EqualError(t, validated, tc.want)
				require.EqualError(t, decoded, tc.want)
			})
		}

		t.Run("an error through the alias is not the document's fault", func(t *testing.T) {
			t.Parallel()

			err := order.Validate(t.Context(), niceyaml.Each(items, tcs["a path through the alias"].validator))
			require.ErrorIs(t, err, paths.ErrReferenceAlias)
			assert.False(t, niceyaml.IsInvalid(err))
		})

		t.Run("a path below the alias fails before v runs", func(t *testing.T) {
			t.Parallel()

			calls := 0

			counted := niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
				calls++

				return nil
			})

			err := order.Validate(t.Context(), niceyaml.Each(items.Child("price"), counted))
			require.EqualError(
				t,
				err,
				"order.yaml:2:5: $.items[0]: resolve $.items[*].price: alias reads a reference document: *kaffe",
			)
			require.ErrorIs(t, err, paths.ErrReferenceAlias)
			assert.False(t, niceyaml.IsInvalid(err))
			assert.Zero(t, calls)
		})
	})

	t.Run("runs v at an alias to a null of a reference among the elements", func(t *testing.T) {
		t.Parallel()

		type item struct {
			Item  string `yaml:"item"`
			Price int    `yaml:"price"`
		}

		// The first element reads a null from the reference. A decode of
		// it thus leaves the item as it is, as a decode of an element `~`
		// does.
		order := yamltest.FirstDocument(t, stringtest.LinesLF(
			"items:",
			"  - *none",
			"  - {item: Te, price: 30}",
		), niceyaml.WithName("order.yaml"), yamltest.References("none: &none ~\n"))

		priced := func(highest int) niceyaml.Validator {
			return niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
				got, err := n.Decode[item](ctx)
				if err != nil {
					return err
				}

				if got.Price > highest {
					return niceyaml.NewError("too expensive", niceyaml.AtPath(paths.Current().Child("price")))
				}

				return nil
			})
		}

		tcs := map[string]struct {
			validator niceyaml.Validator
			// The message of the error, or none for a pass.
			want string
		}{
			"every element passes": {
				validator: priced(50),
			},
			"the element of the document fails": {
				validator: priced(20),
				want:      "order.yaml:3:23: $.items[1].price: too expensive",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				each := niceyaml.Each(items, tc.validator)

				validated := order.Validate(t.Context(), each)
				_, decoded := order.Decode[any](t.Context(), niceyaml.WithValidator(each))

				if tc.want == "" {
					require.NoError(t, validated)
					require.NoError(t, decoded)

					return
				}

				require.EqualError(t, validated, tc.want)
				require.EqualError(t, decoded, tc.want)
				assert.True(t, niceyaml.IsInvalid(validated))
			})
		}
	})

	t.Run("a document that did not parse returns its syntax error", func(t *testing.T) {
		t.Parallel()

		broken := yamltest.UnparsedDocument(t, "items: [\n")
		require.ErrorIs(t, broken.Err(), niceyaml.ErrSyntax)

		each := niceyaml.Each(items, rejectingValidator(niceyaml.Invalid(errBad)))

		assert.Same(t, broken.Err(), broken.Validate(t.Context(), each))
		assert.Same(t, broken.Err(), each.Check(t.Context(), broken))
	})

	t.Run("a context that ends stops the run", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())

		// The validator fails the first Node and ends the context on the
		// second.
		calls := 0
		canceling := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
			calls++
			if calls == 1 {
				return niceyaml.Invalid(errBad)
			}

			cancel()

			return ctx.Err()
		})

		err := doc.Validate(ctx, niceyaml.Each(items, canceling))
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, errBad)
		assert.Equal(t, 2, calls)

		require.ErrorIs(t, doc.Validate(ctx, niceyaml.Each(items, canceling)), context.Canceled)
		assert.Equal(t, 2, calls, "an ended context runs no validator")
	})
}

func TestNode_Validate(t *testing.T) {
	t.Parallel()

	// The document of the subtests that scope a Node to its key meta.
	dd := yamltest.FirstDocument(t, stringtest.LinesLF("meta:", "  name: test"))
	scoped := yamltest.At(t, dd, paths.Current().Child("meta"))

	t.Run("runs the validator on the receiver", func(t *testing.T) {
		t.Parallel()

		var got []*niceyaml.Node

		err := scoped.Validate(t.Context(), niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			got = append(got, n)

			return errNameRequired
		}))
		require.ErrorIs(t, err, errNameRequired)
		require.Len(t, got, 1)
		assert.Same(t, scoped, got[0])
	})

	// A validator that decodes the node with go-yaml gets an error at a
	// token of the document. The error binds there, and its message does
	// not hold an excerpt of the text.
	t.Run("a go-yaml error binds at its token", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, stringtest.LinesLF("creds:", "  password: hunter2", "  ttl: forever"),
			niceyaml.WithName("secrets.yaml"), niceyaml.WithExcerpts(false))

		err := doc.Validate(t.Context(), niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
			var creds struct {
				Creds struct {
					TTL int `yaml:"ttl"`
				} `yaml:"creds"`
			}

			return yaml.NodeToValue(n.AST(), &creds)
		}))
		require.EqualError(t, err,
			"secrets.yaml:3:8: $.creds.ttl: cannot unmarshal string into Go struct field .Creds of type int")
		assert.NotContains(t, niceyaml.FormatError(err), "hunter2")

		var typeErr *yaml.TypeError

		require.ErrorAs(t, err, &typeErr)

		got, ok := yamltest.RequireSourceError(t, err).Position()
		require.True(t, ok)
		assert.Equal(t, position.New(2, 7), got)
	})

	t.Run("a typed nil pointer is no failure", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "name: test\n")

		// The validator is of a type of its own, so no ValidatorFunc turns
		// the pointer into a plain nil before the Node reads it.
		for _, err := range []error{(*niceyaml.Error)(nil), (*niceyaml.SourceError)(nil)} {
			require.NoError(t, doc.Validate(t.Context(), &fieldValidator{err: err}))
		}
	})

	t.Run("returns a bound error as it is", func(t *testing.T) {
		t.Parallel()

		want := scoped.Bind(niceyaml.Invalid(errNameRequired, niceyaml.AtPath(paths.Current().Child("name"))))

		assert.Same(t, want, dd.Validate(t.Context(), &fieldValidator{err: want}))
		assert.Same(t, want, dd.Validate(t.Context(), rejectingValidator(want)))
	})

	t.Run("BindValue does not change the faults of its problems", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "x: 1\n")
		errA, errB := errors.New("a"), errors.New("b")

		tcs := map[string]struct {
			err error
			// Whether the document is at fault for each problem, in order.
			faults []bool
		}{
			"one error": {
				err:    errA,
				faults: []bool{true},
			},
			"join of one error": {
				err:    errors.Join(errA),
				faults: []bool{true},
			},
			"join": {
				err:    errors.Join(errA, errB),
				faults: []bool{true, true},
			},
			"summary": {
				err:    niceyaml.NewSummary("s", errA, errB),
				faults: []bool{true, true},
			},
			"join with an Error": {
				err:    errors.Join(niceyaml.NewError("n"), errA),
				faults: []bool{true, true},
			},
			"join with a check that could not run": {
				err:    errors.Join(errA, niceyaml.Unchecked(errB)),
				faults: []bool{true, false},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				// The validator is of a type of its own. The Check method of
				// a ValidatorFunc binds its error at the document before the
				// Node reads it.
				plain := doc.Validate(t.Context(), &fieldValidator{err: tc.err})
				require.Error(t, plain)

				bound := doc.Validate(t.Context(), &fieldValidator{err: niceyaml.BindValue(tc.err)})
				require.EqualError(t, bound, plain.Error())

				for form, err := range map[string]error{"plain": plain, "bound": bound} {
					var faults []bool

					for problem := range niceyaml.NewErrorTree(err).Problems() {
						faults = append(faults, problem.IsInvalid())
					}

					assert.Equal(t, tc.faults, faults, form)
					assert.Equal(t, !slices.Contains(tc.faults, false), niceyaml.IsInvalid(err), form)
				}
			})
		}
	})

	t.Run("a check that could not run keeps its answer around a binding", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "x: 1\n")
		bound := doc.Bind(errors.Join(niceyaml.Unchecked(errors.New("a")), errors.New("b")))

		err := doc.Validate(t.Context(), niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
			return errors.Join(niceyaml.Unchecked(bound), errors.New("c"))
		}))

		var faults []bool

		for problem := range niceyaml.NewErrorTree(err).Problems() {
			faults = append(faults, problem.IsInvalid())
		}

		assert.Equal(t, []bool{false, false, true}, faults)
	})

	t.Run("NoValidator() returns what Err returns", func(t *testing.T) {
		t.Parallel()

		docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(stringtest.LinesLF(
			"name: test",
			"---",
			"name: [",
		), niceyaml.WithName("f.yaml")), 2)
		require.NoError(t, docs[0].Err())
		require.EqualError(t, docs[1].Err(), "f.yaml:3:7: sequence end token ']' not found")

		name := yamltest.At(t, docs[0], paths.Current().Child("name"))

		require.NoError(t, docs[0].Validate(t.Context(), niceyaml.NoValidator()))
		require.NoError(t, name.Validate(t.Context(), niceyaml.NoValidator()))
		assert.Same(t, docs[1].Err(), docs[1].Validate(t.Context(), niceyaml.NoValidator()))

		// A context that ended changes neither result.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		require.NoError(t, docs[0].Validate(ctx, niceyaml.NoValidator()))
		assert.Same(t, docs[1].Err(), docs[1].Validate(ctx, niceyaml.NoValidator()))
	})

	t.Run("panics for a nil validator", func(t *testing.T) {
		t.Parallel()

		docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(stringtest.LinesLF(
			"name: test",
			"---",
			"name: [",
		)), 2)
		require.Error(t, docs[1].Err())

		// A document that did not parse panics too, so the call fails the
		// same way for every file.
		nodes := map[string]*niceyaml.Node{
			"a document":                    docs[0],
			"a scoped Node":                 yamltest.At(t, docs[0], paths.Current().Child("name")),
			"a document that did not parse": docs[1],
		}

		for name, v := range nilValidators() {
			for on, n := range nodes {
				t.Run(name+" on "+on, func(t *testing.T) {
					t.Parallel()

					assert.PanicsWithValue(t, "niceyaml.Node.Validate: validator is nil", func() {
						_ = n.Validate(t.Context(), v) //nolint:errcheck // The call panics before it returns.
					})
				})
			}
		}
	})

	t.Run("a validator of one call reaches no other decode", func(t *testing.T) {
		t.Parallel()

		var order []string

		docs := yamltest.Documents(t, niceyaml.NewSourceFromString(stringtest.LinesLF(
			"name: a",
			"---",
			"name: b",
		)), 2)

		_, err := docs[0].Decode[map[string]any](
			t.Context(),
			niceyaml.WithValidator(recordingValidator(&order, "call")),
		)
		require.NoError(t, err)

		order = nil

		_, err = docs[1].Decode[map[string]any](t.Context())
		require.NoError(t, err)
		assert.Empty(t, order, "the validator of one call ran on another")
	})

	t.Run("validations beside a merge of a reference bind on several goroutines", func(t *testing.T) {
		t.Parallel()

		// The reference keeps the keys of the anchor that the lookups
		// read. So the validations of the items share them, even when they
		// run on goroutines of their own.
		doc := yamltest.FirstDocument(t,
			"items:\n"+yamltest.GenerateLines(8, "  - {v: %d, <<: *base}"),
			niceyaml.WithName("app.yaml"),
			yamltest.References("base: &base {replicas: 1, size: S}\n"),
		)

		item := niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
			return niceyaml.NewError("bad", niceyaml.AtPath(paths.Current().Child("v")))
		})

		var mu sync.Mutex

		// The validator hands over its context, so a later validation can
		// run under it.
		kept := make(chan context.Context, 1)

		parallel := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			kept <- ctx

			nodes, err := n.Nodes(paths.MustParse("$.items[*]"))
			require.NoError(t, err)

			errs := make([]error, len(nodes))

			var wg sync.WaitGroup

			for i, node := range nodes {
				wg.Go(func() {
					err := node.Validate(ctx, item)

					mu.Lock()
					defer mu.Unlock()

					errs[i] = err
				})
			}

			wg.Wait()

			return errors.Join(errs...)
		})

		var want []string

		for i := range 8 {
			want = append(want, fmt.Sprintf("app.yaml:%d:9: $.items[%d].v: bad", i+2, i))
		}

		require.EqualError(t, doc.Validate(t.Context(), parallel), stringtest.JoinLF(want...))

		// A validation under the context that the validator kept, after
		// the call returned, binds the same way.
		nodes, err := doc.Nodes(paths.MustParse("$.items[*]"))
		require.NoError(t, err)
		require.EqualError(t, nodes[3].Validate(<-kept, item), want[3])
	})
}

func TestDocument_Validate_NodePaths(t *testing.T) {
	t.Parallel()

	doc := yamltest.FirstDocumentWithPath(t, stringtest.Input(`
		spec:
		  containers:
		    - name: a
		      image: ""
		    - name: b
		      image: nginx
	`), "m.yaml")

	// The check names each image by the path its Node reports, which
	// starts at `$`, and binds through the Node it got.
	images := func(selector paths.Path) niceyaml.Validator {
		return niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
			nodes, err := n.Nodes(selector)
			if err != nil {
				return fmt.Errorf("images: %w", err)
			}

			var errs []error

			for _, image := range nodes {
				got, err := image.Decode[string](ctx)
				if err != nil {
					return fmt.Errorf("image: %w", err)
				}

				if got == "" {
					errs = append(errs, n.Bind(niceyaml.NewError("image is empty", niceyaml.AtPath(image.Path()))))
				}
			}

			return niceyaml.NewSummary(fmt.Sprintf("%d empty images", len(errs)), errs...)
		})
	}

	const want = "m.yaml:4:14: $.spec.containers[0].image: image is empty"

	tcs := map[string]struct {
		scope    paths.Path
		selector paths.Path
	}{
		"root": {
			scope:    paths.Doc(),
			selector: paths.Current().Child("spec", "containers").IndexAll().Child("image"),
		},
		"scoped": {
			scope:    paths.Doc().Child("spec"),
			selector: paths.Current().Child("containers").IndexAll().Child("image"),
		},
		"scoped with an absolute selector": {
			scope:    paths.Doc().Child("spec"),
			selector: paths.Doc().Child("spec", "containers").IndexAll().Child("image"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := yamltest.At(t, doc, tc.scope)

			err := node.Validate(t.Context(), images(tc.selector))
			require.EqualError(t, err, want)

			bound := yamltest.RequireSourceError(t, err)
			assert.Equal(t, paths.MustParse("$.spec.containers[0].image"), yamltest.PathOf(t, bound))
			assert.Equal(t, position.New(3, 13), yamltest.PositionOf(t, bound))

			_, err = node.Decode[any](t.Context(), niceyaml.WithValidator(images(tc.selector)))
			require.EqualError(t, err, want)
		})
	}
}

func TestSelfValidateValue_AtData(t *testing.T) {
	t.Parallel()

	// The walk names each entry by its decoded key. So a document that
	// places the result reads those names as it reads the names of AtData.
	// The names continue below a value that decodes itself.
	tcs := map[string]struct {
		value   any
		doc     string
		unbound string
		want    string
	}{
		"value that does not decode itself": {
			value:   dataPorts{Ports: map[int]dataPort{16: {}}, Unknown: -1},
			doc:     stringtest.LinesLF("request:", "  ports:", "    0x10:", `      name: ""`),
			unbound: "$.ports.16.name: name is empty",
			want:    "f.yaml:4:13: $.request.ports.0x10.name: name is empty",
		},
		"entry below a root that decodes itself": {
			value:   dataDefaultPorts{Ports: map[int]dataCheckedPort{16: {}}},
			doc:     stringtest.LinesLF("request:", "  ports:", "    0x10:", `      name: ""`),
			unbound: "$.ports.16: port name empty",
			want:    "f.yaml:3:5: $.request.ports.0x10: port name empty",
		},
		"entry below a field that decodes itself": {
			value: dataDefaultPortsHolder{Cfg: dataDefaultPorts{Ports: map[int]dataCheckedPort{16: {}}}},
			doc: stringtest.LinesLF(
				"request:",
				"  cfg:",
				"    ports:",
				"      0x10:",
				`        name: ""`,
			),
			unbound: "$.cfg.ports.16: port name empty",
			want:    "f.yaml:4:7: $.request.cfg.ports.0x10: port name empty",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := niceyaml.SelfValidateValue(t.Context(), tc.value)
			require.EqualError(t, err, tc.unbound)

			doc := locatorDoc(t, tc.doc)
			require.EqualError(t, doc.Bind(niceyaml.Rebase(err, paths.Doc().Child("request"))), tc.want)
		})
	}

	t.Run("a check inside a collection key", func(t *testing.T) {
		t.Parallel()

		// The decoder does not decode a collection key into a key of a
		// typed map, so these cases read the unbound text alone. A path
		// through a key that holds a check remains a path. Below a key
		// that decodes itself, the path past the key remains a path under
		// the names.
		tcs := map[string]struct {
			value any
			want  string
		}{
			"a struct key holds a key that checks itself": {
				value: struct {
					M map[checkedKeyHolder]int `yaml:"m"`
				}{M: map[checkedKeyHolder]int{{F: 16}: 1}},
				want: "$.m.{16}~.f: bad key",
			},
			"an array key decodes itself": {
				value: struct {
					M map[selfArray]int `yaml:"m"`
				}{M: map[selfArray]int{{1}: 1}},
				want: "$.m.'[1]'~[0]: bad element",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				require.EqualError(t, niceyaml.SelfValidateValue(t.Context(), tc.value), tc.want)
			})
		}
	})

	t.Run("the names bind as the decode binds them", func(t *testing.T) {
		t.Parallel()

		type limitsHolder struct {
			Limits checkedLimits `yaml:"limits"`
		}

		type portsHolder struct {
			Ports checkedPorts `yaml:"ports"`
		}

		type keysHolder struct {
			M map[checkedKey]int `yaml:"m"`
		}

		type rebasedHolder struct {
			Inner rebasedPorts `yaml:"inner"`
		}

		type rebasedList struct {
			Items []rebasedHolder `yaml:"items"`
		}

		type itemsHolder struct {
			Inner rebasedItems `yaml:"inner"`
		}

		type wildHolder struct {
			Inner wildItems `yaml:"inner"`
		}

		rebasedInput := stringtest.LinesLF(
			"inner:",
			"  ports:",
			"    0x10:",
			`      name: ""`,
		)

		// Each case decodes input without self-validation. It then places
		// the errors of SelfValidateValue of the whole value at `$`, and
		// those of the value at member at `$.member`. Both must bind as
		// the decode binds them.
		tcs := map[string]struct {
			decode func(t *testing.T, doc *niceyaml.Node) (any, any, error)
			input  string
			member string
			want   string
		}{
			"a map that decodes itself from a sequence keeps the names of its own check": {
				input: stringtest.LinesLF(
					"limits:",
					"  - {n: -1}",
					"  - {n: -2}",
				),
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v limitsHolder

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[limitsHolder](t.Context())

					return &v, v.Limits, err
				},
				member: "limits",
				want:   "f.yaml:1:1: $.limits.1.n: negative string-one",
			},
			"a map that decodes itself keeps the names of its own check": {
				input: stringtest.LinesLF(
					"ports:",
					"  0x10:",
					`    name: ""`,
				),
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v portsHolder

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[portsHolder](t.Context())

					return &v, v.Ports, err
				},
				member: "ports",
				want:   "f.yaml:1:1: $.ports.16.name: name is empty",
			},
			"a key that checks itself binds at the key the document spells": {
				input: stringtest.LinesLF(
					"m:",
					"  0x10: 1",
				),
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v keysHolder

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[keysHolder](t.Context())

					return &v, v.M, err
				},
				member: "m",
				want:   "f.yaml:2:3: $.m.0x10~: bad key",
			},
			"a key that checks itself places its error below the key": {
				input: stringtest.LinesLF(
					"m:",
					"  0x10: 1",
				),
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v pathKeys

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[pathKeys](t.Context())

					return &v, v.M, err
				},
				member: "m",
				want:   "f.yaml:2:3: $.m.0x10~.a: key below",
			},
			"names under the @ base of a rebase in a check": {
				input: rebasedInput,
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v rebasedHolder

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[rebasedHolder](t.Context())

					return &v, v.Inner, err
				},
				member: "inner",
				want: stringtest.JoinLF(
					"f.yaml:3:5: $.inner.ports.0x10: port is empty",
					"f.yaml:4:13: $.inner.ports.0x10.name: name is empty",
				),
			},
			"an @ base that names an entry by its decoded key misses it": {
				input: rebasedInput,
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v rebasedHolder

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					// A decode does not set the unexported field, so the
					// walk of SelfValidate stands in for the decode.
					v.Inner.byKey = true

					return &v, v.Inner, doc.SelfValidate(t.Context(), &v)
				},
				member: "inner",
				want:   "f.yaml:2:3: $.inner.ports.16.name: name is empty",
			},
			"names under an @ base of a rebase that ends in an index": {
				input: stringtest.LinesLF(
					"inner:",
					"  items:",
					`    - 0x10: ""`,
				),
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v itemsHolder

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[itemsHolder](t.Context())

					return &v, v.Inner, err
				},
				member: "inner",
				want:   `f.yaml:3:13: $.inner.items[0].0x10: item is empty`,
			},
			"names under an @ base of a rebase with a wildcard": {
				input: stringtest.LinesLF(
					"inner:",
					"  items:",
					"    - name: a",
				),
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v wildHolder

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[wildHolder](t.Context())

					return &v, v.Inner, err
				},
				member: "inner",
				want:   "f.yaml: $.inner.items[*].name: wild",
			},
			"names under the @ base of a rebase below an element": {
				input: stringtest.LinesLF(
					"items:",
					"  - inner:",
					"      ports:",
					"        0x10:",
					`          name: ""`,
				),
				decode: func(t *testing.T, doc *niceyaml.Node) (any, any, error) {
					t.Helper()

					var v rebasedList

					require.NoError(t, doc.DecodeInto(t.Context(), &v, niceyaml.WithSelfValidation(false)))

					_, err := doc.Decode[rebasedList](t.Context())

					return &v, v.Items, err
				},
				member: "items",
				want: stringtest.JoinLF(
					"f.yaml:4:9: $.items[0].inner.ports.0x10: port is empty",
					"f.yaml:5:17: $.items[0].inner.ports.0x10.name: name is empty",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("f.yaml"))

				whole, member, decoded := tc.decode(t, doc)
				require.EqualError(t, decoded, tc.want)

				err := niceyaml.SelfValidateValue(t.Context(), whole)
				require.EqualError(t, doc.Bind(niceyaml.Rebase(err, paths.Doc())), tc.want)

				err = niceyaml.SelfValidateValue(t.Context(), member)
				require.EqualError(t, doc.Bind(niceyaml.Rebase(err, paths.Doc().Child(tc.member))), tc.want)
			})
		}
	})
}
