package yamlencode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// errJSONText is the problem of text after the value of a JSON text.
var errJSONText = errors.New("text after the JSON value")

// JSONValue returns the value of data, the JSON of a MarshalJSON method,
// that the encoder writes under [UseJSONMarshaler]. It decodes the JSON
// with [encoding/json]. It returns a [MapSlice] for each object, with the
// keys in the order of the text, and an []any for each array.
//
// A number whose text holds none of ".", "e", and "E" is an integer.
// JSONValue returns it as an int64, or as a uint64 when only a uint64
// holds it. It returns every other number as a float64, so it returns 1e3
// and 1.0 as the float64 values 1000 and 1. JSONValue refuses an integer
// outside the range of int64 and uint64, such as 18446744073709551616. So
// it refuses the text that [json.Marshal] writes for some float64 values,
// such as 100000000000000000000 for 1e20. It refuses a number beyond the
// range of float64, such as 1e400.
//
// JSONValue refuses an object that repeats a key. It refuses data that is
// not exactly one JSON value, such as empty data or text after the value.
// The error of empty data, and of data that ends inside the value, matches
// [io.ErrUnexpectedEOF].
func JSONValue(data []byte) (any, error) {
	r := &jsonReader{dec: json.NewDecoder(bytes.NewReader(data)), data: data}
	r.dec.UseNumber()

	v, err := r.value()
	if err == nil {
		err = r.end()
	}

	if err != nil {
		return nil, fmt.Errorf("decode the JSON of a MarshalJSON method: %w", err)
	}

	return v, nil
}

// jsonReader reads the value of data, JSON text, with dec.
type jsonReader struct {
	dec  *json.Decoder
	data []byte
}

// end returns the problem of the text after the value that r read.
func (r *jsonReader) end() error {
	_, err := r.dec.Token()
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return err //nolint:wrapcheck // JSONValue wraps the error.
	default:
		return errJSONText
	}
}

// value returns the value of the next token of r, with the values inside
// it for the start of an object or an array.
func (r *jsonReader) value() (any, error) {
	tk, err := r.token()
	if err != nil {
		return nil, err
	}

	switch t := tk.(type) {
	case json.Delim:
		if t == '{' {
			return r.object()
		}

		return r.array()

	case json.Number:
		return jsonNumber(t)

	default:
		// A string, a bool, or nil.
		return t, nil
	}
}

// token returns the next token of r, inside the value of the data. The
// value is not done when the data ends there, so the error of a token at
// the end of the data matches [io.ErrUnexpectedEOF].
func (r *jsonReader) token() (json.Token, error) {
	tk, err := r.dec.Token()
	if err != nil && len(bytes.TrimSpace(r.data[r.dec.InputOffset():])) == 0 {
		return nil, io.ErrUnexpectedEOF
	}

	return tk, err //nolint:wrapcheck // JSONValue wraps the error.
}

// object returns the entries of the object whose "{" r read.
func (r *jsonReader) object() (MapSlice, error) {
	obj := MapSlice{}
	seen := map[string]bool{}

	for r.dec.More() {
		tk, err := r.token()
		if err != nil {
			return nil, err
		}

		key, _ := tk.(string) //nolint:errcheck // The decoder returns each key of an object as a string.
		if seen[key] {
			return nil, fmt.Errorf("mapping key %q already defined", key)
		}

		seen[key] = true

		v, err := r.value()
		if err != nil {
			return nil, err
		}

		obj = append(obj, MapItem{Key: key, Value: v})
	}

	_, err := r.token()
	if err != nil {
		return nil, err
	}

	return obj, nil
}

// array returns the elements of the array whose "[" r read.
func (r *jsonReader) array() ([]any, error) {
	arr := []any{}

	for r.dec.More() {
		v, err := r.value()
		if err != nil {
			return nil, err
		}

		arr = append(arr, v)
	}

	_, err := r.token()
	if err != nil {
		return nil, err
	}

	return arr, nil
}

// jsonNumber returns the value of n, as [JSONValue] describes.
func jsonNumber(n json.Number) (any, error) {
	text := n.String()
	if !strings.ContainsAny(text, ".eE") {
		i, err := strconv.ParseInt(text, 10, 64)
		if err == nil {
			return i, nil
		}

		u, err := strconv.ParseUint(text, 10, 64)
		if err == nil {
			return u, nil
		}

		return nil, fmt.Errorf("the JSON integer %s is outside the range of int64 and uint64", text)
	}

	f, err := n.Float64()
	if err != nil {
		return nil, fmt.Errorf("the JSON number %s is beyond the range of float64", text)
	}

	return f, nil
}
