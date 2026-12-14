package edit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// goyamlError is a problem of go-yaml with the value of a Set, such as a
// refusal of its parser of the YAML that a marshaler writes. It matches
// errEncoder, so the Set fails with [ErrEngine].
type goyamlError struct {
	err error
}

// goyamlProblem returns the problem of go-yaml that format describes, as a
// [*goyamlError].
func goyamlProblem(format string, args ...any) error {
	return &goyamlError{err: fmt.Errorf(format, args...)}
}

// Error returns the message of e.
func (e *goyamlError) Error() string {
	return e.err.Error()
}

// Unwrap returns the error behind e.
func (e *goyamlError) Unwrap() error {
	return e.err
}

// Is reports whether target is errEncoder.
func (e *goyamlError) Is(target error) bool {
	return target == errEncoder
}

// misreadProblem returns the problem of f, a misread of go-yaml in a text.
// The message names the text as what and then as that, as in "the YAML
// that the MarshalYAML method of T writes" and "that YAML". The problem is
// a [*goyamlError] of a [*misreadError], so its detail says what to write.
func misreadProblem(f misreadFound, what, that string) error {
	return &goyamlError{err: &misreadError{
		msg: fmt.Sprintf("go-yaml misreads %s: in %s, %s", what, that, f.msg),
		fix: f.fix,
	}}
}

// refusal returns the words of err, a refusal of go-yaml's parser of a
// text, with the place where the parser refuses it. The words name the
// text as text, as in "found an invalid key for this map at 2:1 of that
// YAML" for the text "that YAML".
func refusal(err error, text string) string {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return err.Error()
	}

	pos := syntax.Token.Position

	return fmt.Sprintf("%s at %d:%d of %s", syntax.Message, pos.Line, pos.Column, text)
}

// marshaledYAML returns the problem of doc, the YAML that the marshaler of
// v writes, or nil when the encoder reads one value from it. Name names
// the marshaler, as in "MarshalYAML method". Err is the error of the
// marshaler, which returns no problem, because the encode then fails with
// that error.
//
// The check parses doc as the encoder parses it, with
// [yamlencode.ParseDocument], so it refuses a text exactly when the parse
// of the encoder refuses it. Text of more than one document is the
// problem of the marshaler, because a value is one node, and the problem
// says so. So are a mapping that repeats a key, a "-" right after an
// anchor or a tag on its line, and a "-" that starts an entry inside a
// flow collection. So is a plain scalar there that starts with a "-"
// right before a flow indicator, and so is one that holds a flow
// indicator. So is a line of a flow collection that does not pass the
// indent of the block node that holds the collection. So is a line of a
// quoted scalar that does not pass the indent of the block node that
// holds the scalar. So are the name of an anchor or an alias that holds a
// flow indicator and a block scalar in a flow collection. So is a plain
// implicit key of a flow sequence on a line below its tag or anchor, as
// in "[&x\na: b]". So is a key on a line that continues a plain scalar in
// a flow collection, as [refusesCutKey] finds it. So is a second key of a
// single pair of a flow sequence, as in "[a: b\n c: d]", which the parser
// refuses with an error that matches [docparse.ErrFlowPair]. So is an
// entry right of the key of a single pair of a flow collection, on a line
// below the value of the pair. The text
// "[a: 'b'\n   c: d]" holds such an entry, as [refusesFlowEntry] finds it.
// So is an entry of a flow collection without a "," before it, right
// after a quoted scalar, a flow collection, an alias, or a plain scalar
// that a comment ends. The text "[x # c\n y]" holds such an entry, as
// [refusesMissingComma] finds it. YAML does not allow any of them.
//
// A refusal of a line that the parser nests deeper than YAML reads it, or
// of a line that the parser leaves out, comes after a tag or an anchor.
// The finder reads such a text, and marshaledYAML returns the instances
// that [Doc.valueInstances] finds in it, such as the anchor. A directive
// of the text is go-yaml's problem, because the encoder refuses it, as
// [directiveProblem] tells. Each other problem is go-yaml's, and it
// matches errEncoder. A panic of the parser is such a problem. So is a
// refusal of the parse that the marshaler is not at fault for, and so is
// text that does not hold a value, as a comment alone does. So is a
// refusal of the finder of a text that the parse takes, because the
// finder reads the comments that the parse leaves out. A comment ends a
// plain scalar in the parse too, so the parse, and not the finder,
// refuses an entry without a "," after a comment. After those
// checks, marshaledYAML returns the instances that the finder finds in
// the text, as valueInstances finds them, such as an anchor or an alias.
func marshaledYAML(v reflect.Value, name string, doc []byte, err error) ([]instance, error) {
	if err != nil {
		return nil, nil //nolint:nilerr // The encode fails with the error of the marshaler.
	}

	who := fmt.Sprintf("the %s of %T", name, v.Interface())
	typ := fmt.Sprintf("%T", v.Interface())

	_, err = yamlencode.ParseDocument(doc)
	if err != nil {
		return refusedYAML(who, typ, doc, err)
	}

	// The finder reads the text as it reads the user's text, so its words
	// name the places of the text of the marshaler.
	enc, err := encodedDoc(string(doc))
	if err != nil {
		return nil, goyamlProblem("go-yaml's parser refuses the YAML that %s writes, with its comments: %s",
			who, refusal(err, "that YAML"))
	}

	return enc.valueInstances(typ), nil
}

