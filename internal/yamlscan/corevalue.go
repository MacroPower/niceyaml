package yamlscan

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml/token"
)

// CoreValue returns the value that the decoder of internal/yamldecode
// reads for v, the value of a scalar, under the core tag that name names,
// as [NodeTag] returns it. The decoder converts v to the type of the tag,
// so "!!bool yes" gives true and "!!float 1e3" gives 1000. The core tag of
// binary data gives the bytes of the string of v, read as base64. The core
// tag of nulls gives nil. Every other tag gives v, so the caller applies
// the string tag. A collection tag, such as "!!seq", "!!omap", "!!map", or
// "!!set", gives v, which is nil for such a tag without content.
//
// CoreValue reports false when the decoder refuses v under the tag. The
// decoder returns a Go int for an integer that fits, and CoreValue returns
// an int64 or a uint64.
func CoreValue(name token.ReservedTagKeyword, v any) (any, bool) {
	switch name {
	case token.NullTag:
		return nil, true

	case token.IntegerTag:
		if s, ok := v.(string); ok {
			if num := token.ToNumber(s); num != nil && num.Type != token.NumberTypeFloat {
				v = num.Value
			}
		}

		switch v.(type) {
		case int64, uint64:
			return v, true
		}

		return nil, false

	case token.FloatTag:
		return scalarFloat(v)

	case token.BooleanTag:
		return scalarBool(v)

	case token.TimestampTag:
		if t, ok := v.(time.Time); ok {
			return t, true
		}

		if s, ok := v.(string); ok {
			return ParseTimestamp(s)
		}

		return nil, false

	case token.BinaryTag:
		if v == nil {
			return []byte{}, true
		}

		b, err := DecodeBase64(fmt.Sprint(v))

		return b, err == nil

	default:
		return v, true
	}
}

// timestampPattern matches each form of the regular expression defined at
// http://yaml.org/type/timestamp.html. It also allows spaces and tabs before
// a numeric zone, as in "2001-12-14 21:59:43.10 -5", the "space separated"
// example of that page. It allows a comma before the fraction, as Go's
// parser does. The groups hold the year, the month, the day, the hour, the
// minute, the second, the digits of the fraction, and the zone.
var timestampPattern = regexp.MustCompile(`^([0-9]{4})-([0-9]{1,2})-([0-9]{1,2})` +
	`(?:(?:[Tt]|[ \t]+)([0-9]{1,2}):([0-9]{1,2}):([0-9]{1,2})(?:[.,]([0-9]*))?` +
	`(?:[ \t]*(Z|[-+][0-9]{1,2}(?::[0-9]{2})?))?)?$`)

// ParseTimestamp reads s as a YAML timestamp. A time without a zone reads
// as UTC, and so does a date alone. It reports false when s does not match
// timestampPattern or names a date or a time that does not exist.
func ParseTimestamp(s string) (time.Time, bool) {
	m := timestampPattern.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}

	pad := func(field string) string {
		if len(field) == 1 {
			return "0" + field
		}

		return field
	}

	date := m[1] + "-" + pad(m[2]) + "-" + pad(m[3])
	if m[4] == "" {
		t, err := time.Parse(time.DateOnly, date)
		return t, err == nil
	}

	text := date + "T" + pad(m[4]) + ":" + pad(m[5]) + ":" + pad(m[6])
	if m[7] != "" {
		text += "." + m[7]
	}

	switch zone := m[8]; zone {
	case "", "Z":
		text += "Z"

	default:
		hour, minute, ok := strings.Cut(zone[1:], ":")
		if !ok {
			minute = "00"
		}

		text += zone[:1] + pad(hour) + ":" + minute
	}

	t, err := time.Parse(time.RFC3339Nano, text)

	return t, err == nil
}

// DecodeBase64 returns the bytes of text, the base64 text of a scalar
// under a binary tag. It ignores the spaces, tabs, and line breaks of the
// text. Any other character outside the standard base64 alphabet and
// missing padding give an error.
func DecodeBase64(text string) ([]byte, error) {
	//nolint:wrapcheck // The decoder reports the error under a message of its own.
	return base64.StdEncoding.DecodeString(strings.NewReplacer(" ", "", "\t", "").Replace(text))
}

// scalarBool returns v, the value of a scalar, as the decoder reads it
// under a bool tag.
func scalarBool(v any) (bool, bool) {
	text := strings.ToLower(fmt.Sprint(v))

	b, err := strconv.ParseBool(text)
	if err == nil {
		return b, true
	}

	switch text {
	case "yes":
		return true, true
	case "no":
		return false, true
	}

	return false, false
}

// scalarFloat returns v, the value of a scalar, as the decoder reads it
// under a float tag. It reports true only for a number and for a string
// that holds the text of an integer, a float, an infinity, or a NaN.
func scalarFloat(v any) (float64, bool) {
	switch vv := v.(type) {
	case int64:
		return float64(vv), true
	case uint64:
		return float64(vv), true
	case float64:
		return vv, true

	case string:
		switch vv {
		case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF":
			return math.Inf(1), true
		case "-.inf", "-.Inf", "-.INF":
			return math.Inf(-1), true
		case ".nan", ".NaN", ".NAN":
			return math.NaN(), true
		}

		if num := token.ToNumber(vv); num != nil {
			return scalarFloat(num.Value)
		}

		f, err := strconv.ParseFloat(vv, 64)
		if err == nil || errors.Is(err, strconv.ErrRange) {
			return f, true
		}
	}

	return 0, false
}
