package yamltest

import (
	"fmt"
	"slices"
	"strings"
)

// GenerateYAML creates YAML content with the given number of lines. Each
// line is a key-value pair: "key_N: value_N". A count of zero or less
// yields the empty string.
func GenerateYAML(lines int) string {
	return GenerateLines(lines, "key_%[1]d: value_%[1]d")
}

// GenerateLines creates content with the given number of lines. It formats
// each line with format and the index of the line, counted from 0, as the
// one argument. For example, three lines of "k%d: v" are "k0: v", "k1: v",
// and "k2: v". A count of zero or less yields the empty string.
func GenerateLines(lines int, format string) string {
	var sb strings.Builder

	for i := range lines {
		fmt.Fprintf(&sb, format+"\n", i)
	}

	return sb.String()
}

// FlowSequence creates a YAML flow sequence that lists item count times
// and then each element of tail, such as "[*a, *a, x]".
func FlowSequence(item string, count int, tail ...string) string {
	return "[" + strings.Join(append(slices.Repeat([]string{item}, count), tail...), ", ") + "]"
}

// AliasLevels creates YAML content whose key a lists the items l0 through
// l<levels>, each under an anchor of the same name. Item l0 is [x], and
// each later item lists ten aliases of the item before it. A copy of
// *l<levels> with every alias written out therefore holds 10^levels
// scalars.
func AliasLevels(levels int) string {
	var sb strings.Builder

	sb.WriteString("a:\n  - &l0 [x]\n")

	for level := 1; level <= levels; level++ {
		fmt.Fprintf(&sb, "  - &l%d %s\n", level, FlowSequence(fmt.Sprintf("*l%d", level-1), 10))
	}

	return sb.String()
}

// AliasChain creates YAML content with the keys c0 through c<links>, each
// under an anchor of the same name. Key c0 is [x], and each later key
// lists one alias of the key before it. The content nests at most two
// levels, but *c<links> written out in full nests links+1 levels
// of sequences.
func AliasChain(links int) string {
	var sb strings.Builder

	sb.WriteString("c0: &c0 [x]\n")

	for link := 1; link <= links; link++ {
		fmt.Fprintf(&sb, "c%d: &c%d [*c%d]\n", link, link, link-1)
	}

	return sb.String()
}

// MergeLevels creates YAML content with the keys m0 through m<levels>,
// each under an anchor of the same name. Key m0 is {a: x}, and each later
// key merges ten aliases of the key before it. A decode of the last key
// therefore reads m0 10^levels times.
func MergeLevels(levels int) string {
	var sb strings.Builder

	sb.WriteString("m0: &m0 {a: x}\n")

	for level := 1; level <= levels; level++ {
		fmt.Fprintf(&sb, "m%d: &m%d\n  <<: %s\n", level, level, FlowSequence(fmt.Sprintf("*m%d", level-1), 10))
	}

	return sb.String()
}

// WideMerge creates YAML content whose mapping b holds members keys, each
// spelled in hexadecimal and mapped to the value x. The mapping m holds a
// merge key that lists an alias to b and then members aliases to the
// mapping a. The mapping m does not write the keys of b itself. A lookup
// in m by the spelling of one of those keys therefore reads the whole list
// to tell which entry the spelling selects.
func WideMerge(members int) string {
	return WideMergeOf(members, "*a")
}

// WideMergeOf creates the YAML content of [WideMerge] with another merge
// list. The merge key of m lists the alias to b, then item members times,
// and then each element of tail, as [FlowSequence] writes them.
func WideMergeOf(members int, item string, tail ...string) string {
	var sb strings.Builder

	sb.WriteString("a: &a {z: 0}\nb: &b\n")

	for i := range members {
		fmt.Fprintf(&sb, "  %#x: x\n", 0x1000+i)
	}

	list := append(slices.Repeat([]string{item}, members), tail...)
	sb.WriteString("m:\n  <<: " + FlowSequence("*b", 1, list...) + "\n")

	return sb.String()
}

// AliasedMapping creates YAML content whose key defaults holds a mapping
// under the anchor d. The keys parameter is the number of entries in that
// mapping. The key services holds a mapping with one alias to d in each
// entry, and the aliases parameter is the number of those entries. A
// decode reads every entry of the first mapping one time for each alias.
// The two counts therefore set how far the aliases multiply the document.
func AliasedMapping(keys, aliases int) string {
	var sb strings.Builder

	sb.WriteString("defaults: &d\n")

	for i := range keys {
		fmt.Fprintf(&sb, "  k%d: v%d\n", i, i)
	}

	sb.WriteString("services:\n")

	for i := range aliases {
		fmt.Fprintf(&sb, "  s%d: *d\n", i)
	}

	return sb.String()
}

// AliasedScalar creates YAML content whose key a holds a scalar of size
// bytes under the anchor a. Its key l lists aliases elements, each an
// alias to a, in a block sequence that starts on the third line. A writer
// that writes each alias out in full repeats the scalar at every element.
func AliasedScalar(size, aliases int) string {
	return "a: &a " + strings.Repeat("x", size) + "\nl:\n" + strings.Repeat("  - *a\n", aliases)
}

// AliasKey creates YAML content whose key holds a mapping with the alias
// *l<level> as its one key and v as its value. A decode writes out an
// alias in a mapping key in full. After the content of [AliasLevels] for
// level or more levels, the key therefore holds an alias bomb that a
// decode expands:
//
//	input := yamltest.AliasLevels(7) + yamltest.AliasKey("kind", 7)
func AliasKey(key string, level int) string {
	return fmt.Sprintf("%s:\n  ? *l%d\n  : v\n", key, level)
}

// SchemaDirective returns body under a comment line that names ref as the
// schema of the document. When body is empty, it returns only the comment
// line, which has this form:
//
//	# yaml-language-server: $schema=<ref>
func SchemaDirective(ref, body string) string {
	return "# yaml-language-server: $schema=" + ref + "\n" + body
}