// refusedYAML returns the problem of doc, the YAML that who, the marshaler
// of a value of the type typ, writes, or the instances that the finder
// finds in doc. Err is the refusal of [yamlencode.ParseDocument] of doc.
// The problem is that of the marshaler or go-yaml's, as [marshaledYAML]
// describes.
func refusedYAML(who, typ string, doc []byte, err error) ([]instance, error) {
	var (
		enc  *Doc
		derr error
		read bool
	)

	// The finder reads the text as it reads the user's text, so its words
	// name the places of the text of the marshaler.
	finder := func() (*Doc, error) {
		if !read {
			enc, derr = encodedDoc(string(doc))
			read = true
		}

		return enc, derr
	}

	if directive, ok := errors.AsType[*yamlencode.DirectiveError](err); ok {
		return nil, directiveProblem(directive.Directive, who, typ)
	}

	switch {
	case errors.Is(err, yamlencode.ErrParserPanic):
		return nil, goyamlProblem("go-yaml's parser panicked on the YAML that %s writes: %v", who, err)
	case errors.Is(err, yamlencode.ErrNoNode):
		return nil, goyamlProblem("go-yaml's parser reads no value from the YAML that %s writes: %q", who,
			cut(string(doc)))

	case errors.Is(err, yamlencode.ErrDocuments):
		return nil, fmt.Errorf("%s writes more than one document, but a value is one node of YAML", who)
	case errors.Is(err, yamlencode.ErrMisnested), errors.Is(err, yamlencode.ErrDropped):
		// The parser misreads the lines after a tag or an anchor, and the
		// finder names the tag or the anchor.
		d, ferr := finder()
		if ferr == nil {
			found := d.valueInstances(typ)
			if len(found) > 0 {
				return found, nil
			}
		}
	}

	problem := refusedProblem(err, who)
	if problem != nil {
		return nil, problem
	}

	// The tokenizer cuts a plain scalar of a flow collection at a line that
	// holds a key where YAML refuses the scalar as that key. The parse also
	// refuses a second key of a single pair of a flow sequence, an entry
	// right of the key of such a pair below its value, and an entry right
	// after a whole node without a "," between them. A refusal of any of
	// them is the problem of the marshaler.
	if errors.Is(err, docparse.ErrFlowPair) || refusesCutKey(doc, err) || refusesMissingComma(doc, err) ||
		refusesFlowEntry(doc, err) {
		return nil, fmt.Errorf("%s writes YAML that YAML does not allow: %s", who, refusal(err, "that YAML"))
	}

	// YAML does not allow a mapping that repeats a key, so a refusal of
	// such a text is the problem of the marshaler. The finder takes a
	// repeated key, but it can refuse another token of the text that YAML
	// does not allow, and that refusal is the problem of the marshaler too.
	d, ferr := finder()

	problem = refusedProblem(ferr, who)
	if problem != nil {
		return nil, problem
	}

	if ferr == nil {
		if key, repeats := d.repeatedKey(); repeats {
			return nil, fmt.Errorf("%s writes a mapping that repeats the key %s, which YAML does not allow",
				who, cut(key))
		}
	}

	return nil, goyamlProblem("go-yaml's parser refuses the YAML that %s writes: %s", who,
		refusal(err, "that YAML"))
}

