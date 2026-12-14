package yamlscan

import (
	"strings"

	"github.com/goccy/go-yaml/token"
)

// coreTagPrefix is the prefix of the tags of the YAML core schema, which
// the "!!" handle names by default.
const coreTagPrefix = "tag:yaml.org,2002:"

// CoreTag returns the shorthand of text, the text of a tag, when text is a
// verbatim tag of the YAML core schema, such as "!!int" for
// "!<tag:yaml.org,2002:int>". It returns any other text unchanged.
//
// YAML reads a verbatim tag as the tag that it names, so
// "!<tag:yaml.org,2002:int> 3" reads as "!!int 3" does. Go-yaml compares
// the text of a tag with the shorthand, such as "!!int", so it reads a
// verbatim core tag as a local tag. So each reader of a tag passes its
// text through CoreTag before it compares the text with a
// [token.ReservedTagKeyword]. The token keeps the text as written.
//
// CoreTag reads the text alone. A "!!" tag under a "%TAG !!" directive
// with a custom prefix names a tag of that prefix. So a caller that reads
// directives must check for them itself.
func CoreTag(text string) token.ReservedTagKeyword {
	name, ok := strings.CutPrefix(text, "!<"+coreTagPrefix)
	if !ok {
		return token.ReservedTagKeyword(text)
	}

	name, ok = strings.CutSuffix(name, ">")
	if !ok {
		return token.ReservedTagKeyword(text)
	}

	return token.ReservedTagKeyword("!!" + name)
}