// refusedProblem returns the problem of the marshaler that who names, or
// nil. It returns the problem when err is a refusal of a token in the YAML
// of the marshaler that YAML does not allow, by [yamlencode.ParseDocument]
// or by the finder. Both refuse a "-" right after an anchor or a tag on
// its line and a "-" that starts an entry inside a flow collection. They
// also refuse a plain scalar there that starts with a "-" right before a
// flow indicator or that holds a flow indicator. They also refuse a line
// of a flow collection or of a quoted scalar that does not pass the indent
// of the block node that holds the collection or the scalar. They also
// refuse the name of an anchor or an alias that holds a flow indicator,
// and a block scalar in a flow collection. They also refuse a plain
// implicit key of a flow sequence on a line below its tag or anchor, as in
// "[&x\na: b]". The message of each such refusal names that token alone.
// YAML does not allow any of them, so the refusal is the problem of the
// marshaler.
func refusedProblem(err error, who string) error {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return nil
	}

	var what string

	switch syntax.Message {
	case docparse.AnchorSequenceMessage:
		what = `a "-" on the line of an anchor`
	case docparse.TagSequenceMessage:
		what = `a "-" on the line of a tag`
	case docparse.FlowSequenceMessage:
		what = `a "-" in a flow collection`
	case docparse.FlowIndicatorMessage:
		what = `a "-" before a flow indicator`
	case docparse.FlowScalarMessage:
		what = "a plain scalar that holds a flow indicator in a flow collection"
	case docparse.NameIndicatorMessage:
		what = "the name of an anchor or an alias that holds a flow indicator"
	case docparse.FlowBlockScalarMessage:
		what = "a block scalar in a flow collection"
	case docparse.FlowIndentMessage:
		what = "a line of a flow collection that does not pass the indent of the block node of the collection"
	case docparse.QuoteIndentMessage:
		what = "a line of a quoted scalar that does not pass the indent of the block node of the scalar"
	case docparse.SplitKeyMessage:
		what = "an implicit key of a flow sequence on a line below its tag or anchor"
	default:
		return nil
	}

	pos := syntax.Token.Position

	return fmt.Errorf("%s writes %s at %d:%d of that YAML, which YAML does not allow",
		who, what, pos.Line, pos.Column)
}

// refusesCutKey reports whether err, the refusal of
// [yamlencode.ParseDocument] of doc, YAML text, binds at a key that the
// tokenizer cut from a plain scalar of a flow collection. The tokenizer
// cuts the scalar where YAML refuses it as the key of a ":", as in
// "{x: y\n    z: w}". The tokens of the cut lines start each line right
// below a plain scalar, and the last of them is the key, which a "-" or
// "?" can open. The refusal binds at the key when it falls at a token from
// the first cut line up to the ":".
func refusesCutKey(doc []byte, err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return false
	}

	at := syntax.Token.Position.Offset
	tks := tokens.Tokenize(string(doc))
	depth := 0

	for i, tk := range tks {
		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			depth--
		default:
		}

		if depth <= 0 || !plainToken(tk) {
			continue
		}

		// Walk the cut lines below the scalar to the ":" of the key.
		j := i
		for j+1 < len(tks) && tks[j+1].Position.Line > tks[j].Position.Line {
			k := j + 1
			if t := tks[k].Type; (t == token.SequenceEntryType || t == token.MappingKeyType) && k+1 < len(tks) &&
				tks[k+1].Position.Line == tks[k].Position.Line {
				k++
			}

			if !plainToken(tks[k]) {
				break
			}

			j = k
		}

		if j > i && j+1 < len(tks) && tks[j+1].Type == token.MappingValueType &&
			at >= tks[i+1].Position.Offset && at <= tks[j+1].Position.Offset {
			return true
		}
	}

	return false
}

// refusesMissingComma reports whether err, the refusal of
// [yamlencode.ParseDocument] of doc, YAML text, binds at an entry of a flow
// collection that follows a whole node without a "," between them. The
// texts "[x # c\n y]" and "[\"a\"\n b]" hold such an entry. The message
// of the refusal asks for a "," or the end of the collection. The refusal
// falls at a token that starts a node: a scalar, a "[" or a "{", the "?"
// of an explicit key, an alias, an anchor, or a tag. The token before it,
// past every comment, ends a whole node: a quoted scalar, a "]" or a "}",
// or the name of an alias. YAML can fold the next line into a plain
// scalar, so a plain scalar ends a whole node here only when a comment
// follows it. A "-" or a ":" does not start a node, so the check does not
// match a refusal at one of them.
func refusesMissingComma(doc []byte, err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return false
	}

	if syntax.Message != "',' or ']' must be specified" && syntax.Message != "',' or '}' must be specified" {
		return false
	}

	at := syntax.Token.Position
	tks := tokens.Tokenize(string(doc))
	depth := 0

	for i, tk := range tks {
		if tk.Position != nil && tk.Position.Line == at.Line && tk.Position.Column == at.Column {
			return depth > 0 && startsNode(tk) && endsWholeNode(tks[:i])
		}

		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			depth--
		default:
		}
	}

	return false
}

// flowEntryMessage is the message of the refusal of a token right of the
// key of a single pair after the value of the pair.
const flowEntryMessage = "value is not allowed in this context. map key-value is pre-defined"

// refusesFlowEntry reports whether err, the refusal of
// [yamlencode.ParseDocument] of doc, YAML text, binds at an entry of a flow
// collection on a line below the value of a single pair, right of the key
// of the pair, as in "[a: 'b'\n   c: d]". YAML holds one value in such a
// pair, so the entries lack a ",". The parser refuses the entry because a
// token right of the key follows a whole value. The check requires a flow
// collection around the refused token, because the parser refuses some
// block text that YAML allows with the same message.
func refusesFlowEntry(doc []byte, err error) bool {
	syntax, ok := errors.AsType[*yaml.SyntaxError](err)
	if !ok || syntax.Token == nil || syntax.Token.Position == nil {
		return false
	}

	if syntax.Message != flowEntryMessage {
		return false
	}

	at := syntax.Token.Position
	depth := 0

	for _, tk := range tokens.Tokenize(string(doc)) {
		if tk.Position == nil || tk.Position.Line > at.Line ||
			tk.Position.Line == at.Line && tk.Position.Column >= at.Column {
			break
		}

		switch tk.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			depth--
		default:
		}
	}

	return depth > 0
}

// startsNode reports whether tk, a token of a flow collection, starts a
// node: a scalar, a "[" or a "{", the "?" of an explicit key, an alias, an
// anchor, or a tag.
func startsNode(tk *token.Token) bool {
	switch tk.Type {
	case token.SingleQuoteType, token.DoubleQuoteType, token.SequenceStartType, token.MappingStartType,
		token.MappingKeyType, token.AliasType, token.AnchorType, token.TagType:
		return true
	default:
		return plainToken(tk)
	}
}

// endsWholeNode reports whether the last token of tks, past every comment,
// ends a whole node: a quoted scalar, a "]" or a "}", or the name of an
// alias. YAML can fold the next line into a plain scalar, so a plain
// scalar ends a whole node only when a comment follows it. The tokenizer
// splits an alias into its "*" and the plain scalar of its name.
func endsWholeNode(tks token.Tokens) bool {
	comment := false

	i := len(tks) - 1
	for i >= 0 && tks[i].Type == token.CommentType {
		comment = true
		i--
	}

	if i < 0 {
		return false
	}

	switch tk := tks[i]; tk.Type {
	case token.SingleQuoteType, token.DoubleQuoteType, token.SequenceEndType, token.MappingEndType:
		return true
	default:
		alias := i > 0 && tks[i-1].Type == token.AliasType

		return plainToken(tk) && (comment || alias)
	}
}

// plainToken reports whether tk is the token of a plain scalar.
func plainToken(tk *token.Token) bool {
	return tk.Position != nil && (tk.Type == token.StringType || typedScalar(tk.Type))
}

// convertedJSON returns the problem of doc, the YAML that go-yaml converts
// js to, when go-yaml reads another value from doc than encoding/json reads
// from js. Js is the JSON of the MarshalJSON method of v. Go-yaml's
// conversion writes some values as YAML that reads as another value. For
// example, it writes the JSON string "\n" as a literal block that reads as
// "", and the JSON number 1e3 as a plain scalar that reads as a string. The
// problem matches errEncoder. A doc that go-yaml's decoder refuses returns
// no problem, because the check of the encoded text names that refusal.
func convertedJSON(v reflect.Value, js, doc []byte) error {
	dec := json.NewDecoder(bytes.NewReader(js))
	dec.UseNumber()

	var want, got any

	if dec.Decode(&want) != nil || yaml.Unmarshal(doc, &got) != nil {
		return nil //nolint:nilerr // The encode or the check of its text names the refusal.
	}

	if sameJSON(want, got) {
		return nil
	}

	return goyamlProblem("go-yaml converts the JSON %s that the MarshalJSON method of %T writes to the YAML %s, "+
		"which go-yaml reads as %s", cut(strings.TrimSpace(string(js))), v.Interface(),
		cut(strconv.Quote(string(doc))), shownCut(got))
}

// sameJSON reports whether y, a value that go-yaml's decoder reads, holds
// the value j that encoding/json reads with numbers as [json.Number]. Each
// number of y matches the number of j that it parses to.
func sameJSON(j, y any) bool {
	switch jv := j.(type) {
	case nil:
		return y == nil
	case bool, string:
		return j == y
	case json.Number:
		return sameNumber(jv, y)
	case []any:
		ys, ok := y.([]any)
		if !ok || len(ys) != len(jv) {
			return false
		}

		for i, e := range jv {
			if !sameJSON(e, ys[i]) {
				return false
			}
		}

		return true

	case map[string]any:
		ym, ok := y.(map[string]any)
		if !ok || len(ym) != len(jv) {
			return false
		}

		for k, e := range jv {
			ye, found := ym[k]
			if !found || !sameJSON(e, ye) {
				return false
			}
		}

		return true
	}

	return false
}

// sameNumber reports whether y, a number that go-yaml's decoder reads,
// is the number n. An integer y matches the integer n of the same value,
// so the JSON number -0 matches the 0 that go-yaml converts it to.
func sameNumber(n json.Number, y any) bool {
	i, isInt := new(big.Int).SetString(n.String(), 10)

	switch yv := y.(type) {
	case int64:
		return isInt && i.Cmp(big.NewInt(yv)) == 0

	case uint64:
		return isInt && i.Cmp(new(big.Int).SetUint64(yv)) == 0

	case float64:
		f, err := n.Float64()

		return err == nil && f == yv
	}

	return false
}

// directiveProblem returns the problem of dir, a directive of the YAML that
// who, the marshaler of a value of the type typ, writes. Go-yaml's parser
// reads a directive as a document of its own, and the encoder refuses YAML
// with a directive, before or after its value. The problem
// is a [*goyamlError] of a [*misreadError], so its detail tells the author
// of the program to return the YAML without directives.
func directiveProblem(dir *ast.DirectiveNode, who, typ string) error {
	name, _ := astnode.Name(dir.Name)
	at := ""

	if tk := dir.Start; tk != nil && tk.Position != nil {
		at = fmt.Sprintf(" at %d:%d of that YAML", tk.Position.Line, tk.Position.Column)
	}

	return &goyamlError{err: &misreadError{
		msg: fmt.Sprintf("the YAML that %s writes holds the directive %%%s%s, and the "+
			"encoder refuses YAML with a directive", who, name, at),
		fix: fmt.Sprintf("return the YAML of %s without directives", typ),
	}}
}

// repeatedKey returns the text of the first key of the current text that
// repeats a key before it in its mapping, as go-yaml's decoder reads each
// key alone into any. It reports false when no mapping repeats a key, as
// for the keys 1.0 and "1.0", which the decoder reads as a float and a
// string.
func (d *Doc) repeatedKey() (string, bool) {
	var key string

	plain := d.keyReader().Plain()

	d.inspect(func(n ast.Node) bool {
		m, ok := n.(*ast.MappingNode)
		if !ok || key != "" {
			return key == ""
		}

		var seen []any

		for _, e := range m.Values {
			node := ast.Node(e.Key)
			if explicit, ok := node.(*ast.MappingKeyNode); ok {
				node = explicit.Value
			}

			if astnode.IsNil(node) {
				continue
			}

			k, err := plain.Value(node)
			if err != nil {
				continue
			}

			if slices.ContainsFunc(seen, func(s any) bool { return reflect.DeepEqual(s, k) }) {
				key, _ = astnode.ScalarText(e.Key)

				return false
			}

			seen = append(seen, k)
		}

		return true
	})

	return key, key != ""
}
