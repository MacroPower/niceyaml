package format

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/blankline"
	"go.jacobcolvin.com/niceyaml/internal/bom"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// FormatNodeWithResolvedAlias formats n with each alias written out as the
// content of its anchor. The names in open are the anchors whose values hold
// n. An alias to one of them, or to an anchor that the formatter is writing
// out, reads as null, as the decoder reads it.
//
// The function key returns the key of anchorNodeMap and of open for the
// anchor that an alias reads. An alias that key binds to a null node that
// holds the token of the alias reads as null.
//
// The budget, when it is not nil, bounds the text that the formatter
// writes for aliases, as [Budget] describes. After a bound of budget has run
// out, the formatter does not write another alias.
//
// The formatter looks up what it writes for each token in origins. When no
// element holds the first token of n or the token before it, the formatter
// reads every token of the parse of n into the first element. The token
// before it counts, because the parser puts a "?" without text in front of
// a flow collection that is a key of a block mapping, as in "[a]: b". The
// result of [ReadOrigins] can lack such a "?". It can also lack the null that
// the parser inserts for an empty key, as in ": a". When n starts at such a
// null, an element that holds the token after the null is enough. The same
// rules apply to the anchor of each alias that the formatter writes out.
//
// A caller that formats many nodes of one parse hands in the same first
// element each time. The formatter does not write to the other elements,
// which come from [ReadOrigins], so callers on several goroutines can share
// them. With an empty list, the formatter reads each parse for this call
// alone.
//
// The function tagText can be nil. Otherwise it returns the text that the
// formatter writes in place of the text of a tag token, or false to keep
// the text of the token. The text that FormatNodeWithResolvedAlias returns
// does not hold a %TAG directive. So tagText returns the verbatim form of
// each tag whose handle a %TAG directive of its document declares.
func FormatNodeWithResolvedAlias(n ast.Node, anchorNodeMap map[string]ast.Node, open map[string]struct{}, key func(*ast.AliasNode) string, budget *Budget, origins []*Origins, tagText func(*token.Token) (string, bool)) string {
	tk := getFirstToken(n)
	if tk == nil {
		return ""
	}
	skip := valueColonComment(n)
	formatter := newFormatter(tk, hasComment(n, skip), origins...)
	formatter.move(skip)
	formatter.anchorNodeMap = anchorNodeMap
	formatter.aliasKey = key
	formatter.budget = budget
	formatter.tagText = tagText
	formatter.expanding = make(map[string]bool, len(open))
	for name := range open {
		formatter.expanding[name] = true
	}
	return formatter.format(n)
}

// Budget bounds the text that [FormatNodeWithResolvedAlias] writes for
// aliases. After the formatter has written the text of an alias, it takes
// the length of that text, indent included, off Bytes. It first subtracts
// the bytes that the aliases inside the text took, so each byte of alias
// text counts once. The inner aliases of a nested expansion take their text
// before the outer alias builds its own.
//
// The formatter counts the levels of each mapping and sequence that it
// enters, from the node that it formats, through the content of each
// alias. A level past Depth inside the text of an alias runs out the
// depth bound.
type Budget struct {
	// Alias is the outermost alias that the formatter was writing when a
	// bound ran out, or nil while no bound has run out.
	Alias *ast.AliasNode
	// Bytes is the count of bytes that the formatter can still write for
	// aliases. The text bound has run out when Bytes is negative.
	Bytes int
	// Depth is the highest count of levels that the text of an alias can
	// nest.
	Depth int
	// Whole reports that the node that the formatter formats is itself
	// the text of an alias, such as a node that the decoder reached
	// through an alias. Each level of that node then counts as a level
	// of alias text. The caller charges the rest of the text of the node.
	Whole bool
	// Deep reports that the depth bound has run out.
	Deep bool
}

// Spent reports whether a bound of b has run out.
func (b *Budget) Spent() bool {
	return b.Bytes < 0 || b.Deep
}

// charge takes the text of an alias, size bytes, off the budget of f, less
// the bytes that the aliases inside it took since f had written start
// bytes of alias text. It records the outermost alias that f writes when
// the text bound runs out.
func (f *Formatter) charge(size, start int) {
	if f.budget == nil {
		return
	}
	cost := size - (f.charged - start)
	if cost < 0 {
		cost = 0
	}
	f.charged += cost
	spent := f.budget.Spent()
	f.budget.Bytes -= cost
	if !spent && f.budget.Spent() {
		f.budget.Alias = f.outer
	}
}

// enterLevel counts one level of a mapping or a sequence that f enters,
// and returns the function that leaves it. Inside the text of an alias, a
// level past the depth bound of the budget of f runs out that bound.
func (f *Formatter) enterLevel() func() {
	f.level++
	if b := f.budget; b != nil && !b.Spent() && (f.aliases > 0 || b.Whole) && f.level > b.Depth {
		b.Deep, b.Alias = true, f.outer
	}
	return func() { f.level-- }
}

func FormatNode(n ast.Node) string {
	tk := getFirstToken(n)
	if tk == nil {
		return ""
	}
	skip := valueColonComment(n)
	f := newFormatter(tk, hasComment(n, skip))
	f.move(skip)
	return f.format(n)
}

// valueColonComment returns the comment that the parser moves from the
// colon of a pair onto a node of n, when n is the value of that pair. It
// returns nil when it does not find such a comment. The parser gives the
// line comment of the ":" of an implicit key whose value starts on a later
// line to a node of the value, as in "k: # c\n  v". The comment belongs to
// the line of the key, so the text of the value leaves it out. Between the
// ":" and the value, the comment can have comment lines, anchors, and tags
// after it.
func valueColonComment(n ast.Node) []*ast.CommentNode {
	first := getFirstToken(n)
	if first == nil {
		return nil
	}
	for tk := first.Prev; tk != nil; tk = tk.Prev {
		switch {
		case tk.Type == token.CommentType:
			if colon := tk.Prev; colon != nil && colon.Type == token.MappingValueType &&
				colon.Position.Line == tk.Position.Line {
				if cm := heldComment(n, tk); cm != nil {
					return []*ast.CommentNode{cm}
				}
				return nil
			}
		case tk.Type == token.AnchorType, tk.Type == token.TagType,
			tk.Prev != nil && tk.Prev.Type == token.AnchorType:
		default:
			return nil
		}
	}
	return nil
}

// colonComment returns the comment that the parser moves from the colon of
// n onto a node of the value of n, as valueColonComment describes, or nil.
// It returns nil when the formatter has moved that comment already.
func (f *Formatter) colonComment(n *ast.MappingValueNode) *ast.CommentNode {
	colon := n.Start
	if colon == nil || colon.Type != token.MappingValueType {
		return nil
	}
	tk := colon.Next
	if tk == nil || tk.Type != token.CommentType || tk.Position.Line != colon.Position.Line {
		return nil
	}
	cm := heldComment(n.Value, tk)
	if cm == nil || f.moved[cm.Token] {
		return nil
	}
	return cm
}

// heldComment returns the comment whose token is tk, when n holds it or
// the node under the anchors and the tags of n holds it, or nil. The name
// of an anchor or an alias can hold it too. A node holds the comments
// that the parser moved off it, as yamlparse.ValueComment gives them.
func heldComment(n ast.Node, tk *token.Token) *ast.CommentNode {
	for n != nil {
		if g := yamlparse.ValueComment(n); g != nil {
			for _, cm := range g.Comments {
				if cm != nil && cm.Token == tk {
					return cm
				}
			}
		}
		switch v := n.(type) {
		case *ast.AnchorNode:
			if cm := heldComment(v.Name, tk); cm != nil {
				return cm
			}
			n = v.Value
		case *ast.TagNode:
			n = v.Value
		case *ast.AliasNode:
			n = v.Value
		default:
			return nil
		}
	}
	return nil
}

func FormatFile(file *ast.File) string {
	if len(file.Docs) == 0 {
		return ""
	}
	tk := getFirstToken(file.Docs[0])
	if tk == nil {
		return ""
	}
	return newFormatter(tk, hasCommentFile(file)).formatFile(file)
}

func hasCommentFile(f *ast.File) bool {
	for _, doc := range f.Docs {
		if hasComment(doc.Body, nil) {
			return true
		}
	}
	return false
}

// hasComment reports whether a node of n holds a comment that skip does
// not hold. The value of a block scalar counts as a part of the block
// scalar.
func hasComment(n ast.Node, skip []*ast.CommentNode) bool {
	if n == nil {
		return false
	}
	switch nn := n.(type) {
	case *ast.DocumentNode:
		return hasComment(nn.Body, skip)
	case *ast.NullNode:
		return holdsComment(yamlparse.ValueComment(nn), skip)
	case *ast.BoolNode:
		return holdsComment(yamlparse.ValueComment(nn), skip)
	case *ast.IntegerNode:
		return holdsComment(yamlparse.ValueComment(nn), skip)
	case *ast.FloatNode:
		return holdsComment(yamlparse.ValueComment(nn), skip)
	case *ast.StringNode:
		return holdsComment(yamlparse.ValueComment(nn), skip)
	case *ast.InfinityNode:
		return holdsComment(yamlparse.ValueComment(nn), skip)
	case *ast.NanNode:
		return holdsComment(yamlparse.ValueComment(nn), skip)
	case *ast.LiteralNode:
		return holdsComment(yamlparse.ValueComment(nn), skip) || nn.Value != nil && holdsComment(nn.Value.Comment, skip)
	case *ast.DirectiveNode:
		if holdsComment(nn.Comment, skip) {
			return true
		}
		for _, value := range nn.Values {
			if hasComment(value, skip) {
				return true
			}
		}
	case *ast.TagNode:
		if holdsComment(nn.Comment, skip) {
			return true
		}
		return hasComment(nn.Value, skip)
	case *ast.MappingNode:
		if holdsComment(yamlparse.ValueComment(nn), skip) || nn.FootComment != nil {
			return true
		}
		for _, value := range nn.Values {
			if holdsComment(value.Comment, skip) || yamlparse.ValueFootComment(value) != nil {
				return true
			}
			if hasComment(value.Key, skip) {
				return true
			}
			if hasComment(value.Value, skip) {
				return true
			}
		}
	case *ast.MappingKeyNode:
		if holdsComment(nn.Comment, skip) {
			return true
		}
		return hasComment(nn.Value, skip)
	case *ast.MergeKeyNode:
		return holdsComment(nn.Comment, skip)
	case *ast.SequenceNode:
		if holdsComment(yamlparse.ValueComment(nn), skip) || nn.FootComment != nil {
			return true
		}
		for _, entry := range nn.Entries {
			if holdsComment(entry.Comment, skip) || entry.HeadComment != nil || entry.LineComment != nil {
				return true
			}
			if hasComment(entry.Value, skip) {
				return true
			}
		}
	case *ast.AnchorNode:
		if holdsComment(nn.Comment, skip) {
			return true
		}
		if hasComment(nn.Name, skip) || hasComment(nn.Value, skip) {
			return true
		}
	case *ast.AliasNode:
		if holdsComment(nn.Comment, skip) {
			return true
		}
		if hasComment(nn.Value, skip) {
			return true
		}
	}
	return false
}

// holdsComment reports whether g holds a comment that skip does not
// hold.
func holdsComment(g *ast.CommentGroupNode, skip []*ast.CommentNode) bool {
	if g == nil {
		return false
	}
	for _, cm := range g.Comments {
		if !slices.Contains(skip, cm) {
			return true
		}
	}
	return len(g.Comments) == 0
}

func getFirstToken(n ast.Node) *token.Token {
	if n == nil {
		return nil
	}
	switch nn := n.(type) {
	case *ast.DocumentNode:
		if nn.Start != nil {
			return nn.Start
		}
		return getFirstToken(nn.Body)
	case *ast.NullNode:
		return nn.Token
	case *ast.BoolNode:
		return nn.Token
	case *ast.IntegerNode:
		return nn.Token
	case *ast.FloatNode:
		return nn.Token
	case *ast.StringNode:
		return nn.Token
	case *ast.InfinityNode:
		return nn.Token
	case *ast.NanNode:
		return nn.Token
	case *ast.LiteralNode:
		return nn.Start
	case *ast.DirectiveNode:
		return nn.Start
	case *ast.TagNode:
		return nn.Start
	case *ast.MappingNode:
		if nn.IsFlowStyle {
			return nn.Start
		}
		if len(nn.Values) == 0 {
			return nn.Start
		}
		return getFirstToken(nn.Values[0].Key)
	case *ast.MappingKeyNode:
		return nn.Start
	case *ast.MergeKeyNode:
		return nn.Token
	case *ast.SequenceNode:
		return nn.Start
	case *ast.AnchorNode:
		return nn.Start
	case *ast.AliasNode:
		return nn.Start
	}
	return nil
}

type Formatter struct {
	existsComment bool
	// origins holds what the formatter looks up about each token, as
	// FormatNodeWithResolvedAlias takes it. The first element is the only
	// one that the formatter writes to, as readParse does.
	origins       []*Origins
	anchorNodeMap map[string]ast.Node
	expanding     map[string]bool
	ends          map[string]scalarEnd
	collections   map[string]bool
	aliasKey      func(*ast.AliasNode) string
	budget        *Budget
	// charged counts the bytes of alias text that the formatter took off
	// budget. level counts the mappings and the sequences around the
	// node that the formatter writes, from the node that it formats.
	// outer is the outermost alias that the formatter is writing, or wrote
	// last.
	charged int
	level   int
	outer   *ast.AliasNode
	// tagText returns the text that the formatter writes in place of the
	// text of a tag token, as FormatNodeWithResolvedAlias takes it, or nil.
	// The formatted text does not hold a %TAG directive, because go-yaml
	// refuses a text with two of them. Under a "%TAG !!" directive, go-yaml
	// also reads the scalar after a tag as a string.
	tagText func(*token.Token) (string, bool)
	// aliases counts the aliases that the formatter is writing out.
	aliases int
	// flow counts the flow collections that hold the node that the
	// formatter writes.
	flow int
	// flowSequences holds an entry for each flow collection that
	// formatMapping and formatSequence write around the node that the
	// formatter writes, from the outermost in. An entry is true for a flow
	// sequence.
	flowSequences []bool
	// keyFlow counts the steps of flow that formatKeyText adds for the
	// anchor of an alias key. That text sits in a block mapping, not in a
	// flow collection.
	keyFlow int
	// flowIndent is the indent of each line that flowProps starts in the
	// flow text of an anchor. flowLead shifts that text by the indent of
	// the line of its alias. Each such line then starts at the column of
	// the alias, or at the column of an outer alias when that column lies
	// further right. flowLead starts the line after the comments of the
	// name of an inner anchor at that column too, or further right. The
	// parser reads a line of a flow collection only when the line is
	// indented past the block node that holds the collection. The column
	// of each alias in the collection lies past that node.
	flowIndent int
	// keyProps reports whether the flow text that the formatter writes is
	// a scalar under the `?` of an explicit key, with its props. That is
	// the anchor of an alias under such a `?`, or an explicit key of a
	// flow mapping in the flow text of an anchor. The parser reads such a
	// key only when its props share the line of the scalar. So
	// flowComment adds the line comment of each tag and of each anchor
	// name there to keyLead. flowLead and formatFlowKey write those
	// comments before the props, as formatTagAboveNode does.
	keyProps bool
	keyLead  []*ast.CommentNode
	// implicitKey counts the implicit keys that hold the node that the
	// formatter writes. An implicit key sits on one line, so an alias
	// there leaves out the comments after the name of its anchor.
	implicitKey int
	// following counts the block collections around the node that the
	// formatter writes whose text holds an entry after that node. At 0, no
	// entry of a block collection follows the node, but the value of an
	// explicit key that holds the node can follow it.
	following int
	// lineEnded reports whether the text of an alias that the formatter
	// wrote last ends its line, as the content of a block scalar does.
	lineEnded bool
	// aliasEnds holds the results of nodeUnderAliases by the key of each
	// anchor that it followed.
	aliasEnds map[string]aliasEnd
	// commentIndent is the indent of the alias whose text ends its line,
	// when the formatter has written only comments after that text. It is
	// -1 otherwise. A comment line deeper than the alias reads as the
	// content of a block scalar that ends the text of the alias. When the
	// alias leads to a block scalar that the text keeps in block form,
	// commentIndent is the column of the block collection that holds the
	// alias. No line at that column reads as content.
	commentIndent int
	// moved holds the tokens of the comments that the formatter wrote
	// ahead of the entry of a flow collection that holds them. The
	// formatter leaves them out of the text of that entry. The comments
	// that yamlparse.ValueComment gives back are new nodes for the tokens
	// that the parser moved, so the formatter marks the tokens.
	moved map[*token.Token]bool
	// dropped maps the last token of a value to the line comment of the
	// value that the parser dropped. The formatter writes that comment
	// after the token.
	dropped map[*token.Token]*token.Token
	// held holds the comment tokens of the nodes that the formatter
	// writes, which include the nodes of each anchor that an alias writes
	// out.
	held map[*token.Token]bool
	// written holds the comments that the formatter has written, whether or
	// not a node holds them, except those that unwriteLead took out again.
	// It leaves out the comment lines that unreadLead writes, which
	// leadWritten holds, and the line comments that dropped holds.
	written map[*token.Token]bool
	// spent counts, for each token, line breaks at the start of its text
	// from textOf, as spend records them. They belong to the comments before
	// the token that the formatter wrote although no node holds them.
	spent map[*token.Token]int
	// unread holds the tokens of the flow collections that the formatter
	// is writing, as markUnread, entryComma, formatFlowMappingEntry, and
	// closingBrace mark them. The formatter writes the comment lines right
	// before one of them in their place, as unreadLead finds them.
	unread map[*token.Token]bool
	// leadWritten holds each comment line that unreadLead wrote in its
	// place. A node that holds such a line leaves it out of its text.
	leadWritten map[*token.Token]bool
	// pair is the single pair of a flow sequence that the formatter
	// writes as the root of its text, as flowSequencePair finds it, until
	// pairText writes it. It is nil otherwise.
	pair *ast.MappingValueNode
	// pairIndent is the count of spaces that pairText puts before the
	// leftmost line of each group of lines of pair.
	pairIndent int
	// openPair reports whether formatMapping wrote the "{" of a pair of a
	// flow sequence that the document writes without braces. The flow
	// sequence writes the "}" before its next entry or its end.
	openPair bool
	// mergeKey is the plain "<<" under a tag or an alias of the key that
	// formatKeyText writes, or a longer plain key such as "b<<" or "<<:",
	// as mergeKeyNode finds it. It can also be a plain "<<" that a caller
	// of quoteMergeKey gives. It is nil otherwise. Go-yaml reads a merge
	// key there, so flowPlain quotes the scalar.
	mergeKey *ast.StringNode
	// mergePair is the pair of the key that formatKeyText writes, while
	// mergeKey holds the scalar of that key. It is nil otherwise.
	mergePair *ast.MappingValueNode
	// movedPair is the pair that collectionTagBeforeKey reported last, whose
	// key starts the line after the tag of its mapping. movedColumn is the
	// column of the key on that line, counted from 0.
	movedPair   *ast.MappingValueNode
	movedColumn int
	// underMerge reports whether the innermost pair that the formatter
	// writes has a merge key, as enterPair sets it. The value of that pair
	// is then a mapping that the decoder merges, or a sequence of them.
	underMerge bool
	// block is the column, counted from 0, of the block collection that
	// holds the node that the formatter writes, in the document of the
	// node. At the root of the text, it is the indent that the formatter
	// takes off each line.
	block int
	// entryText is the text that the formatter wrote for the entries of
	// a block mapping before the entry that it writes next, as
	// formatMapping sets it. formatMappingValue reads it and sets it to
	// "", so a pair outside such a loop reads "".
	entryText string
	// keyLiteral is the block scalar that is the node of the explicit key
	// that formatMappingKey writes, past the anchors and the tags of the
	// key. It is nil for any other key, and for a scalar that writtenQuoted
	// reports. formatLiteral writes that scalar double-quoted.
	keyLiteral *ast.LiteralNode
	// keyPair is the pair of a block mapping that formatMappingValue
	// writes, for anchoredKeyBeforeContinuedValue to find the value of a key.
	// It is nil otherwise.
	keyPair *ast.MappingValueNode
	// laterPair is the pair that formatMapping writes last when that pair
	// is not the first of its block mapping, and nil otherwise.
	// firstKeyUnderTag reads it.
	laterPair *ast.MappingValueNode
	// verbatimKeyTags makes tagValue write the verbatim form that
	// verbatimKeyTag returns for a tag, while the formatter writes a key
	// that scalarKey reports.
	verbatimKeyTags bool
	// keyStart is the `?` of the explicit key of an entry of a block
	// mapping that the formatter writes. keyLine is the text that the
	// formatter wrote before that `?` on its line. markKey records both.
	keyStart *token.Token
	keyLine  string
	// liftedTag is a tag that the formatter writes before the scalar of
	// the token lifted, and not in its own place, as liftsTag
	// reports. scalarOrigin writes it.
	liftedTag string
	lifted    *token.Token
	// liftedText is the text that takes the place of the text of lifted,
	// when it is not empty, as liftedScalar writes it. The text that
	// commentedNull lifts holds its tag, so liftedTag is empty there.
	liftedText string
	// aliasTag is the tag right before the alias that the formatter
	// writes next, when liftsAliasTag reports the tag. formatAliasHead
	// writes the tag before the scalar of the anchor of the alias, in
	// place of the props of the anchor.
	aliasTag *ast.TagNode
	// quoted is the token of the plain scalar that origin writes
	// double-quoted, as quotedScalar or indicatorScalar reports it. It is
	// also the token of a string, or the header of a block scalar, that
	// quotedText takes the place of.
	quoted *token.Token
	// quotedText is the text that taggedText returns for the scalar of
	// quoted. It is empty when origin quotes the value of quoted.
	quotedText string
}

// commentLead holds the comments right before a token that follows a
// comment line.
type commentLead struct {
	// text holds the text of each comment that starts a line below the
	// token before them.
	text string
	// lines holds each comment that starts a line below the token before
	// them, the comments whose text is in text.
	lines []*token.Token
	// inline holds each comment on the line of the token before them. Its
	// line breaks come before text.
	inline []*token.Token
	// prev is the token before them.
	prev *token.Token
}

// Origins holds what a [Formatter] looks up about each token of the parses
// that it has read. The zero value does not hold any token.
type Origins struct {
	// texts holds the text that the formatter writes for each token.
	texts map[*token.Token]string
	// leads holds the comments right before each token that follows a
	// comment line.
	leads map[*token.Token]commentLead
	// flowEnds holds the token that flowEnd returns for each token.
	flowEnds map[*token.Token]*token.Token
	// crlf reports whether the document holds a CRLF, also in a token that
	// the parser drops.
	crlf bool
	// lineBreaks holds the line break that ends the line of each token of
	// a parse when crlf is true or a token of the parse holds a CRLF. It
	// holds "" when the parse ends without a line break after the token.
	// It does not hold the tokens of other parses.
	lineBreaks map[*token.Token]string
}

// ReadOrigins returns the [Origins] of the parse that holds tk. The parser
// can insert a null in front of another token, as in "{a: , b: 1}", and a "?"
// without text in front of a flow collection key, as in "[a]: b". The token
// before such a null or "?" does not link to it. So the result does not hold
// a null or a "?" that follows tk in this way. The result for a nil tk does
// not hold any token.
//
// The crlf parameter reports whether the document of the parse holds a CRLF.
// The parser drops some tokens, such as a "..." marker, so the only CRLF of
// the document can sit in a token that the links from tk do not reach.
//
// Any number of calls of [FormatNodeWithResolvedAlias] can share the result
// when it is not the first element of their lists, because they do not write
// to it there.
func ReadOrigins(tk *token.Token, crlf bool) *Origins {
	o := &Origins{crlf: crlf}
	if tk != nil {
		o.read(tk)
	}
	return o
}

// read adds to o each token of the parse that holds tk. It starts at the
// first token that the links back from tk reach, and it follows the links
// forward from there.
func (o *Origins) read(tk *token.Token) {
	o.makeMaps()
	for tk.Prev != nil {
		tk = tk.Prev
	}
	o.readFlowEnds(tk)
	o.texts[tk] = lineBlanks(tk)
	o.readLineBreaks(tk)

	var last *token.Token
	if tk.Type != token.CommentType {
		last = tk
	}
	var (
		origin string
		lead   commentLead
		below  bool
	)
	for tk.Next != nil {
		tk = tk.Next
		if tk.Type == token.CommentType {
			origin += commentBreaks(tk)
			if startsBelow(tk, last) {
				lead.text += lineBlanks(tk)
				lead.lines = append(lead.lines, tk)
				lead.prev = last
				below = true
			} else {
				lead.inline = append(lead.inline, tk)
			}
			continue
		}
		origin += lineBlanks(tk)
		o.texts[tk] = origin
		if below {
			o.leads[tk] = lead
		}
		origin, lead, below = "", commentLead{}, false
		last = tk
	}
}

// readLineBreaks adds to o the line break that ends the line of first and of
// each token after it. It adds them only when one of these tokens or a token
// that the parser dropped holds a CRLF. It reads the tokens from the last to
// the first, so its cost does not depend on the length of a line.
func (o *Origins) readLineBreaks(first *token.Token) {
	var (
		tks  []*token.Token
		crlf = o.crlf
	)
	for tk := first; tk != nil; tk = tk.Next {
		tks = append(tks, tk)
		crlf = crlf || strings.Contains(tk.Origin, "\r\n")
	}
	if !crlf {
		return
	}
	var next string
	for _, tk := range slices.Backward(tks) {
		o.lineBreaks[tk] = next
		if !strings.ContainsAny(tk.Origin, "\r\n") {
			continue
		}
		if end := tk.Origin[len(strings.TrimRight(tk.Origin, " \t\r\n")):]; strings.ContainsAny(end, "\r\n") {
			o.lineBreaks[tk] = lineBreakIn(end)
		}
		next = lineBreakIn(tk.Origin)
	}
}

// makeMaps creates the maps of o when o does not have them.
func (o *Origins) makeMaps() {
	if o.texts == nil {
		o.texts = make(map[*token.Token]string)
		o.leads = make(map[*token.Token]commentLead)
		o.flowEnds = make(map[*token.Token]*token.Token)
		o.lineBreaks = make(map[*token.Token]string)
	}
}

// readFlowEnds adds to o the result of flowEnd for first and for each token
// after it. It reads the tokens one time, from the last to the first.
func (o *Origins) readFlowEnds(first *token.Token) {
	var tks []*token.Token
	for tk := first; tk != nil; tk = tk.Next {
		tks = append(tks, tk)
	}
	// open holds the closing brackets after the token that the loop reads,
	// which no opening bracket after that token pairs with. The last of
	// them is the nearest, and it closes the collection of the token.
	var open []*token.Token
	for _, tk := range slices.Backward(tks) {
		switch tk.Type {
		case token.SequenceEndType, token.MappingEndType:
			open = append(open, tk)
		case token.SequenceStartType, token.MappingStartType:
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
		}
		var end *token.Token
		if len(open) > 0 {
			end = open[len(open)-1]
		}
		o.flowEnds[tk] = end
		if tk.Type == token.DocumentHeaderType || tk.Type == token.DocumentEndType {
			// The tokens before the marker belong to another document.
			open = nil
		}
	}
}

// newFormatter returns a Formatter that looks its tokens up in origins, as
// FormatNodeWithResolvedAlias describes the list. It calls readParse for tk,
// which reads the parse of tk when origins does not hold it yet.
func newFormatter(tk *token.Token, existsComment bool, origins ...*Origins) *Formatter {
	if len(origins) == 0 {
		origins = []*Origins{{}}
	}
	f := &Formatter{existsComment: existsComment, origins: origins, commentIndent: -1}
	f.readParse(tk)
	return f
}

// readParse adds the tokens of the parse that holds tk to the first Origins
// of f, unless an Origins of f holds tk or the token before tk. For an
// implicit null, an Origins that holds the token after tk counts too.
//
// The parser puts a "?" without text in front of a flow collection key, as in
// "[a]: b". The "?" links to the token before it, but that token does not
// link to the "?". So a read from another token does not find the "?". When
// an Origins holds the token before the "?", it holds the rest of the parse
// too. Then readParse adds only an empty text for the "?". It does not add a
// result of flowEnd, because flowEnd takes the result of the token after the
// "?".
//
// The parser inserts a null for an empty key, as in ": a". The null and
// the token after it link to each other, but the null does not link to the
// token before it, and that token does not link to the null. A read that
// starts at the null misses the comments before it, so the text of the ":"
// lacks their line breaks. When an Origins holds the token after the null,
// readParse adds only an empty text for the null. For any other tk, the token
// after it does not count, because the first Origins can hold that token from
// a read that started at a null. Such a read can lack tk, such as the "-"
// before the null.
func (f *Formatter) readParse(tk *token.Token) {
	if tk == nil || f.holder(tk) != nil {
		return
	}
	own := f.origins[0]
	if f.hasRead(tk.Prev) || tk.Type == token.ImplicitNullType && f.hasRead(tk.Next) {
		own.makeMaps()
	} else {
		own.read(tk)
	}
	// The text of a comment token is a part of the text of the token after
	// it, so the comment token does not have a text of its own.
	if _, held := own.texts[tk]; !held {
		own.texts[tk] = ""
	}
}

// hasRead reports whether an Origins of f holds the result of flowEnd for tk.
// A comment token has such a result, but it does not have a text. The result
// for a nil tk is false.
func (f *Formatter) hasRead(tk *token.Token) bool {
	for _, o := range f.origins {
		if _, ok := o.flowEnds[tk]; ok {
			return true
		}
	}
	return false
}

// holder returns the first Origins of f that holds a text for tk, or nil
// when none does.
func (f *Formatter) holder(tk *token.Token) *Origins {
	for _, o := range f.origins {
		if _, ok := o.texts[tk]; ok {
			return o
		}
	}
	return nil
}

// textOf returns the text of tk with the line breaks of the comments before
// it. It returns "" for a token that no Origins of f holds.
func (f *Formatter) textOf(tk *token.Token) string {
	if o := f.holder(tk); o != nil {
		return o.texts[tk]
	}
	return ""
}

// leadOf returns the comments right before tk, and reports whether tk
// follows a comment line.
func (f *Formatter) leadOf(tk *token.Token) (commentLead, bool) {
	if o := f.holder(tk); o != nil {
		lead, ok := o.leads[tk]
		return lead, ok
	}
	return commentLead{}, false
}

// lineBlanks returns the origin of tk without the tabs at the start of a
// line that go-yaml refuses in a block collection, as in
// "a: 1\n\t\nb: 2" and "a: 1\n\t# c\nb: 2". It rewrites only the blanks
// around the text of tk, as emptyLines does, so the text of a scalar and
// the content of a block scalar keep their tabs. The last token of a parse
// loses a last line of blanks, because go-yaml can read a last line of
// spaces into the scalar before it, as in "a: b\n  -c\n   ". It keeps the
// blanks that follow text on its last line, because go-yaml refuses
// "&k !t" without a blank after the tag. The tabs that indent a plain
// scalar remain, because without them "\t--- a" reads as a document
// marker, and go-yaml reads a tab there. lineBlanks returns an origin
// without a tab unchanged.
func lineBlanks(tk *token.Token) string {
	text := tk.Origin
	comment := tk.Type == token.CommentType
	if !strings.Contains(text, "\t") || !comment && belowBlockHeader(tk) {
		return text
	}
	if endsParse(tk) {
		if rest := strings.TrimRight(text, " \t"); endsWithLineBreak(rest) {
			text = rest
		}
	}
	body := strings.TrimLeft(text, " \t\r\n")
	content := strings.TrimRight(body, " \t\r\n")
	lead, tail := text[:len(text)-len(body)], body[len(content):]
	if comment {
		return emptyLines(lead) + content + blanksAfter(tail)
	}
	if tk.Type == token.StringType {
		start := strings.LastIndexAny(lead, "\r\n") + 1
		return blanksAfter(lead[:start]) + lead[start:] + content + blanksAfter(tail)
	}
	return blanksAfter(lead) + content + blanksAfter(tail)
}

// blanksAfter returns blanks, the blanks and line breaks that follow text
// on its line, as emptyLines writes them after the first line. The blanks
// on that first line keep their tabs, because go-yaml reads a tab after
// text.
func blanksAfter(blanks string) string {
	first := len(blanks) - len(strings.TrimLeft(blanks, " \t"))
	return blanks[:first] + emptyLines(blanks[first:])
}

// emptyLines returns blanks, a text of blanks and line breaks, without the
// blanks before each line break, and with a space for each tab after the
// last line break.
func emptyLines(blanks string) string {
	end := strings.LastIndexAny(blanks, "\r\n") + 1
	return strings.NewReplacer(" ", "", "\t", "").Replace(blanks[:end]) +
		strings.ReplaceAll(blanks[end:], "\t", " ")
}

// appendTail returns value, the text of an implicit null, with tail, the
// text that colonTail returns, after it. A comment of the null can end the
// last line of value, as in "null # c\n". The tail then starts a line, so
// appendTail writes it as emptyLines does.
func appendTail(value, tail string) string {
	if endsLine(value) {
		tail = emptyLines(tail)
	}
	return value + tail
}

// commentBreaks returns the line breaks in the text of tk, a comment, as
// splitLines returns them.
func commentBreaks(tk *token.Token) string {
	_, breaks := splitLines(tk.Origin)
	return strings.Join(breaks, "")
}

// startsBelow reports whether tk, a comment, starts on a line below the
// line where last ends. A scalar that spans lines ends below the line
// where it starts, and a comment on its last line ends that line. It
// reports false when last is nil or when one of them does not have a
// position.
func startsBelow(tk, last *token.Token) bool {
	return last != nil && tk.Position != nil && last.Position != nil &&
		tk.Position.Line > last.Position.Line+lineBreaks(strings.TrimSpace(last.Origin))
}

func getIndentNumByFirstLineToken(tk *token.Token) int {
	defaultIndent := tk.Position.Column - 1

	// key: value
	//    ^
	//   next
	if tk.Type == token.SequenceEntryType {
		// If the current token is the sequence entry.
		// the indent is calculated from the column value of the current token.
		return defaultIndent
	}

	// key: value
	//    ^
	//   next
	if tk.Next != nil && tk.Next.Type == token.MappingValueType &&
		tk.Type != token.SequenceStartType && tk.Type != token.MappingStartType {
		// If the current token is the key in the mapping-value,
		// the indent is calculated from the column value of the current token.
		// niceyaml: the ":" of an empty key in a flow collection can follow
		// its "[" or its "{", as in "[: 1]". That "[" or "{" is not a key,
		// so the indent comes from the tokens before it.
		return defaultIndent
	}

	// The anchors before tk are properties of the node of tk, so the token
	// before them gives the indent.
	prev := beforeAnchors(tk)
	// A comment after a key's ":", a "?", a dash, a "---", or an anchor
	// leaves the value on a line below. That token gives the indent of the
	// value, as it does without the comment.
	for prev != nil && prev.Type == token.CommentType {
		prev = beforeAnchors(prev)
	}
	// Some nodes do not have a key's ":", a "?", a dash, or a "---" before
	// their anchors, as at the root. An anchor left of tk then gives the indent
	// in place of the column of tk. The node without its anchors takes the
	// indent of its first token in the same way. An anchor on a line above,
	// right of tk, leaves the column of tk.
	for p := tk.Prev; p != prev; p = p.Prev {
		if p.Type == token.AnchorType {
			defaultIndent = min(defaultIndent, p.Position.Column-1)
		}
	}
	if prev == nil {
		return defaultIndent
	}

	// --- value
	// ^
	// prev
	if prev.Type == token.DocumentHeaderType {
		// The root node of a document takes its indent from the "---" on
		// its line.
		return prev.Position.Column - 1
	}

	// key: value
	//    ^
	//   prev
	if prev.Type == token.MappingValueType {
		// If the current token is the value in the mapping-value,
		// the indent is calculated from the column value of the key two steps back.
		if prev.Prev == nil || prev.Prev.Position.Line != prev.Position.Line {
			// The ":" of an explicit key starts its line, as in
			// "? k\n: |", so the ":" gives the indent of the value.
			return prev.Position.Column - 1
		}
		// The anchors and the tags of the key sit left of it on its line.
		// The first of them gives the column of the key.
		key := prev.Prev
		for p := key.Prev; p != nil && p.Position.Line == key.Position.Line; p = p.Prev {
			if p.Type != token.AnchorType && p.Type != token.TagType && (p.Prev == nil || p.Prev.Type != token.AnchorType) {
				break
			}
			key = p
		}
		return key.Position.Column - 1
	}

	// ? value
	// ^
	// prev
	if prev.Type == token.MappingKeyType {
		// The node of an explicit key takes its indent from the "?".
		return prev.Position.Column - 1
	}

	// - value
	// ^
	// prev
	if prev.Type == token.SequenceEntryType {
		// If the value is not a mapping-value and the previous token was a sequence entry,
		// the indent is calculated using the column value of the sequence entry token.
		return prev.Position.Column - 1
	}

	return defaultIndent
}

func (f *Formatter) format(n ast.Node) string {
	f.hold(n)
	indent := getIndentNum(n)
	// niceyaml: A value can start left of its tag, as in
	// "  !t\n- k: 1\n  j: 2" at the root. An indent at the column of the
	// tag takes too many spaces off the lines of the value.
	if first := getFirstToken(nodeUnderProps(n)); first != nil {
		indent = min(indent, first.Position.Column-1)
	}
	// niceyaml: The content of a block scalar at the root can start left of
	// its header, as in "  !t |\na\n b".
	if lit, ok := blockScalarOf(n); ok {
		indent = min(indent, lit.Value.Token.Position.Column-1)
	}
	if pair := flowSequencePair(n); pair != nil {
		f.pair, f.pairIndent = pair, indent+1
	}
	f.block = indent
	f.quoted = indicatorScalar(n)
	text := f.formatNode(n)
	text = f.trimNewLineCharPrefix(text)
	if f.startsWithEntries(n) {
		// niceyaml: trimSpacePrefix takes all the spaces off the first
		// entry. So trimIndentSpace takes the same count off each later
		// entry, because both readers refuse or misread a text such as
		// "- 1\n  - 2".
		indent = max(indent, entryIndent(text))
	}
	text = f.trimSpacePrefix(f.trimIndentSpace(indent, text))
	if _, ok := blockScalarOf(n); ok {
		text = indentContent(text)
	}
	return text
}

// startsWithEntries reports whether the text of n starts with the entries
// of a block collection. That holds when n is a tag that the text leaves
// out right before an alias of the collection, as in "!t *x". The anchor of
// an alias can hold another alias, so startsWithEntries follows each alias to
// the collection. The text must leave out every tag on the way, because a tag
// that it keeps stands before the entries. The text of an alias leaves out
// the name of its anchor.
//
// The entries start right of the indent of n, because an alias writes the
// entries past the block node that holds it. In
// "a: &x\n  - 1\n  - 2\nv: !t *x", n has the indent 0, and the entries
// start with two spaces.
func (f *Formatter) startsWithEntries(n ast.Node) bool {
	if _, ok := n.(*ast.TagNode); !ok {
		return false
	}
	seen := map[string]bool{}
	for {
		switch nn := n.(type) {
		case *ast.AnchorNode:
			n = nn.Value
		case *ast.TagNode:
			if !f.aliasThroughTag(nn) {
				return false
			}
			n = nn.Value
		case *ast.AliasNode:
			key := f.aliasKey(nn)
			if seen[key] || f.expanding[key] {
				return false
			}
			seen[key] = true
			n = f.anchorNodeMap[key]
		default:
			return blockCollection(n)
		}
	}
}

// entryIndent returns the count of spaces that start each entry of the
// block collection in text. Only a comment line can start left of the
// entries, so the count is the least indent of the other lines.
func entryIndent(text string) int {
	lines := slices.DeleteFunc(strings.Split(normalizeNewLineChars(text), "\n"), func(line string) bool {
		return strings.HasPrefix(strings.TrimLeft(line, " \t"), "#")
	})
	least, _ := leastIndent(lines)
	return least
}

// indentContent returns text, the text of a block scalar, with one more space
// before each line of the content when the header and the content both start
// in the first column. Go-yaml refuses such a text, so "|\na\n b\n" becomes
// "|\n a\n  b\n". Empty lines remain empty. It returns any other text
// unchanged. Go-yaml reads content in the first column below a header that
// follows a tag or a space on its line, as in "!t |\na\n". It does not count a
// tab before the header as a column, so a header after tabs alone also counts
// as one in the first column, as in "\t|\na\n".
//
// Only comments, anchors, and tags stand before the header, so the first field
// outside a comment that starts with "|" or ">" is the header.
func indentContent(text string) string {
	lines, breaks := splitLines(text)
	header := slices.IndexFunc(lines, func(line string) bool {
		for field := range strings.FieldsFuncSeq(line, func(r rune) bool { return r == ' ' || r == '\t' }) {
			switch field[0] {
			case '#':
				return false
			case '|', '>':
				return true
			}
		}
		return false
	})
	if header < 0 {
		return text
	}
	if start := strings.TrimLeft(lines[header], "\t"); start[0] != '|' && start[0] != '>' {
		return text
	}
	content := lines[header+1:]
	first := slices.IndexFunc(content, func(line string) bool { return line != "" })
	if first < 0 || strings.HasPrefix(content[first], " ") {
		return text
	}
	for i, line := range content {
		if line != "" {
			content[i] = " " + line
		}
	}
	return joinLines(lines, breaks)
}

// flowSequencePair returns the pair of n when n is the single pair of a
// flow sequence, as in "[? a : b]", and nil otherwise. The parser gives
// such a pair a block mapping of its own.
func flowSequencePair(n ast.Node) *ast.MappingValueNode {
	m, ok := n.(*ast.MappingNode)
	if !ok || m.IsFlowStyle || len(m.Values) != 1 {
		return nil
	}
	tk := getFirstToken(m)
	if tk == nil {
		return nil
	}
	prev := tk.Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}
	if prev == nil || (prev.Type != token.SequenceStartType && prev.Type != token.CollectEntryType) {
		return nil
	}
	return m.Values[0]
}

// pairText joins before and after, the text of the pair n up to and with
// its colon and the text after that colon. When n is the pair that
// flowSequencePair finds in the root, the text of n stands outside its
// flow sequence, as a block mapping. A flow collection lets a line of n
// start left of the first token of n. The formatter takes off the indent
// of that token, so such a line starts at column 0. It then reads as a
// key of its own, as in "? \n&y !t a\n: b" for "m: [? &y\n   !t a\n  : b]".
//
// A colon on a line of its own starts that line at the first token of n,
// the column of the "?", as YAML places the colon of an explicit key.
//
// So pairText moves two groups of lines right. The first group holds the
// lines between the first line and the colon line. The second holds the
// lines after the colon line. Each line of a group moves by the same
// count of spaces, so the leftmost line starts one column past the first
// token of n. A group whose lines start past that column does not move. The
// lines of a group keep their place relative to each other. So a block
// collection that an alias writes out keeps its entries.
//
// niceyaml: go-yaml refuses a tab before a plain key of such a pair, as in
// "\ta: 1" for "[\ta: 1]". So keyLeadTabs puts a space for each such tab.
func (f *Formatter) pairText(n *ast.MappingValueNode, before, after string) string {
	if n != f.pair {
		return before + after
	}
	f.pair = nil
	before = keyLeadTabs(before)
	lines, breaks := splitLines(before + after)
	colon := lineBreaks(before)
	if colon > 0 {
		indentPast(lines[1:colon], f.pairIndent)
		if rest := strings.TrimLeft(lines[colon], " "); strings.HasPrefix(rest, ":") {
			lines[colon] = strings.Repeat(" ", f.pairIndent-1) + rest
		}
	}
	indentPast(lines[colon+1:], f.pairIndent)
	return joinLines(lines, breaks)
}

// blockScalarOf reports whether node, past its anchors and tags, is a
// block scalar that the formatter writes with its header. It returns that
// scalar. It reports false for a scalar that writtenQuoted reports, and for
// one under a tag that taggedText reports. The text of such a scalar
// does not hold a header or content lines. It does not tell whether node
// is the node of an explicit key. The formatter writes that scalar without a
// header too, as keyLiteral describes.
func blockScalarOf(node ast.Node) (*ast.LiteralNode, bool) {
	for {
		if anchor, ok := node.(*ast.AnchorNode); ok {
			node = anchor.Value
			continue
		}
		if tag, ok := node.(*ast.TagNode); ok {
			if _, ok := taggedText(tag); ok {
				return nil, false
			}
			node = tag.Value
			continue
		}
		break
	}
	lit, ok := node.(*ast.LiteralNode)
	if !ok || lit.Start == nil || lit.Value == nil || lit.Value.Token == nil || writtenQuoted(lit) {
		return nil, false
	}
	return lit, true
}

// writtenQuoted reports whether the formatter writes lit, a block scalar,
// as a double-quoted scalar. That holds when the header of lit has an
// indentation indicator, as in "|2". It holds when the value of lit is empty,
// when it holds only spaces, tabs, and line breaks, and when it ends in a space
// or a tab. It also holds when the first content line starts with a tab. The
// doc comment of formatLiteral gives the reasons.
func writtenQuoted(lit *ast.LiteralNode) bool {
	value := lit.Value.Value
	return strings.ContainsAny(lit.Start.Value, "123456789") ||
		strings.Trim(value, " \t\n") == "" ||
		strings.TrimRight(value, " \t") != value ||
		strings.HasPrefix(strings.TrimLeft(value, "\n"), "\t")
}

// aliasLayout holds the lines of the text of an anchor that an alias
// writes on more than one line, and the spaces that the alias puts before
// each line. It gives the size of the text before it builds it.
type aliasLayout struct {
	lines []string
	// breaks holds the line break after each line, "\r\n" or "\n". The
	// element of the last line is empty.
	breaks []string
	// add counts the spaces that each line after the first gains, when
	// the line is not empty.
	add int
}

// indentAlias lays out text, the text of the anchor of an alias at indent,
// with the indent of the alias. The first line follows the alias on its line,
// or it is empty when text starts with a line break, so the layout does not
// indent it. Each later line that is not empty takes indent spaces. Each
// "\r\n", each "\n", and each lone "\r" of text ends a line. The layout keeps
// each "\r\n", so the lines of the alias end as the lines of the anchor do. It
// writes "\n" for a lone "\r".
//
// The indent of the line of the alias places the later lines of the
// anchor only when the block node that holds the alias starts its line.
// On a line such as "- - a: *x", that block node starts right of the
// indent. The parser refuses a line of a flow collection or a quoted
// scalar left of that node. It refuses a line of a block collection
// there, or reads it as an entry of an outer collection. So the alias
// shifts the later lines past that node, as indentPast shifts them.
func (f *Formatter) indentAlias(text string, indent int) aliasLayout {
	l := aliasLayout{add: indent}
	l.lines, l.breaks = splitLines(text)
	if least, ok := leastIndent(l.lines[1:]); ok {
		l.add = max(indent, f.block+1-least)
	}
	return l
}

// pad returns the count of spaces that l puts before line, the line at
// index i of l.
func (l *aliasLayout) pad(i int, line string) int {
	if i == 0 || line == "" {
		return 0
	}
	return l.add
}

// size returns the bytes of the text that l writes.
func (l *aliasLayout) size() int {
	n := 0
	for i, line := range l.lines {
		n += l.pad(i, line) + len(line) + len(l.breaks[i])
	}
	return n
}

// text returns the text that l writes.
func (l *aliasLayout) text() string {
	const blanks = "                                                                "
	var b strings.Builder
	b.Grow(l.size())
	for i, line := range l.lines {
		spaces := l.pad(i, line)
		for spaces > 0 {
			k := min(spaces, len(blanks))
			b.WriteString(blanks[:k])
			spaces -= k
		}
		b.WriteString(line)
		b.WriteString(l.breaks[i])
	}
	return b.String()
}

// indentPast moves each line in lines that is not empty right by the same
// count of spaces. The leftmost of the lines that hold more than blanks then
// starts with indent spaces. When each of these starts with indent spaces or
// more, indentPast does not move a line.
func indentPast(lines []string, indent int) {
	least, ok := leastIndent(lines)
	if !ok || least >= indent {
		return
	}
	for i, line := range lines {
		if line != "" {
			lines[i] = strings.Repeat(" ", indent-least) + line
		}
	}
}

// leastIndent returns the fewest spaces that start a line in lines that
// holds more than blanks. It reports false when no line holds more than
// blanks. Only spaces and tabs are blanks, because a scalar can hold any
// other space, such as U+00A0, as text.
func leastIndent(lines []string) (int, bool) {
	least, ok := 0, false
	for _, line := range lines {
		if strings.Trim(line, " \t") == "" {
			continue
		}
		spaces := len(line) - len(strings.TrimLeft(line, " "))
		if !ok || spaces < least {
			least, ok = spaces, true
		}
	}
	return least, ok
}

// beforeAnchors returns the token before the anchors right before tk, or
// nil when no token comes before them. An anchor is an "&" and the token
// of its name. It also skips a comment that follows the name of an anchor,
// as in "&a # c" on the line above the header of a block scalar.
//
// The formatter takes up to the indent of the root node off the start of
// each line of its text. For a block scalar after an anchor, the token
// before the anchors gives an indent left of the content. The column of
// the header lies past the content. So that column takes off spaces that
// belong to the value, such as those of a more indented line or of a last
// line of blanks past the indent of the content.
//
// The function stops at a tag. The decoder hands the formatter the node of a
// tag, and not the node under it. It does the same for an alias of an anchor
// that follows a tag. So a tag starts the text, and the token before it
// gives the indent.
func beforeAnchors(tk *token.Token) *token.Token {
	prev := tk.Prev
	for prev != nil {
		switch {
		case prev.Type == token.AnchorType:
			prev = prev.Prev
		case prev.Type == token.CommentType && isAnchorName(prev.Prev):
			prev = prev.Prev
		case isAnchorName(prev):
			prev = prev.Prev.Prev
		default:
			return prev
		}
	}
	return nil
}

// isAnchorName reports whether tk is the name of an anchor.
func isAnchorName(tk *token.Token) bool {
	return tk != nil && tk.Prev != nil && tk.Prev.Type == token.AnchorType
}

// getIndentNum returns the indent of the lines of n. The first token of a
// block mapping starts its first key, so the column of that token gives
// the indent. The key can start with an alias, an anchor, a tag, or the
// `?` of an explicit key.
func getIndentNum(n ast.Node) int {
	tk := getFirstToken(n)
	if nn, ok := n.(*ast.MappingNode); ok && !nn.IsFlowStyle {
		return tk.Position.Column - 1
	}
	return getIndentNumByFirstLineToken(tk)
}

func (f *Formatter) formatFile(file *ast.File) string {
	if len(file.Docs) == 0 {
		return ""
	}
	var ret string
	for _, doc := range file.Docs {
		f.hold(doc)
	}
	for _, doc := range file.Docs {
		ret += f.formatDocument(doc)
	}
	return ret
}

// origin returns the text that the formatter writes for tk. The parser adds an
// implicit null for each value and item that the document leaves empty, and
// origin returns " null" for it. An Origins does not hold most of these
// tokens, so origin takes their text from the token itself. Go-yaml refuses a
// tagged key right after a nested empty value, as in "a:\n  b:\n!t k: 1", but
// it reads that key after a written null, as in "a:\n  b: null\n!t k: 1".
func (f *Formatter) origin(tk *token.Token) string {
	if tk == nil {
		return ""
	}
	text := f.textOf(tk)
	if f.existsComment || tk.Type == token.ImplicitNullType {
		text = lineBlanks(tk)
	} else {
		text = trimBreaks(text, f.spent[tk])
	}
	if _, ok := f.leadOf(tk); ok && f.unread[tk] {
		// The text from textOf starts with an empty line for each comment
		// line. The caller writes the comment lines with unreadLead.
		text = lineBlanks(tk)
	}
	if value := f.tagValue(tk); value != tk.Value {
		// The text of a token ends with its value, after the blanks, the
		// line breaks, and the comments before it.
		if i := strings.LastIndex(text, tk.Value); i >= 0 {
			text = text[:i] + value + text[i+len(tk.Value):]
		}
	}
	if tk == f.quoted {
		// niceyaml: the scalar follows a tag, as quotedScalar
		// describes, or it reads as an indicator, as indicatorScalar
		// describes. It can also be a scalar that quotedText takes the
		// place of, as taggedText describes. The text of such a scalar can
		// span several lines, so it does not hold the value.
		written, quoted := tk.Value, strconv.Quote(tk.Value)
		if f.quotedText != "" {
			written, quoted = strings.Trim(tk.Origin, " \t\r\n"), f.quotedText
		}
		if i := strings.LastIndex(text, written); i >= 0 {
			text = text[:i] + quoted + strings.ReplaceAll(text[i+len(written):], "\t", " ")
		}
	}
	if f.aliases > 0 && endsParse(tk) {
		// The last token of a parse holds the space and the line breaks
		// that end the text of the parse. They do not belong to any node, so
		// the text of an alias leaves them out.
		text = strings.TrimRight(text, " \t\r\n")
	}
	if tk.Type == token.DoubleQuoteType || tk.Type == token.SingleQuoteType {
		// niceyaml: go-yaml skips one rune after a double-quoted scalar
		// for each tab between its quotes that more text follows on its
		// line, such as the "]" of "[\"x\ty\"]". It refuses a tab that
		// opens a line of a single-quoted scalar at or left of the column
		// of its key, as in "&a k: 'q\n  \ts'". It also refuses a tab
		// between a quoted key and its colon, as in "{'a'\t: 1}".
		text = quoteTabs(text, tk)
	}
	f.commentIndent = -1
	if cm := f.dropped[tk]; cm != nil && f.existsComment {
		text += lineBlanks(cm)
	}
	return f.afterAlias(text)
}

// spend records that the formatter wrote cm, a comment that no node
// holds, with the line breaks of its text. The text that textOf returns
// for the first token after cm that is not a comment starts with a line
// break for each line break of cm. The origin of that token leaves those
// out, so that they do not follow the comment twice. The formatter finds
// that token through the tokens after cm, because the token before it can be
// one that the parser adds, such as the null of "[? a]". The formatter
// spends each comment one time, also when it writes the comment again
// for another alias of its anchor.
func (f *Formatter) spend(cm *token.Token) {
	next := cm.Next
	for next != nil && next.Type == token.CommentType {
		next = next.Next
	}
	if next == nil {
		return
	}
	if f.spent == nil {
		f.spent = make(map[*token.Token]int)
	}
	f.spent[next] += lineBreaks(cm.Origin)
}

// writtenBreaks counts the line breaks of the comments right before tk,
// from the first comment to the last one that the formatter has written.
// The text of tk from textOf starts with a line break for each line
// break of the comments right before tk. A comment that the formatter leaves
// out before a written one does not take a line, so its line breaks count
// too.
func (f *Formatter) writtenBreaks(tk *token.Token) int {
	breaks := 0
	for cm := f.lastWritten(tk); cm != nil && cm.Type == token.CommentType; cm = cm.Prev {
		breaks += lineBreaks(cm.Origin)
	}
	return breaks
}

// lastWritten returns the last comment right before tk that the formatter
// has written, or nil when it has not written any of them. The parser can
// put the null of an empty key before a colon outside the tokens of the
// parse, so lastWritten finds the comments through the tokens after them,
// as spend does.
func (f *Formatter) lastWritten(tk *token.Token) *token.Token {
	for cm := range f.written {
		next := cm.Next
		for next != nil && next.Type == token.CommentType && !f.written[next] {
			next = next.Next
		}
		if next == tk {
			return cm
		}
	}
	return nil
}

// unwriteLead makes the comments right before n, the node of an anchor,
// count as not written when n starts at an empty key. The formatter can
// have written them with the anchor, as in "k: &a # c\n  : 1\nm: *a". An
// alias writes the comments that the nodes of n hold again, but it leaves
// out the comment after the name of the anchor. The function anchorLead does
// not find that comment, because the null of an empty key does not link to
// it. The text of the colon then keeps the line break of that comment.
func (f *Formatter) unwriteLead(n ast.Node) {
	null := getFirstToken(n)
	if null == nil || null.Type != token.ImplicitNullType || null.Next == nil {
		return
	}
	for cm := f.lastWritten(null.Next); cm != nil && cm.Type == token.CommentType; cm = cm.Prev {
		delete(f.written, cm)
	}
}

// quoteTabs returns text, the origin of tk, a quoted scalar, with a
// space for each tab of the blanks right after the closing quote. The
// scanner gives those blanks to the scalar, and a colon can follow them,
// as in "{'a'\t: 1}". Go-yaml refuses a tab between a quoted key and its
// colon. When a tab stands between the quotes of tk, or when
// blankAfterEscape or contentSpaceAtBreak reports the scalar, quoteTabs also
// writes Go's quoting of the value of tk in place of the scalar. Each escape
// of Go's quoting is a YAML escape, so go-yaml reads the value back. The
// text keeps the other blanks and line breaks around the scalar.
func quoteTabs(text string, tk *token.Token) string {
	quote := byte('"')
	if tk.Type == token.SingleQuoteType {
		quote = '\''
	}
	open := len(text) - len(strings.TrimLeft(text, " \t\r\n"))
	end := strings.LastIndexByte(text, quote)
	if end <= open || text[open] != quote {
		return text
	}
	scalar := text[open : end+1]
	if strings.Contains(scalar, "\t") || quote == '\'' && blankAfterEscape(scalar) ||
		quote == '"' && contentSpaceAtBreak(scalar) {
		scalar = strconv.Quote(tk.Value)
	}
	rest := text[end+1:]
	blanks := len(rest) - len(strings.TrimLeft(rest, " \t"))
	return text[:open] + scalar + strings.ReplaceAll(rest[:blanks], "\t", " ") + rest[blanks:]
}

// blankAfterEscape reports whether a line below the first line of scalar, a
// single-quoted scalar with its quotes, opens with an escaped quote that a
// space or a line break follows. Go-yaml reads the text after such a quote as
// the indent of the line. So it drops the space, and it reads the line break
// as an empty line. It reads "a 'b" or "a '\nb" for the value "a ' b".
func blankAfterEscape(scalar string) bool {
	lines := strings.FieldsFunc(scalar, func(r rune) bool { return r == '\n' || r == '\r' })
	for i, line := range lines {
		if i == 0 {
			continue
		}
		body := strings.TrimLeft(line, " \t")
		rest := strings.TrimLeft(body, "'")
		// The last line holds the closing quote, so its quotes can end it
		// without a line break after them.
		if len(rest) < len(body) && (strings.HasPrefix(rest, " ") || rest == "" && i < len(lines)-1) {
			return true
		}
	}
	return false
}

// contentSpaceAtBreak reports whether folding a line break of scalar, a
// double-quoted scalar with its quotes, meets a space that is content. A space
// is content when an escape writes it or when an escaped line break follows
// it. Only spaces and escaped line breaks can stand between such a space and
// the line break. Go-yaml drops the space with the spaces that folding drops.
// So it reads "a b" for the value "a  b" of "\"a\\x20\n b\"", and "a\nb" for
// the value "a \nb" of "\"a \\\n\n b\"".
func contentSpaceAtBreak(scalar string) bool {
	scalar = normalizeNewLineChars(scalar)
	space := false     // The value ends in a space.
	content := false   // That space is content.
	lineStart := false // Only spaces stand before i on its line, below the first.
	for i := 1; i < len(scalar)-1; i++ {
		switch scalar[i] {
		case ' ':
			// The spaces that open a line are its indent.
			space = space || !lineStart
		case '\n':
			if content {
				return true
			}
			// Folding writes a space for a line break after text, and a line
			// feed for an empty line.
			space, lineStart = !lineStart, true
		case '\\':
			i++
			switch rest := scalar[i:]; {
			case rest[0] == '\n':
				content, lineStart = space, true
			case rest[0] == ' ':
				space, content, lineStart = true, true, false
			default:
				// Skip the digits of the escape, which are not text of the line.
				space, content, lineStart = false, false, false
				for _, code := range []string{"x20", "u0020", "U00000020"} {
					if strings.HasPrefix(rest, code) {
						space, content = true, true
						i += len(code) - 1
					}
				}
			}
		default:
			space, content, lineStart = false, false, false
		}
	}
	return false
}

// trimBreaks returns text without up to n of the line breaks at its
// start.
func trimBreaks(text string, n int) string {
	for ; n > 0 && (strings.HasPrefix(text, "\n") || strings.HasPrefix(text, "\r\n")); n-- {
		_, text, _ = strings.Cut(text, "\n")
	}
	return text
}

// unreadLead returns the comment lines right before tk that the parser
// does not read. The argument before is the text that the formatter wrote
// before them. Go-yaml writes an empty line for each of those lines, or
// nothing when the node holds a comment. The formatter writes the comment
// lines instead. A comment on the line of the token before them ends that
// line. When the formatter has written that comment from its node, the comment
// wrote its line break, so the lines start without it.
//
// When blanks follow the token before the lines, the scanner gives the
// line break after them to that token. The formatter leaves out or
// rewrites some of those tokens, such as a "," right before the "]", an
// empty key, or an alias. The lines then start with a line break when
// before does not end its line, so that they do not join the text before
// them. That line break is a CRLF when the text after the value of the token
// holds one, or when a comment on its line does.
func (f *Formatter) unreadLead(before string, tk *token.Token) string {
	lead, ok := f.leadOf(tk)
	if !ok || !f.unread[tk] {
		return ""
	}
	var breaks string
	for _, cm := range lead.inline {
		if !f.written[cm] {
			breaks += commentBreaks(cm)
		}
	}
	// niceyaml: the parser gives a comment line inside a flow collection
	// to a node. The formatter writes such a line in its place here, and
	// the node leaves it out of its text. A line that the node wrote
	// already gives way to the text of the node.
	var lines string
	for _, cm := range lead.lines {
		if f.written[cm] && !f.leadWritten[cm] {
			continue
		}
		lines += lineBlanks(cm)
		if f.leadWritten == nil {
			f.leadWritten = make(map[*token.Token]bool)
		}
		f.leadWritten[cm] = true
	}
	text := breaks + lines
	if text == "" {
		return ""
	}
	if !startsWithLineBreak(strings.TrimLeft(text, " \t")) && !endsWithLineBreak(strings.TrimRight(before, " \t")) {
		// The origin of prev can also hold the line break above its value, so
		// this reads only the text after the value.
		end := lead.prev.Origin[len(strings.TrimRight(lead.prev.Origin, " \t\r\n")):]
		for _, cm := range lead.inline {
			end += cm.Origin
		}
		text = lineBreakIn(end) + text
	}
	return f.capCommentIndent(f.afterAlias(text))
}

// textEnd returns the last character of text that is not a space or a
// tab. It returns "" when text holds only blanks. unreadLead reads only
// that character of the text before the lines that it writes. So a caller
// can pass it in place of a long text.
func textEnd(text string) string {
	trimmed := strings.TrimRight(text, " \t")
	_, size := utf8.DecodeLastRuneInString(trimmed)
	return trimmed[len(trimmed)-size:]
}

// claimLead marks the comment lines right before tk, a token that the
// formatter adds to unread, as lines that unreadLead writes in their place.
// A node that holds such a line leaves it out of its text, so the line
// keeps its place in the document. It skips the lines that a node wrote
// already.
func (f *Formatter) claimLead(tk *token.Token) {
	lead, ok := f.leadOf(tk)
	if !ok {
		return
	}
	for _, cm := range lead.lines {
		if f.written[cm] {
			continue
		}
		if f.leadWritten == nil {
			f.leadWritten = make(map[*token.Token]bool)
		}
		f.leadWritten[cm] = true
	}
}

// unclaimed returns g without the comment lines that unreadLead writes in
// their place, as claimLead marks them. It returns nil when no comment is
// left.
func (f *Formatter) unclaimed(g *ast.CommentGroupNode) *ast.CommentGroupNode {
	if g == nil {
		return nil
	}
	var cms []*ast.CommentNode
	for _, cm := range g.Comments {
		if cm != nil && !f.leadWritten[cm.Token] {
			cms = append(cms, cm)
		}
	}
	if len(cms) == len(g.Comments) {
		return g
	}
	return commentGroup(cms)
}

// startsWithLineBreak reports whether text starts with a line break.
func startsWithLineBreak(text string) bool {
	return strings.HasPrefix(text, "\n") || strings.HasPrefix(text, "\r")
}

// endsWithLineBreak reports whether text ends with a line break.
func endsWithLineBreak(text string) bool {
	return strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\r")
}

// write records cm as a comment that the formatter has written.
func (f *Formatter) write(cm *token.Token) {
	if f.written == nil {
		f.written = make(map[*token.Token]bool)
	}
	f.written[cm] = true
}

// propOrigin writes the origin of tk, a tag or the name of an anchor,
// with a space in place of each tab after the value of tk. Go-yaml reads a
// tab after a tag or an anchor name, and the text after the tab, into the
// tag or the name. The blanks before tk are the ones that origin returns.
//
// niceyaml: propOrigin also writes the "{" and each "," of a flow mapping.
// In "{\t\n  : 1}", the tab belongs to the "{", and the text writes "null"
// for the empty key right after it. Go-yaml refuses a tab before that
// "null".
func (f *Formatter) propOrigin(tk *token.Token) string {
	if tk == nil {
		return ""
	}
	text := f.origin(tk)
	value := f.tagValue(tk)
	i := strings.Index(text, value)
	if i < 0 {
		return text
	}
	i += len(value)
	return text[:i] + strings.ReplaceAll(text[i:], "\t", " ")
}

// tagValue returns the value that the formatter writes for tk. For a tag
// token, that is the text that tagText returns, or the value of tk when
// tagText has none. coreShorthand can then replace a verbatim core tag in
// that text with its shorthand, and flowTag can escape the "," of any other
// verbatim tag. While verbatimKeyTags is set, verbatimKeyTag can then
// replace a "!!" tag with its verbatim form. For any other token, it is the
// value of tk.
func (f *Formatter) tagValue(tk *token.Token) string {
	value := f.tagShorthand(tk)
	if f.verbatimKeyTags && tk.Type == token.TagType {
		if verbatim, ok := f.verbatimKeyTag(value); ok {
			return verbatim
		}
	}
	return value
}

// tagShorthand returns the value that tagValue returns for tk before
// verbatimKeyTags applies.
func (f *Formatter) tagShorthand(tk *token.Token) string {
	if tk.Type != token.TagType {
		return tk.Value
	}
	value := tk.Value
	if f.tagText != nil {
		if text, ok := f.tagText(tk); ok {
			value = text
		}
	}
	if shorthand, ok := f.coreShorthand(tk, value); ok {
		return shorthand
	}
	if strings.HasPrefix(value, "!<") && yamlscan.CoreTag(value) == token.ReservedTagKeyword(value) {
		return f.flowTag(value)
	}
	return value
}

// flowTag returns the text that the formatter writes for verbatim, a
// verbatim tag. niceyaml: go-yaml's scanner ends a tag at a "," inside a
// flow collection, also inside the "<>" of a verbatim tag, so it refuses
// "[!<tag:x,2000:u> foo]". So the text writes each "," as "%2C" there, as in
// "[!<tag:x%2C2000:u> foo]". Go-yaml, the decoder, and YAML do not decode
// that escape, so they read another name for the tag. The value reads the
// same, because each reader takes either name as an unknown tag.
//
// The formatter also writes the anchor of an alias key as flow text, as
// keyFlow counts it. Outside a flow collection, go-yaml reads the ",", as
// in "? *r". So the tag keeps its text there, unless a flow collection
// holds the key.
func (f *Formatter) flowTag(verbatim string) string {
	if f.flow == f.keyFlow {
		return verbatim
	}
	return strings.ReplaceAll(verbatim, ",", "%2C")
}

// coreShorthand returns the shorthand that the formatter writes for
// value, the text of the tag tk, when value is a verbatim tag of the
// YAML core schema. For "a: !<tag:yaml.org,2002:int> 3", the text then
// reads "a: !!int 3". The text that tagText returns counts, so a tag
// whose handle has the prefix "tag:yaml.org,2002:" takes the shorthand
// too, as in "a: !e!int 3" under "%TAG !e! tag:yaml.org,2002:". Go-yaml
// reads a verbatim tag as a local tag, so it reads the verbatim text as
// {a: "3"}. Inside a flow collection, go-yaml's scanner ends a tag at a
// ",", also inside the "<>" of a verbatim tag. So go-yaml refuses the
// verbatim text there, as in "[!<tag:yaml.org,2002:int> 3]".
//
// Inside a flow collection, a string tag without content keeps its text, as
// tagContent reports it, and spelledStringDefault leaves out such a tag.
// Outside a flow collection, such a tag sits on a block key, and it takes
// the shorthand too, as in "? !!str\n: 1". On an implicit key,
// keyBeforeColon can add `""` after the shorthand, as in
// "!!str \"\" : 1".
func (f *Formatter) coreShorthand(tk *token.Token, value string) (string, bool) {
	name := yamlscan.CoreTag(value)
	switch name {
	case token.ReservedTagKeyword(value):
		return "", false
	case token.StringTag:
		if f.flow != 0 && !tagContent(tk) {
			return "", false
		}
	}
	return string(name), true
}

// tagContent reports whether a node follows tk, a tag, in the tokens of
// its parse. The comments and the anchors after the tag do not count.
// Inside a flow collection, the parser gives a tag without content a
// value outside those tokens. The next token is then a ",", a "]", a "}",
// a colon, or none.
func tagContent(tk *token.Token) bool {
	for next := tk.Next; next != nil; next = next.Next {
		switch next.Type {
		case token.CommentType:
		case token.AnchorType:
			// The name of the anchor follows the "&".
			if next.Next == nil {
				return false
			}
			next = next.Next
		case token.CollectEntryType, token.SequenceEndType, token.MappingEndType, token.MappingValueType:
			return false
		default:
			return true
		}
	}
	return false
}

// afterAlias returns text without the line breaks and the blank lines at
// its start when the text of an alias before it ends its line. In the
// document, those line breaks end the line of the alias, and the text of
// the alias ends that line already. A block scalar with keep chomping
// reads each extra line break as a line break of its value.
//
// Only the first text after the alias loses its line breaks. So a caller
// takes the text of the first token of a node before the text of the
// other tokens.
func (f *Formatter) afterAlias(text string) string {
	if !f.lineEnded || text == "" {
		return text
	}
	f.lineEnded = false
	lead := text[:len(text)-len(strings.TrimLeft(text, " \t\r\n"))]
	if end := strings.LastIndexAny(lead, "\r\n"); end >= 0 {
		return text[end+1:]
	}
	return text
}

// endsParse reports whether tk is the last token of its parse. It reports
// false for the content of a block scalar, because the line breaks of that
// content belong to its value.
func endsParse(tk *token.Token) bool {
	return tk.Next == nil && !belowBlockHeader(tk)
}

// belowBlockHeader reports whether the header of a block scalar stands
// before tk. A comment can stand between them.
func belowBlockHeader(tk *token.Token) bool {
	prev := tk.Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}
	return prev != nil && (prev.Type == token.LiteralType || prev.Type == token.FoldedType)
}

func (f *Formatter) formatDocument(n *ast.DocumentNode) string {
	return f.origin(n.Start) + f.formatNode(n.Body) + f.origin(n.End)
}

// formatNull writes n, a null. Each formatter of a scalar or a block
// scalar writes the comments that the parser moved off the node to the
// foot comment of the pair, as yamlparse.ValueComment gives them.
// formatMappingValue leaves them out of that foot comment.
//
// The parser inserts an implicit null, so its text does not hold the
// blanks of the document. The parser copies the line comment of a key
// without a colon onto that null, as in "{&x !!str # c\n  }". The blanks
// before that "#" end the text of the key. So formatNull writes a blank
// between the null and a comment that follows it on its line.
func (f *Formatter) formatNull(n *ast.NullNode) string {
	text := f.scalarOrigin(n.Token)
	out := f.formatScalar(n.Token, text, yamlparse.ValueComment(n))
	if rest, ok := strings.CutPrefix(out, text); ok && isImplicitNull(n) && strings.HasPrefix(rest, "#") &&
		strings.TrimRight(text, " \t") == text && text != "" {
		// niceyaml: go-yaml writes the comment right after the null, as
		// in "null# c". A "#" right after a plain scalar does not start a
		// comment, so the text reads the null and the comment as the
		// string "null# c".
		return text + " " + rest
	}
	return out
}

// formatScalar writes text, the text of tk, a scalar, with g, the comments
// of the scalar. The parser gives the comment lines between a scalar and
// the dash or the colon before it to the scalar, as in "-\n  # d\n  b".
// Go-yaml writes every comment of g after the text. The text of tk ends
// with the line break and the indent of the next entry. So those comment
// lines end the entry, and the next entry loses its indent. When g holds
// such lines, formatScalar writes them before text, where they stand in
// the document. It writes the other comments of g after text.
//
// The formatter can move those comment lines and write them before the
// node of the scalar itself, as formatCommentsFirst does for the node of
// an explicit key. The parser keeps the line comment of the scalar after
// those lines in g, so formatScalar writes that comment after text too.
func (f *Formatter) formatScalar(tk *token.Token, text string, g *ast.CommentGroupNode) string {
	head, rest := f.splitHead(g, tk)
	if head == nil && !commentAbove(g, tk) {
		return text + f.formatCommentGroup(g)
	}
	return f.formatCommentGroup(head) + text + f.headLineComment(tk) + f.formatCommentGroup(rest)
}

// commentAbove reports whether g holds a comment on a line before the
// line of tk, also one that the formatter moved.
func commentAbove(g *ast.CommentGroupNode, tk *token.Token) bool {
	if g == nil || tk == nil || tk.Position == nil {
		return false
	}
	for _, cm := range g.Comments {
		if cm != nil && cm.Token != nil && cm.Token.Position.Line < tk.Position.Line {
			return true
		}
	}
	return false
}

// splitHead splits the comments of g at the line of tk, the start of a
// scalar or the header of a block scalar. The first group holds the
// comments on the lines before tk, and the second group holds the others.
// The formatter writes the comments that it moved elsewhere, so neither
// group holds them. When the first comment of g that the formatter has not
// moved stands on the line of tk or after it, splitHead returns nil and g.
func (f *Formatter) splitHead(g *ast.CommentGroupNode, tk *token.Token) (*ast.CommentGroupNode, *ast.CommentGroupNode) {
	if g == nil || tk == nil || tk.Position == nil {
		return nil, g
	}
	var head, rest []*ast.CommentNode
	for _, cm := range g.Comments {
		if cm == nil || cm.Token == nil || f.moved[cm.Token] {
			continue
		}
		if len(rest) == 0 && cm.Token.Position.Line < tk.Position.Line {
			head = append(head, cm)
		} else {
			rest = append(rest, cm)
		}
	}
	if len(head) == 0 {
		return nil, g
	}
	return commentGroup(head), commentGroup(rest)
}

// headLineComment writes the comment after tk on the last line of tk, as
// unheldLineComment finds it. When comment lines stand above a node, the
// parser keeps the line comment of the node after those lines, in one
// group. It drops that comment on the header line of a block scalar, as in
// "-\n  # d\n  | # x\n  b". So no node holds the comment, and its text
// holds the line break after the header. headLineComment leaves out the
// comment that origin writes for the pair of tk, as droppedLineComment
// finds it. It also leaves out the comment after the last token of an
// entry of a flow sequence, which formatFlowSequenceEntry writes. The
// colon of a pair follows its explicit key, as in "[?\n# c\na # d\n: 1]",
// so headLineComment writes the comment of that key.
func (f *Formatter) headLineComment(tk *token.Token) string {
	cm := f.unheldLineComment(tk)
	if cm == nil || !f.existsComment || f.dropped[tk] == cm || f.endsFlowSequenceEntry(tk) {
		return ""
	}
	if !f.written[cm] {
		f.spend(cm)
	}
	f.write(cm)
	return lineBlanks(cm)
}

// scalarOrigin returns the origin text of tk, a scalar or the header of a
// block scalar. When tk is the token that liftsTag or liftsAliasTag
// reports, scalarOrigin writes the tag right before the text of tk, after
// its blanks and line breaks. When liftedText is not empty, it takes the
// place of that text.
func (f *Formatter) scalarOrigin(tk *token.Token) string {
	return f.liftedOrigin(tk, f.origin(tk))
}

// liftedOrigin returns text, the text of tk, a scalar, with the tag that
// scalarOrigin writes before it.
func (f *Formatter) liftedOrigin(tk *token.Token, text string) string {
	if tk == nil || tk != f.lifted {
		return text
	}
	content := strings.TrimLeft(text, " \t\r\n")
	lead := text[:len(text)-len(content)]
	if f.liftedText != "" {
		trimmed := strings.TrimRight(content, " \t\r\n")
		content = f.liftedText + content[len(trimmed):]
	}
	if f.liftedTag != "" {
		content = f.liftedTag + " " + content
	}
	f.lifted, f.liftedTag, f.liftedText = nil, "", ""
	return lead + content
}

func (f *Formatter) formatString(n *ast.StringNode) string {
	return f.formatScalar(n.Token, f.liftedOrigin(n.Token, f.flowPlain(n)), yamlparse.ValueComment(n))
}

// flowPlain returns the origin text of n. In a flow collection, it writes
// a plain scalar whose text spans several lines as a double-quoted scalar
// on one line. The text keeps the document column of each later line.
// Go-yaml's scanner ends a plain scalar at a later line that starts at or
// left of the last key or `?` that it read, also inside a flow collection.
// So flowPlain quotes such a scalar. It quotes a plain scalar that holds a
// colon too, as in {":b": c} and {a: ["b:c"]}. In a flow mapping, go-yaml's
// scanner reads the colon of most such scalars as the value indicator of a
// pair. In any context, flowPlain quotes the key that mergeKey holds, as in
// "!!str \"<<\": x" and "\"b<<\": x". Without the quotes, go-yaml reads a
// merge key there, also at the end of the longer key "b<<". The blanks and
// the line breaks around the scalar, and a line comment that the parser
// dropped after it, keep their place. When flowPlain quotes the scalar, it
// writes a space for each tab of the blanks right after it, as quoteTabs
// does. Go-yaml refuses a tab between a quoted key and its colon.
//
// niceyaml: in any context, flowPlain also quotes a plain scalar whose
// text holds a tab, as in "a\tb". Go-yaml's lexer leaves a tab inside a
// plain scalar out of its value, so it reads "a\tb" as "ab" and "1\t2"
// as the integer 12. The parser copy keeps the tab in the value, and Go's
// quoting writes it as an escape that go-yaml reads back.
//
// niceyaml: in any context, flowPlain also quotes a plain scalar that starts
// with a document marker, with "...", or with a byte order mark, as in
// "\"--- a\"" for the value of "v: --- a". The value and each key of a
// mapping can stand at the start of a line of the text, although they stand
// to the right of it in the document. A "---" or "..." before a blank is a
// document marker there. Go-yaml ends the document at "..." also without a
// blank after it, as in "...b: 1". The tokenizer drops a byte order mark at
// the start of a document.
//
// In any context, flowPlain also quotes a plain scalar with a line below its
// first line that opens with "-", as in "a: b\n  -c # d". Go-yaml's scanner
// reads the rest of such a scalar as the text of a block scalar, so it reads
// "b -c # d" where the document holds "b -c".
//
// niceyaml: flowPlain writes "\n" for each line break between the quotes of
// a scalar that is not plain. Go-yaml's scanner reads a CRLF between quotes
// as two line breaks, so it reads "a\nb" where the document holds "a b".
// Each CRLF before or after the scalar remains.
func (f *Formatter) flowPlain(n *ast.StringNode) string {
	tk := n.Token
	text := f.origin(tk)
	merge := n == f.mergeKey
	plain := tk != nil && tk.Type == token.StringType
	if !merge && !plain {
		body := strings.TrimLeft(text, " \t\r\n")
		content := strings.TrimRight(body, " \t\r\n")
		lead, after := text[:len(text)-len(body)], body[len(content):]
		return joinLines(splitLines(lead)) + normalizeNewLineChars(content) + joinLines(splitLines(after))
	}
	var tail string
	if cm := f.dropped[tk]; cm != nil && f.existsComment {
		if rest, ok := strings.CutSuffix(text, lineBlanks(cm)); ok {
			text, tail = rest, text[len(rest):]
		}
	}
	body := strings.TrimLeft(text, " \t\r\n")
	content := strings.TrimRight(body, " \t\r\n")
	flow := f.flow > f.keyFlow && strings.ContainsAny(content, "\r\n:")
	dash := strings.Contains(strings.ReplaceAll(normalizeNewLineChars(content), " ", ""), "\n-")
	marker := bom.IsDocumentMarker(content) || strings.HasPrefix(content, "...") || strings.HasPrefix(content, bom.Mark)
	if !merge && !flow && !dash && !marker && !strings.Contains(content, "\t") {
		return text + tail
	}
	after := body[len(content):]
	blanks := len(after) - len(strings.TrimLeft(after, " \t"))
	return text[:len(text)-len(body)] + strconv.Quote(n.Value) + strings.ReplaceAll(after[:blanks], "\t", " ") + after[blanks:] + tail
}

func (f *Formatter) formatInteger(n *ast.IntegerNode) string {
	return f.formatScalar(n.Token, f.scalarOrigin(n.Token), yamlparse.ValueComment(n))
}

func (f *Formatter) formatFloat(n *ast.FloatNode) string {
	return f.formatScalar(n.Token, f.scalarOrigin(n.Token), yamlparse.ValueComment(n))
}

func (f *Formatter) formatBool(n *ast.BoolNode) string {
	return f.formatScalar(n.Token, f.scalarOrigin(n.Token), yamlparse.ValueComment(n))
}

func (f *Formatter) formatInfinity(n *ast.InfinityNode) string {
	return f.formatScalar(n.Token, f.scalarOrigin(n.Token), yamlparse.ValueComment(n))
}

func (f *Formatter) formatNan(n *ast.NanNode) string {
	return f.formatScalar(n.Token, f.scalarOrigin(n.Token), yamlparse.ValueComment(n))
}

// formatLiteral writes n, a block scalar. When the parser gives n the
// comment of the colon above it, as colonComment describes, the value of n
// holds the comments that n held. The formatter writes them after the
// comments of n. Comment lines can stand between the header and the dash or
// the colon before it. As formatScalar does, the formatter writes them above
// the header, and it writes the line comment of the header after the header.
// Go-yaml writes those comment lines between the header and the content, where
// the first of them sets the indent of the content.
//
// niceyaml: the parse of internal/docparse indents the empty lines at the
// end of a block scalar with the keep indicator "+". Go-yaml's printer
// then writes them. The last of them is bare when the printer writes a
// blank line after the scalar. The formatter writes each of those lines
// bare, wherever the scalar sits.
//
// Go-yaml misreads or refuses many block scalars whose value is empty or
// holds only spaces, tabs, and line breaks. It reads "|+" as "\n", and it
// refuses "k: |\n\n# c" and "- |\n\n- a". Go-yaml also drops the spaces at the
// end of a value under strip chomping, and the spaces and tabs at the end of
// a value that ends the input. It reads "|-\n  t \n" and "|\n  t\t" as "t".
// When the first content line starts with a tab, go-yaml takes the indent of
// the content from the character after the blanks of that line. So it refuses
// "|\n  \tt\n  u", and it drops the space from "|\n  \t u".
//
// Go-yaml counts the indentation indicator of a header from the wrong column
// in many places. It reads "!t |2\n   x" as "  x", where the value is " x".
// It also refuses "|2\n   x\n\n", because the last line holds fewer spaces than
// the indicator asks for.
//
// So the formatter writes each scalar that writtenQuoted reports as a
// double-quoted scalar on the line of its header. The text is "\"\"" for "|+",
// "\"\\n\"" for "|+\n\n", "\"t \"" for "|-\n  t \n", "\"\\tt\"" for
// "|-\n  \tt", and "\" x\"" for "|2-\n   x". Only the value and the
// indicator decide, so the form of a scalar does not depend on the text after
// it. The quotes hold the content, so the text leaves out the content lines.
// The token of the content also holds the indent of the next entry, and the
// text keeps that indent.
//
// Go-yaml also misreads or refuses a mapping whose explicit key is a block
// scalar. Its parser compares such keys by their headers, so it refuses
// "? |-\n  a\n: 1\n? |-\n  b\n: 2" as a duplicate key. Its scanner counts the
// indent of the value from the content of the key, and not from the column
// of the `?`. So it reads the value of "? |2\n   x\n: |2\n   x\n" as "x\n",
// and it refuses "? |\n    x\n: |\n  y". So the formatter writes the scalar
// that keyLiteral holds in the same double-quoted form, whatever the scalar
// and the value of its pair are, as in "? \"a\"\n: 1" for "? |-\n  a\n: 1".
//
// The formatter writes a scalar under a binary tag that spacedBase64 reports
// in double quotes too, as in "!!binary \"aGk=\"" for "!!binary >-\n  aG\n  k=".
// It writes a number that quotedNumber reports without quotes, as in
// "!!int 0x10" for "!!int |-\n  0x10". The field quoted then holds the header,
// so origin writes the text of the scalar in the place of the header.
//
// A block scalar that ends its document can lack the line break after its
// last line, as in "a: &x |\n  t". The formatter ends that line wherever the
// scalar sits, for two reasons. First, a line can follow the scalar in the
// text, such as an entry after an alias of the scalar, or the colon line of
// an explicit key without a colon. Second, go-yaml does not fold the line
// break before a last line of one character that ends the input. It reads
// ">-\n  foo\n  b" as "foo\nb", where the value is "foo b". When the value
// does not hold the added line break, the header takes strip chomping, as in
// "|-\n  t\n". The formatter does not add a line break to a scalar whose last
// line ends before a line of spaces, as in "|-\n  t\n  ".
func (f *Formatter) formatLiteral(n *ast.LiteralNode) string {
	content := f.origin(n.Value.Token)
	if strings.Contains(n.Start.Value, "+") {
		if indent, ok := blankline.Indent(n.Value.Token.Origin, n.Value.Value); ok {
			content = keptLines(blankline.Bare(content, indent))
		}
	}
	g := joinComments(yamlparse.ValueComment(n), n.Value.Comment)
	if g != nil {
		sort.SliceStable(g.Comments, func(i, j int) bool {
			return g.Comments[i].Token.Position.Offset < g.Comments[j].Token.Position.Offset
		})
	}
	header := f.origin(n.Start)
	spaced := n.Start == f.quoted
	quoted := spaced || writtenQuoted(n) || n == f.keyLiteral
	if quoted {
		if !spaced {
			header = strings.Replace(header, n.Start.Value, strconv.Quote(n.Value.Value), 1)
		}
	}
	var above, comment string
	if head, rest := f.splitHead(g, n.Start); head != nil || commentAbove(g, n.Start) {
		above = f.formatCommentGroup(head)
		comment = f.headLineComment(n.Start) + f.formatCommentGroup(rest)
	} else {
		comment = f.formatCommentGroup(g)
	}
	ended := endsLastLine(header+comment, n)
	switch {
	case quoted:
		if ended {
			content = content[strings.LastIndexAny(content, "\r\n")+1:]
			if !endsWithLineBreak(header + comment) {
				// A parse without comments leaves the line break after a
				// comment on the header to the token of the content.
				content = f.lineBreakAfter(n.Start, "") + content
			}
		} else {
			content = ""
			if !endsWithLineBreak(header + comment) {
				content = f.lineBreakAfter(n.Start, "")
			}
		}
	case !ended && !endsWithLineBreak(strings.TrimRight(content, " ")):
		if !endsWithLineBreak(n.Value.Value) {
			header = strings.Replace(header, n.Start.Value, strippedHeader(n.Start.Value), 1)
		}
		content += f.lineBreakAfter(n.Value.Token, "")
	}
	return above + f.liftedOrigin(n.Start, header) + comment + content
}

// keptLines returns content, the content of a block scalar with keep
// chomping, with a CRLF for each "\n" after its last line with text when a CRLF
// ends that line. The parse of internal/docparse writes "\n" for the last
// empty lines of such a scalar, also in a document with CRLF line breaks.
func keptLines(content string) string {
	end := len(strings.TrimRight(content, " \r\n"))
	if !strings.HasPrefix(strings.TrimLeft(content[end:], " "), "\r\n") {
		return content
	}
	return content[:end] + strings.NewReplacer("\r\n", "\r\n", "\n", "\r\n").Replace(content[end:])
}

// endsLastLine reports whether a line break ends the last line of n, a block
// scalar whose header has the text header. Only the last node of a parse can
// lack that line break. When that node ends an explicit key without a colon,
// as in "? |\n  t", the implicit null that the parser adds follows it.
//
// A scalar without content, such as "|", ends with its header. The parser
// reads a last line of blanks after a header with "+" as an empty line, so
// it reads "|+\n  " as "\n" although no line break ends that line. It reads
// the blanks past the indent of the content as content, so it reads
// "|\n  t\n   " as "t\n ".
func endsLastLine(header string, n *ast.LiteralNode) bool {
	origin, value := n.Value.Token.Origin, n.Value.Value
	next := n.Value.Token.Next
	if next != nil && next.Type == token.ImplicitNullType {
		next = next.Next
	}
	switch {
	case next != nil:
		return true
	case value == "":
		return endsWithLineBreak(strings.TrimRight(header+origin, " \t"))
	case endsWithLineBreak(value):
		return strings.ContainsAny(origin, "\r\n")
	default:
		return endsWithLineBreak(origin)
	}
}

// strippedHeader returns header, the header of a block scalar, with strip
// chomping. So "|" becomes "|-", and "|+" becomes "|-".
func strippedHeader(header string) string {
	if strings.Contains(header, "-") {
		return header
	}
	return strings.ReplaceAll(header, "+", "") + "-"
}

func (f *Formatter) formatMergeKey(n *ast.MergeKeyNode) string {
	return f.scalarOrigin(n.Token)
}

// enterPair sets underMerge for n, a pair that the formatter enters. It
// returns a func that restores underMerge.
func (f *Formatter) enterPair(n *ast.MappingValueNode) func() {
	outer := f.underMerge
	f.underMerge = n.Key.IsMergeKey()
	return func() { f.underMerge = outer }
}

// formatMappingValue writes n, a pair of a mapping.
//
// An explicit key in a flow collection that the document writes without
// a colon ends its text with its line comment and the line break after
// it. The formatter writes the colon after that line break, at the start
// of the next line. The parser refuses a value after such a colon when
// the flow collection sits under a block collection. The parser gives the
// pair an implicit null and copies the comment of the key onto it. A
// plain key keeps the space before the "#" of its comment in its own
// text, so go-yaml writes the value as "null# c". That text reads as a
// string. The formatter writes ": null" before the comment instead, on
// the line of the key, and it writes the comment once.
//
// Without a comment, the text of such a key ends with the blanks and the
// line breaks that follow it. Go-yaml writes the colon and the null after
// them. A comment line before the next "," or the "]" of a flow sequence
// then follows the colon on its line and joins the null or the key. The
// formatter writes the colon and the null right after the key, and the
// blanks and the line breaks after them. A colon right after a tag, an
// anchor, or an alias reads as part of its name, so a space comes before
// the colon there. The text of an alias key can end with the line comment
// of the alias, which comments out a colon after it. The formatter writes
// the colon and the null before that comment, as in "[{? z : null # d\n}]".
//
// The parser gives the comment lines between a key and its colon on a
// later line to the value of the pair as its head comment. Go-yaml writes
// them after the value. The formatter writes them above the colon, where
// the document has them. It leaves them out of the text of the value.
// In go-yaml's parser, that head comment takes the place of a line comment
// of the value. A head comment from the lines between the colon and the
// value takes its place too. The parser copy keeps that line comment after
// the head comment, in one group, and drops it only on the header line of
// a block scalar. The formatter writes the line comment after the value,
// also when droppedLineComment finds it because no node holds it. In a
// flow collection, the parser gives the comment lines above the colon to
// the null of a key that nullKey reports. The formatter writes those lines
// above the colon too, as nullKeyLines finds them.
func (f *Formatter) formatMappingValue(n *ast.MappingValueNode) string {
	// Each entry of a mapping counts the level of the mapping around its
	// key and its value.
	defer f.enterLevel()()
	before := f.entryText
	f.entryText = ""
	outerPair := f.keyPair
	f.keyPair = n
	defer func() { f.keyPair = outerPair }()
	moved := n == f.movedPair
	defer f.enterPair(n)()
	if explicit, ok := n.Key.(*ast.MappingKeyNode); ok && f.flow == 0 && !hasColon(n) {
		head := f.formatCommentGroup(n.Comment)
		defer f.markKey(explicit, before, head)()
		key, value := f.formatKeyWithoutColon(n, explicit)
		return head + f.pairText(n, key, value) + f.formatCommentGroup(yamlparse.ValueFootComment(n))
	}
	var above []*ast.CommentNode
	if hasColon(n) {
		above = f.commentsBefore(n.Value, n.Start, true)
		if explicit, ok := n.Key.(*ast.MappingKeyNode); ok && nullKey(explicit) {
			above = append(nullKeyLines(explicit), above...)
		}
	}
	f.move(above)
	defer f.unmove(above)
	if len(above) > 0 || f.commentAboveValue(n) {
		if end, cm := f.droppedLineComment(n); cm != nil {
			if f.dropped == nil {
				f.dropped = make(map[*token.Token]*token.Token)
			}
			f.dropped[end] = cm
			defer delete(f.dropped, end)
		}
	}
	if explicit, ok := n.Key.(*ast.MappingKeyNode); ok && nullKey(explicit) {
		head := f.formatCommentGroup(n.Comment)
		defer f.markKey(explicit, before, head)()
		key, after := f.formatNullKeyWithColon(n, explicit, above)
		value := f.formatAfterColon(after, n.Value)
		if null, ok := n.Value.(*ast.NullNode); ok && after == "" && !hasColon(n) && isImplicitNull(null) {
			// The parser copies the comment of the key onto the null.
			value = f.origin(null.Token)
		}
		if isImplicitNull(n.Value) {
			value = appendTail(value, f.colonTail(n))
		} else {
			value = f.colonTail(n) + value
		}
		return head + f.pairText(n, key, value) + f.formatCommentGroup(yamlparse.ValueFootComment(n))
	}
	head := f.formatCommentGroup(n.Comment)
	if explicit, ok := n.Key.(*ast.MappingKeyNode); ok {
		defer f.markKey(explicit, before, head)()
	}
	if s, ok := n.Key.(*ast.StringNode); ok && f.flow > 0 && hasColon(n) && len(above) > 0 && s.Value != "<<" {
		// niceyaml: comment lines can stand between a scalar key of a flow
		// mapping and its colon, as in "{a\n  # c\n  : 1}". Go-yaml
		// refuses a plain key above its colon, and a colon after a line
		// comment of the key. So the colon follows the key, then the line
		// comment of the key, and the comment lines take their own lines.
		// The value follows at the column of the colon, as in
		// "{a:\n  # c\n  1}".
		key := strings.TrimRight(f.formatKeyText(n.Key), " \t\r\n") + ":"
		if c := strings.TrimLeft(f.formatCommentGroup(n.Key.GetComment()), " \t"); c != "" {
			key += " " + c
		}
		key = f.formatAboveColon(key, above, n.Start)
		value := f.formatAfterColon("", n.Value)
		if isImplicitNull(n.Value) {
			value = appendTail(value, f.colonTail(n))
		} else {
			value = f.colonTail(n) + value
		}
		return head + f.pairText(n, key, value) + f.formatCommentGroup(yamlparse.ValueFootComment(n))
	}
	if g := f.emptyAnchorKeyComment(n); g != nil {
		// niceyaml: the name of an anchor without content holds the line
		// comment of a flow key without a colon, as in
		// "{!!str &x # c\n  }". Go-yaml writes the colon and the null
		// after that comment, where they read as part of it. The
		// formatter writes them before the comment, as it does for
		// "{&x !!str # c\n  }". After a "!!seq" or "!!omap" tag, the key
		// writes "[]" before the colon, as joinTagNode writes it.
		f.move(g.Comments)
		key := strings.TrimRight(f.formatKey(n, above), " \t\r\n")
		f.unmove(g.Comments)
		for _, cm := range g.Comments {
			f.write(cm.Token)
		}
		return head + key + " : null " + strings.TrimLeft(commentText(g), " \t") +
			f.formatCommentGroup(yamlparse.ValueFootComment(n))
	}
	// niceyaml: go-yaml refuses a "!!" tag outside the secondary scalar
	// tags on a scalar key, as verbatimKeyTag describes. So such a key
	// writes the tag in its verbatim form.
	f.verbatimKeyTags = f.scalarKey(n)
	var after []*ast.CommentNode
	if g := n.Key.GetComment(); g != nil && hasColon(n) && !commentAboveColon(n) {
		// niceyaml: the parser can give the comment after the colon to the
		// key, as in "!!str a: # c\n  b: 1" and "{&x a: # c\n  1}". A tag
		// or an anchor writes the comment of its node on its own line,
		// ahead of the rest of the key. So the text of the key leaves this
		// comment out, and only the code below writes it, after the colon.
		after = g.Comments
	}
	f.move(after)
	key := f.formatKey(n, above)
	// niceyaml: an alias whose text ends its line can come right before the
	// colon, at the end of an explicit key, as in "? - *a\n:\n  - 2", or
	// before an empty key. The colon starts a line after that text. So the
	// value keeps the line break before it, and a comment after the colon
	// keeps the blanks before its "#".
	f.lineEnded = false
	f.commentIndent = -1
	f.unmove(after)
	f.verbatimKeyTags = false
	if _, ok := n.Key.(*ast.MappingKeyNode); ok && f.flow > 0 && !hasColon(n) && isImplicitNull(n.Value) {
		g := f.unclaimed(keyComment(n.Key))
		c := commentText(g)
		if c != "" && (strings.HasSuffix(key, c) || commentText(n.Value.GetComment()) == c) {
			for _, cm := range g.Comments {
				if cm != nil {
					f.write(cm.Token)
				}
			}
			return head + strings.TrimSuffix(key, c) + ": null " + strings.TrimLeft(c, " \t") +
				f.formatCommentGroup(yamlparse.ValueFootComment(n))
		}
		if c == "" {
			trimmed := strings.TrimRight(key, " \t\r\n")
			rest := key[len(trimmed):]
			colon := ":"
			if endsWithProp(n.Key) {
				colon = " :"
			}
			var comment string
			if alias := keyAlias(n.Key); alias != nil {
				// The line comment of an alias ends the text of the key,
				// also when the alias follows a tag. The colon and the
				// null come before it, on the line of the alias.
				if body, _ := aliasCommentText(f.aliasComment(alias)); body != "" && strings.HasSuffix(trimmed, body) {
					comment = body
					trimmed = strings.TrimSuffix(trimmed, body)
				}
			}
			return head + trimmed + colon + f.formatNode(n.Value) + comment + rest +
				f.formatCommentGroup(yamlparse.ValueFootComment(n))
		}
	}
	if explicit, ok := n.Key.(*ast.MappingKeyNode); ok && f.flow > 0 && !hasColon(n) && endsLine(key) {
		// niceyaml: the text of the key can end its line, as in
		// "{? # d\n  !!str a # c\n  }" and "{? # d\n  !!str\n  }". The
		// colon then starts the next line, where go-yaml writes it at column
		// 0. The parser refuses that line under a block node. So the colon
		// takes the column of the `?`, as in
		// "{? # d\n  !!str a # c\n : null  }".
		key += strings.Repeat(" ", explicit.Start.Position.Column-1)
	}
	keyComment := f.formatCommentGroup(n.Key.GetComment())
	if _, explicit := n.Key.(*ast.MappingKeyNode); !explicit && f.flow > 0 && hasColon(n) && commentAboveColon(n) &&
		strings.HasPrefix(strings.TrimLeft(keyComment, " \t"), "#") {
		// niceyaml: an implicit key of a flow mapping can hold a line
		// comment when its colon stands on a later line, as in
		// "{a # c\n  : 1}". A plain scalar keeps the blanks before the
		// "#" in its own text. Go-yaml writes the colon between those
		// blanks and the comment, as in "a :# c", which the parser
		// refuses. So the formatter writes the blanks after the colon,
		// as in "a: # c". A quoted key leaves the blanks to the
		// comment, as in "{'a' # c\n  : 1}". The indent of the colon
		// line starts the line after the comment. Without it, the
		// value starts that line at column 0, where the parser refuses
		// it under a block node, as in "a: {'j': # c\n2}". A `<<` key
		// keeps its comment and the colon on the line below, because
		// go-yaml reads "<<:" as a merge key.
		//
		// The comment can also end the line of a tag above the rest of
		// the key, as in "{!t # c\n  &x : 1}" and "{!!str # c\n  a: 1}".
		// The formatter writes the key on one line without the comment,
		// as in "&x null", "&x !!seq []", or "!!str    a". The blanks before
		// the "#" belong to the tag, and the text can leave them out with
		// the tag. So the comment takes one blank before its "#" when the
		// key gives it none. The text of the key can still end its line, as
		// in "{!!str # c\n  a\n  : 1}". The colon then starts the next line
		// at its column, and the comment follows the colon.
		trimmed := strings.TrimRight(key, " \t")
		ends := endsLine(keyComment)
		indent := ""
		if ends {
			indent = strings.Repeat(" ", n.Start.Position.Column-1)
		}
		if s, ok := n.Key.(*ast.StringNode); ok && ends && s.Token.Type == token.StringType && s.Value == "<<" {
			key += keyComment + indent
			keyComment = ""
		} else {
			blanks := key[len(trimmed):]
			if !strings.HasPrefix(keyComment, " ") && !strings.HasPrefix(keyComment, "\t") && blanks == "" {
				blanks = " "
			}
			keyComment = blanks + keyComment + indent
			key = trimmed
			if endsLine(key) {
				key += strings.Repeat(" ", n.Start.Position.Column-1)
			}
		}
	}
	if f.flow > 0 && !hasColon(n) && plainMergeKey(n.Key) && isImplicitNull(n.Value) && endsLine(keyComment) {
		// niceyaml: a plain "<<" key of a pair without a colon can end its
		// line with a comment, as in "{<< # c\n  }". Go-yaml writes
		// the colon before that comment, as in "{<< :# c\n null# c\n  }".
		// With the colon on its line, the "<<" reads as a merge key. So the
		// formatter keeps the comment in the text of the key. The colon
		// starts the next line at the column of the token after the key, as
		// it does for "{&x << # c\n  }". The parser copies the comment onto
		// the null, so the null leaves out that copy.
		if next := tokenAfter(keyEnd(n.Key)); next != nil && next.Position != nil {
			key += keyComment + strings.Repeat(" ", next.Position.Column-1)
			keyComment = ""
			copied := copiedComments(n.Value.GetComment(), n.Key.GetComment())
			f.move(copied)
			defer f.unmove(copied)
		}
	}
	if _, explicit := n.Key.(*ast.MappingKeyNode); !explicit && f.flow > 0 && !hasColon(n) && endsLine(keyComment) {
		// niceyaml: the comment of a tag above the rest of an implicit key
		// follows the null. For "{!!seq # c\n  &x}", the text is
		// "{&x   !!seq []: null # c\n    }". The comment ends the line, so
		// the token after the key starts the next line. In the document,
		// that token can stand on the line of the key, and its text then
		// does not hold an indent. At column 0, the parser refuses the token
		// under a block node. So it keeps its column in the document.
		keyComment += tailIndent(n.Key)
	}
	if cm := f.colonComment(n); keyComment == "" && cm != nil {
		// The parser gives the comment of the colon to a node of the
		// value. The formatter writes it after the colon, where the
		// document has it, and leaves it out of the text of the value.
		keyComment = f.formatComment(cm)
		moved := []*ast.CommentNode{cm}
		f.move(moved)
		defer f.unmove(moved)
	}
	if explicit, ok := n.Key.(*ast.MappingKeyNode); ok && f.flow > 0 && endsLine(keyComment) &&
		f.flowSequenceKeyWithoutColon(explicit) {
		// niceyaml: in a flow sequence, a key without a colon keeps the
		// line of its `?`. The comment of that line follows the null, as
		// in "[k, {?  j: null # x\n }]". Go-yaml inserts a null value in
		// front of a value left of the `?`, so it refuses "[k, ? # x\n
		// j: null]". The comment ends its line, so the token after the key
		// starts the next line. Go-yaml's formatter writes that token at
		// the start of the line, left of the block node that holds the
		// sequence, where the parser refuses it. The token keeps its
		// column in the document instead. When the key has a line comment of
		// its own, formatMappingKey writes the comment after the `?` on the
		// line of the `?`, and the key starts on the next line.
		keyComment += tailIndent(explicit)
	}
	if explicit, ok := n.Key.(*ast.MappingKeyNode); ok && keyComment != "" && indicatorLineComment(explicit) &&
		(hasColon(n) && commentAboveColon(n) || !hasColon(n) && f.flow > 0 && !f.flowSequenceKeyWithoutColon(explicit)) {
		// niceyaml: the formatter keeps the comment after the "?" on the
		// line of the "?", and the key starts on the next line, as in
		// "? # x\n  a". After the colon, the comment moves the value to the
		// next line, where a key in a sequence entry fails to parse. At the
		// end of the key, the comment becomes a line of a block scalar that
		// ends the key. In a flow collection, the comment after the colon or
		// after the null of a key without a colon moves the rest of the
		// collection to the start of the next line. That line sits left of
		// the block node that holds the collection, as in
		// "a: {?  j: # x\n2}", and the parser refuses it. In a flow
		// collection, the colon can share the line of the "?", as in
		// "{? j: # x\n  2}". The parser gives the comment after that colon
		// to the key too. The formatter writes that comment after the colon,
		// where the document has it.
		key = commentAfterIndicator(key, keyComment)
		keyComment = ""
	}
	if s, kept, commented, ok := f.quotedKeyBeforeContinuedValue(n); ok && !commented {
		// niceyaml: go-yaml refuses a quoted explicit key right before
		// the colon of a continued value, as quotedKeyBeforeContinuedValue
		// describes. So the formatter writes the key as an implicit key,
		// unless the text of the key holds a comment. A key that keeps
		// its props takes an empty comment after it instead. A comment
		// between the key and the colon ends go-yaml's count, so such a
		// key keeps its text.
		indent := strings.Repeat(" ", n.Key.GetToken().Position.Column-1)
		if kept {
			key = commentAfterKey(key)
		} else if implicit, ok := implicitQuotedKey(key, s, indent); ok {
			key = implicit
		}
	} else if !ok && len(above) == 0 && f.quotedTextBeforeContinuedValue(n, key) {
		// niceyaml: the formatter writes some keys as a quoted scalar that
		// the document does not hold, such as an alias of a tag without
		// content. Go-yaml refuses such a key too.
		key = commentAfterKey(key)
	}
	implicit, merge := f.implicitMergeKey(n, key)
	if merge {
		// niceyaml: go-yaml reads an explicit "<<" key as a "<<" string
		// key, as implicitMergeKey describes.
		key = implicit
	}
	// niceyaml: a mapping in the value sets movedPair, movedColumn, and
	// laterPair for its own pairs. The code below reads them for n.
	movedPair, movedColumn, laterPair := f.movedPair, f.movedColumn, f.laterPair
	value := f.formatAfterColon(keyComment, n.Value)
	f.movedPair, f.movedColumn, f.laterPair = movedPair, movedColumn, laterPair
	if isImplicitNull(n.Value) {
		value = appendTail(value, f.colonTail(n))
	} else {
		value = f.colonTail(n) + value
	}
	if merge && f.flow == 0 {
		value = f.compactValueBelow(n, value)
	}
	if moved {
		// niceyaml: a line of the value can stand left of the key only
		// when the key follows its tag, as indentValue describes.
		value = f.indentValue(value, n.Value, f.movedColumn)
	}
	colon := f.colonText(n)
	if text, ok := f.propsKeyBeforeContinuedValue(n, key); ok {
		// niceyaml: go-yaml refuses an implicit key with props and
		// content before a continued value, and it misreads the first key
		// below a local tag, as propsKeyBeforeContinuedValue describes.
		key, colon = text, ":"
	}
	if _, ok := nodeUnderProps(n.Key).(*ast.MergeKeyNode); ok || merge {
		// niceyaml: go-yaml reads a "<<" key as a merge key only when no
		// tab stands before its colon and a space or a line break follows
		// the colon. It reads a string key in "<<\t: {a: 1}",
		// "<<:\t{a: 1}", and "{? <<:{a: 1}}". So the colon follows the
		// "<<" at once. A space takes the place of a tab right after the
		// colon, and it comes before a value that touches the colon.
		key = strings.TrimRight(key, " \t")
		if strings.IndexAny(value, " \r\n") != 0 {
			value = " " + strings.TrimPrefix(value, "\t")
		}
	}
	return head + f.pairText(n, key+colon, value) + f.formatCommentGroup(yamlparse.ValueFootComment(n))
}

// propsKeyBeforeContinuedValue rewrites key, the text of the implicit key of
// n, a pair of a block mapping. It rewrites a text that starts with props
// and holds content after them when continuedValue reports the value of n,
// as in "!!str a: |", "&x !!str a: |", or "!t a: x\n  y". niceyaml: go-yaml
// counts the indent of the value from the column of the scalar of the key,
// which stands right of the props. So it refuses such a key with
// "value is not allowed in this context", also when an alias writes the
// value. It reads the props on a key without content before a block scalar,
// as in "!!str : |", and it reads a key without props. Before every value,
// it misreads a key without props that firstKeyUnderTag reports. So
// propsKeyBeforeContinuedValue rewrites that key before every value, as in
// "!t\n  ? 010\n  : |" and "!t\n  ? 010\n  : x".
//
// The formatter writes a plain key under a `?`, and the colon starts the
// next line at the column of the key, as in "? !!str a\n: |\n  x" and
// "- ? !!str a\n  : x\n    y". The text of the key already holds the
// verbatim form that verbatimKeyTag returns for a "!!" tag outside the
// secondary scalar tags. So "!!foo a: |" gives
// "? !<tag:yaml.org,2002:foo> a\n: |". Go-yaml reads that text as the
// decoder reads the key, with its tag and its anchor. A plain key that ends
// in a colon, as in "!t a:: |", takes double quotes, because the text
// "? !t a:" opens a mapping under the `?`. The plain keys "-" and "?" take
// double quotes too, because "? !t -" opens a sequence and "? !t ?" opens a
// mapping.
//
// Go-yaml also refuses a quoted key under a `?` before such a value, as in
// "? !!str 'a'\n: |". So a quoted key leaves out its props instead, as in
// "'a': |", when stringProps reports its props. A quoted scalar reads as a
// string without the tag. Other props can change the value of the key, or
// an alias can name the anchor. So such a key keeps its props under a `?`
// with an empty comment after it, as in "? !!int '1' #\n: |". Go-yaml
// counts the indent of the value from the column of the quoted key, as
// quotedKeyBeforeContinuedValue describes, and a comment after the key ends
// that count. When the key follows the collection tag of its mapping, the
// colon takes the column that collectionTagBeforeKey returned for the key.
//
// A plain key such as the one of "&a --- a: |" stands in double quotes in
// the text, as flowPlain describes. So it reads as a quoted key here, as in
// "\"--- a\": |".
func (f *Formatter) propsKeyBeforeContinuedValue(n *ast.MappingValueNode, key string) (string, bool) {
	if f.flow > 0 || !hasColon(n) || isExplicitKey(n.Key) {
		return "", false
	}
	start := strings.LastIndexAny(key, "\r\n") + 1
	start += len(key[start:]) - len(strings.TrimLeft(key[start:], " \t"))
	body := strings.TrimRight(key[start:], " \t")
	var props []string
	for strings.HasPrefix(body, "!") || strings.HasPrefix(body, "&") {
		end := strings.IndexAny(body, " \t")
		if end < 0 {
			end = len(body)
		}
		props = append(props, body[:end])
		body = strings.TrimLeft(body[end:], " \t")
	}
	rewrites := f.continuedValue(n.Value)
	if len(props) == 0 {
		rewrites = f.firstKeyUnderTag(n)
	}
	if !rewrites || body == "" || body[0] == '[' || body[0] == '{' {
		return "", false
	}
	if strings.HasSuffix(body, ":") || body == "-" || body == "?" {
		quotedBody := strconv.Quote(body)
		key = key[:strings.LastIndex(key, body)] + quotedBody
		body = quotedBody
	}
	quoted := body[0] == '\'' || body[0] == '"'
	if quoted && f.stringProps(props) {
		return key[:start] + body, true
	}
	tk := getFirstToken(n.Key)
	if tk == nil {
		return "", false
	}
	column := tk.Position.Column - 1
	if n == f.movedPair {
		column = f.movedColumn
	} else if c, ok := keyAfterCollectionTag(n); ok {
		column = c
	}
	text := strings.TrimRight(key[start:], " \t")
	if quoted {
		text += " #"
	}
	return key[:start] + "? " + text + f.lineBreakAfter(tk, "") + strings.Repeat(" ", column), true
}

// collectionTagBeforeKey reports whether the text needs the first key of a
// block mapping on the line after n, the collection tag of the mapping. It
// reports false when n does not end right before that key on its line, as
// keyOnTagLine reports. The text needs the key on the next line in these
// cases:
//
//   - continuedValue reports the value of the key, as
//     keyAfterCollectionTag describes.
//   - The mapping has a later pair. The later keys line up with the first
//     key in the document, and the text keeps their column. The column of a
//     key after n can change, because the first line of the text loses its
//     indent, and a verbatim n takes its short form. A second key then nests
//     under the first key, or the parser refuses it, as in
//     "!!map a : {}\n        b: 2". Go-yaml misreads the second key also
//     when the two keys line up.
//   - The mapping is the value of a key that afterShiftedKey reports.
//   - The mapping is the value of an explicit merge key, as mergedCompact
//     reports.
//   - An anchor stands before n on its line, and another tag stands on a
//     line above it, as anchorUnderTag reports.
//
// It returns the column that keyOnTagLine returns. It puts the pair and that
// column into movedPair and movedColumn, so propsKeyBeforeContinuedValue
// writes the colon of the key at the column of the key.
//
// It also returns the plain "<<" of that key when plainMergeKey reports
// the key, as in "!!map <<: |", and nil otherwise. The scanner reads a
// "<<" right after a tag as a string. Go-yaml and the decoder read the
// "<<" at the start of the next line as a merge key. So the callers put the
// scalar into mergeKey while they write the mapping, and flowPlain quotes
// it, as in "!!map\n  \"<<\": |".
func (f *Formatter) collectionTagBeforeKey(n *ast.TagNode) (column int, merge *ast.StringNode, ok bool) {
	pair, column, ok := f.keyOnTagLine(n)
	if !ok || !hasLaterPair(n.Value) && !f.afterShiftedKey(n) &&
		!f.mergedCompact(n) && !anchorUnderTag(n) && !f.continuedValue(pair.Value) {
		return 0, nil, false
	}
	f.movedPair, f.movedColumn = pair, column
	return column, mergeKeyScalar(pair.Key), true
}

// mergeKeyScalar returns the plain "<<" of key when plainMergeKey reports
// key, and nil otherwise.
func mergeKeyScalar(key ast.MapKeyNode) *ast.StringNode {
	if !plainMergeKey(key) {
		return nil
	}
	s, _ := nodeUnderProps(key).(*ast.StringNode)
	return s
}

// afterShiftedKey reports whether n, a collection tag, starts the value of a
// key whose end stands at another column in the text than in the document.
// That holds for the key of movedPair. It also holds for an implicit alias
// key, because the formatter writes the key as the node of its anchor. In
// "!!map\n  [a]: !!map b: [1,\n   2]", the parser refuses the last line,
// because it lies left of the second tag.
func (f *Formatter) afterShiftedKey(n *ast.TagNode) bool {
	pair := f.keyPair
	if pair == nil || pair != f.movedPair && (isExplicitKey(pair.Key) || !aliasKey(pair.Key)) {
		return false
	}
	return startsValue(pair, n)
}

// startsValue reports whether n, a tag, starts the value of pair. An anchor
// can stand before n.
func startsValue(pair *ast.MappingValueNode, n *ast.TagNode) bool {
	value := pair.Value
	if anchor, ok := value.(*ast.AnchorNode); ok {
		value = anchor.Value
	}
	return value == ast.Node(n)
}

// mergedCompact reports whether n, a collection tag, starts the value of an
// explicit merge key on the line of the colon of that key, as in
// "? <<\n: !!map a: 1".
//
// implicitMergeKey writes such a key as "<<:", and an implicit key cannot
// take a block mapping on its line. So the first key of the mapping starts
// the next line. There, a plain "<<" key takes quotes, and the later lines
// of a value stand right of the key, as in "<<: !!map\n  a: x\n   y".
func (f *Formatter) mergedCompact(n *ast.TagNode) bool {
	pair := f.keyPair
	return pair != nil && startsValue(pair, n) && explicitMergeKey(pair) && compactBlockValue(pair)
}

// keyOnTagLine returns the first pair of the mapping under n, a collection
// tag of a block mapping. It also returns the column, counted from 0, for
// the key of that pair on the line after n. It reports whether n ends right
// before the key and keyAfterTag reports the pair.
//
// The later keys of the mapping line up with its first key in the document,
// and the text keeps their column. So the first key takes the column of the
// second key. In a mapping with one pair, it takes the column that
// keyAfterTag returns.
//
// It reports false in flow text, where the key keeps the line of n.
func (f *Formatter) keyOnTagLine(n *ast.TagNode) (*ast.MappingValueNode, int, bool) {
	if f.flow > 0 {
		return nil, 0, false
	}
	pair := pairAfterTag(n)
	if pair == nil {
		return nil, 0, false
	}
	column, ok := keyAfterTag(pair, n.Start)
	if m, isMap := n.Value.(*ast.MappingNode); isMap && len(m.Values) > 1 {
		if next := getFirstToken(m.Values[1].Key); next != nil && next.Position != nil {
			column = next.Position.Column - 1
		}
	}
	return pair, column, ok
}

// pairAfterTag returns the first pair of the mapping under n, a tag. It
// returns nil when n is not a collection tag of a block mapping, or when the
// first key of the mapping is not the token right after n.
//
// The Next link of n finds the key, because the Prev link of the key does
// not always name n. For a mapping under a `?` without a colon, as in
// "? !!map a: 1", the parser puts the null value of the `?` into that Prev
// link.
func pairAfterTag(n *ast.TagNode) *ast.MappingValueNode {
	if !collectionTag(n) {
		return nil
	}
	var pair *ast.MappingValueNode
	switch value := n.Value.(type) {
	case *ast.MappingNode:
		if value.IsFlowStyle || len(value.Values) == 0 {
			return nil
		}
		pair = value.Values[0]
	case *ast.MappingValueNode:
		pair = value
	default:
		return nil
	}
	if tk := getFirstToken(pair.Key); tk == nil || n.Start.Next != tk {
		return nil
	}
	return pair
}

// flowMergeKey returns the plain "<<" that is the first key of the mapping
// under n, a tag, when the formatter writes that mapping in flow text and
// pairAfterTag reports the key. It returns nil otherwise.
//
// The scanner reads a "<<" right after a collection tag as a string, as in
// "[!!map <<: {z: 1}]". In flow text, the mapping gets braces, as in
// "[!!map {\"<<\": {z: 1}}]". Go-yaml and the decoder read a plain "<<"
// after the "{" as a merge key, so quoteUnder puts the key into mergeKey
// and the text quotes it. The same holds for a block mapping that an alias
// writes into a flow collection.
func (f *Formatter) flowMergeKey(n *ast.TagNode) *ast.StringNode {
	if f.flow == 0 {
		return nil
	}
	pair := pairAfterTag(n)
	if pair == nil {
		return nil
	}
	return mergeKeyScalar(pair.Key)
}

// hasLaterPair reports whether n is a mapping with a pair after its first.
func hasLaterPair(n ast.Node) bool {
	m, ok := n.(*ast.MappingNode)
	return ok && len(m.Values) > 1
}

// placeTaggedKey returns tag, the text of n, a tag, and text, the text of
// the node of n, for a caller that joins the two. It changes them when
// keyOnTagLine reports n and text starts with a tag or a flow collection. A
// line break and an indent to the column of keyOnTagLine then take the place
// of the blanks between the two texts. It returns both unchanged otherwise,
// and when tag already ends its line.
//
// niceyaml: an alias key writes the tag of its anchor. So for
// "!!map *x : 1", the two texts give "!!map !!str k: 1" when x anchors
// "!!str k". The parser refuses the second tag on the line of the first.
// Both libraries read the key at the start of the next line, as in
// "!!map\n!!str k: 1". The parser also refuses a flow sequence there, as in
// "!!map [a]: 1", and it reads "!!map\n[a]: 1". A scalar key without a tag
// keeps the line of n, as in "!!map k: 1".
func (f *Formatter) placeTaggedKey(n *ast.TagNode, tag, text string) (string, string) {
	pair, column, ok := f.keyOnTagLine(n)
	trimmed := strings.TrimRight(tag, " \t")
	if !ok || !startsWithTag(text) && !startsWithFlow(text) || endsLine(trimmed) {
		return tag, text
	}
	text = f.indentValue(strings.TrimLeft(text, " \t"), pair.Value, column)
	return f.tagAboveKey(n, tag, column), text
}

// tagAboveKey returns tag, the text of n, a collection tag, for a caller
// that writes the first key of the mapping of n on the next line. The text
// ends with the indent of that key, which starts at column.
//
// A local tag can stand on the line above n, as in "!t\n  !!map a: 1". The
// parser reads both tags on the mapping only when the key follows n on its
// line. It refuses "!t\n  !!map\n  a: 1". So the text leaves out n there, as
// in "!t\n  a: 1". The decoder reads that mapping as it reads the mapping
// with both tags. When a tag that the text leaves out starts its line, the
// key takes its place there, so tagAboveKey does not add a line break.
func (f *Formatter) tagAboveKey(n *ast.TagNode, tag string, column int) string {
	indent := strings.Repeat(" ", column)
	i := strings.Index(tag, f.tagValue(n.Start))
	if i < 0 || !underTag(n) {
		return strings.TrimRight(tag, " \t") + f.lineBreakAfter(n.Start, "") + indent
	}
	lead := strings.TrimRight(tag[:i], " \t")
	if prev := n.Start.Prev; prev != nil && prev.Position.Line < n.Start.Position.Line {
		return lead + indent
	}
	return lead + f.lineBreakAfter(n.Start, "") + indent
}

// underTag reports whether another tag of the node of n, a tag, stands
// before n. Anchors and comments can stand between the two.
func underTag(n *ast.TagNode) bool {
	tk := beforeAnchors(n.Start)
	for tk != nil && tk.Type == token.CommentType {
		tk = beforeAnchors(tk)
	}
	return tk != nil && tk.Type == token.TagType
}

// anchorUnderTag reports whether an anchor stands right before n, a tag, on
// its line, and underTag reports n, as in "!t\n  &m !!map a: 1". joinTagNode
// writes the outer tag in the place of that anchor. The parser refuses the
// two tags side by side there, as in "&m\n  !t !!map a: 1". It reads
// "&m\n  !t\n  a: 1", which tagAboveKey writes for a key on the next line.
func anchorUnderTag(n *ast.TagNode) bool {
	prev := n.Start.Prev
	return isAnchorName(prev) && prev.Position.Line == n.Start.Position.Line && underTag(n)
}

// indentValue returns text with the lines after its first line moved right
// by the same count of spaces, so that each of them starts right of column.
// The text ends with value, the value of a key that the formatter puts at
// column on the line after the tag of its mapping. The parser reads a line
// of a flow collection or a quoted scalar left of the key only when the key
// follows the tag on its line, as in "!!map a: [1,\n  2]". The lines of a
// block collection cannot stand left of the key, so indentValue does not
// move them.
func (f *Formatter) indentValue(text string, value ast.Node, column int) string {
	if f.anchorNodeMap != nil {
		value = f.nodeUnderAliases(value)
	}
	if blockCollection(value) || lineBreaks(text) == 0 {
		return text
	}
	lines, breaks := splitLines(text)
	last := len(lines)
	if strings.Trim(lines[last-1], " \t") == "" {
		// The blanks after the last line break can be the indent of the
		// next key.
		last--
	}
	indentPast(lines[1:last], column+1)
	return joinLines(lines, breaks)
}

// startsWithTag reports whether text, the text of a node, starts with a
// tag, also when blanks and anchors stand before the tag on its line.
func startsWithTag(text string) bool {
	return strings.HasPrefix(afterAnchors(text), "!")
}

// afterAnchors returns text, the text of a node, without the blanks and the
// anchors before the rest of the node on its line.
func afterAnchors(text string) string {
	text = strings.TrimLeft(text, " \t")
	for strings.HasPrefix(text, "&") {
		end := strings.IndexAny(text, " \t")
		if end < 0 {
			return ""
		}
		text = strings.TrimLeft(text[end:], " \t")
	}
	return text
}

// startsWithFlow reports whether text, the text of a node, starts with a
// flow collection, also when blanks and anchors stand before it.
func startsWithFlow(text string) bool {
	text = afterAnchors(text)
	return strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{")
}

// quoteMergeKey puts s into mergeKey when s is not nil, so flowPlain
// quotes it. It returns a func that restores mergeKey.
func (f *Formatter) quoteMergeKey(s *ast.StringNode) func() {
	if s == nil {
		return func() {}
	}
	prev := f.mergeKey
	f.mergeKey = s
	return func() { f.mergeKey = prev }
}

// stringProps reports whether each of props, the props of a quoted key
// that propsKeyBeforeContinuedValue rewrites, is a str tag or an anchor that
// no alias in the text names. The text writes each alias of the anchor as
// the node of the anchor when anchorNodeMap is set.
func (f *Formatter) stringProps(props []string) bool {
	for _, prop := range props {
		switch {
		case strings.HasPrefix(prop, "&") && f.anchorNodeMap != nil:
		case prop == "!!str":
		default:
			return false
		}
	}
	return true
}

// keyAfterCollectionTag reports whether n, a pair of a block mapping, has
// an implicit key that follows the tag of its mapping on the line of that
// tag, as in "!!map a: |". It returns the column, counted from 0, of the
// first prop of the mapping on that line, such as the column of "&m" in
// "- &m !!map a: |". propsKeyBeforeContinuedValue checks that
// continuedValue reports the value of n, and collectionTagBeforeKey checks
// whether the text needs the key on the next line.
//
// niceyaml: the decoder reads such a tag on the mapping of the key, as
// go-yaml reads "!!map a: x". Go-yaml refuses that layout before a value
// that continuedValue reports, with "value is not allowed in this context".
// It reads the key at the start of the next line, as in
// "!!map\n  a: |\n    x" and "!!map\n  a: x\n   y". So the formatter writes
// the key there, at the column of the first prop or at the column of the
// second key, as keyOnTagLine describes. It writes other keys there too, as
// collectionTagBeforeKey and placeTaggedKey describe.
func keyAfterCollectionTag(n *ast.MappingValueNode) (int, bool) {
	if n == nil {
		return 0, false
	}
	tk := getFirstToken(n.Key)
	if tk == nil {
		return 0, false
	}
	return keyAfterTag(n, tk.Prev)
}

// keyAfterTag is keyAfterCollectionTag for a caller that knows tag, the
// token right before the key of n.
func keyAfterTag(n *ast.MappingValueNode, tag *token.Token) (int, bool) {
	if n.IsFlowStyle || !hasColon(n) || isExplicitKey(n.Key) {
		return 0, false
	}
	tk := getFirstToken(n.Key)
	if tk == nil || tk.Position == nil {
		return 0, false
	}
	if tag == nil || tag.Type != token.TagType || tag.Position.Line != tk.Position.Line {
		return 0, false
	}
	first := tag
	for p := tag.Prev; p != nil && p.Position.Line == tag.Position.Line &&
		(p.Type == token.AnchorType || p.Type == token.TagType || isAnchorName(p)); p = p.Prev {
		first = p
	}
	return first.Position.Column - 1, true
}

// verbatimKeyTag returns the verbatim form of prop, a tag of a key that
// scalarKey reports, when prop is a "!!" tag outside the secondary scalar
// tags, as in "!<tag:yaml.org,2002:foo>" for "!!foo". niceyaml: go-yaml
// does not read such a tag together with the scalar after it. So it
// refuses the tag on an implicit key of a mapping with more than one
// pair, as in "!!foo a: x\nb: y" and "{!!foo a: x, b: y}". It also refuses the
// tag before a scalar under a `?`, as in "? !!foo a\n: x". In a flow
// collection, it can also read the tag under a `?` as a null key without an
// error, as in "{? !!foo a: x, b: y}". It reads the verbatim form in each of
// these places. In a flow collection, flowTag escapes the "," of that form, as
// in "{!<tag:yaml.org%2C2002:foo> a: x, b: y}". The pairs of a collection that
// is an alias key of a block mapping keep the ",", because go-yaml refuses a
// collection as a key under any tag.
//
// A "!!merge" tag keeps its text too. The decoder reads "? !!merge <<" as
// a merge key, but go-yaml reads the verbatim form as a "<<" string key, which
// does not merge a mapping. implicitMergeKey writes the key under the "!!"
// form as an implicit key, which go-yaml reads as a merge.
func (f *Formatter) verbatimKeyTag(prop string) (string, bool) {
	if !strings.HasPrefix(prop, "!!") {
		return "", false
	}
	switch token.ReservedTagKeyword(prop) {
	case token.IntegerTag, token.FloatTag, token.StringTag, token.BinaryTag,
		token.TimestampTag, token.BooleanTag, token.NullTag, token.MergeTag:
		return "", false
	}
	return f.flowTag(yamlscan.VerbatimTag("tag:yaml.org,2002:" + prop[2:])), true
}

// scalarKey reports whether n, a pair of a block mapping or of a flow
// collection, has a key whose node is a scalar under its props, as in
// "!!foo a: x", "? !!foo a\n: x", and "{!!foo a: x}". The key can also be
// an alias of such a scalar, which the formatter writes in place of the
// alias. The tags of such a key take the verbatim form that verbatimKeyTag
// returns. scalarKey does not report a key without content, as in
// "!!foo : x" and "{!!foo : x}", because go-yaml reads the text that the
// formatter writes for it.
func (f *Formatter) scalarKey(n *ast.MappingValueNode) bool {
	var key ast.Node = n.Key
	if explicit, ok := n.Key.(*ast.MappingKeyNode); ok {
		key = explicit.Value
	}
	key = nodeUnderProps(key)
	if alias, ok := key.(*ast.AliasNode); ok && f.anchorNodeMap != nil {
		key = nodeUnderProps(f.anchorNodeMap[f.aliasKey(alias)])
	}
	_, ok := key.(ast.ScalarNode)
	return ok && !isImplicitNull(key)
}

// continuedValue reports whether value, past its anchors and tags, is a
// block scalar that blockScalarOf reports or a plain scalar on several
// lines, such as "|\n  x" or "x\n  y". It also reports an alias that leads
// to such a scalar, also through other aliases, because the formatter writes
// the scalar in place of the alias.
//
// niceyaml: go-yaml counts the indent of the value of a block mapping from
// the column of the scalar of its key, and not from the column where the
// key starts. Props before that scalar and a `?` before a quoted scalar
// move the scalar to the right. The lines of the value can then stand at
// or left of that column, and go-yaml refuses them. So the formatter
// rewrites such a key before a value that continuedValue reports. Go-yaml
// does not count the indent of the lines of a quoted scalar or of a flow
// collection, so continuedValue does not report them. It does not report a
// block scalar that writtenQuoted reports for the same reason. It does report
// a scalar under a tag that taggedText reports, because go-yaml reads the
// rewritten key before a scalar on one line too.
func (f *Formatter) continuedValue(value ast.Node) bool {
	if f.anchorNodeMap != nil {
		value = f.nodeUnderAliases(value)
	}
	value = nodeUnderProps(value)
	if s, ok := value.(*ast.StringNode); ok && s.Token != nil && s.Token.Type == token.StringType {
		return strings.ContainsAny(strings.Trim(s.Token.Origin, " \t\r\n"), "\r\n")
	}
	_, ok := blockScalarOf(value)
	return ok
}

// quotedKeyBeforeContinuedValue reports whether n, a pair of a block
// mapping, has an explicit key whose node is a quoted scalar, and a value
// that continuedValue reports, as in "? \"a\"\n: |\n  x" and
// "? \"a\"\n: x\n  y". Comments can stand between the `?` and the key, as
// in "? # c\n  \"a\"". Anchors and a str tag can stand before the scalar,
// as in "? &k !!str \"a\"". The key can also be an alias of such a scalar,
// as in "? *m" for "m: &m \"a\"". The formatter writes the node of the
// anchor in place of the alias. quotedKeyBeforeContinuedValue returns the
// quoted scalar.
//
// niceyaml: go-yaml counts the indent of the value from the column of the
// quoted scalar right before its colon. Under a `?`, that scalar stands
// right of the indent of the mapping. So go-yaml reads the later lines of
// the value as a new value, and it refuses that value with
// "value is not allowed in this context". The same holds for
// "? 'a'\n: >\n  x" and for "? !!str \"a\"\n: |\n  x". Go-yaml reads the
// implicit key of "\"a\": |\n  x" with the value "x\n", as the decoder
// reads the pair. A comment between the key and the colon ends the count,
// as in "? \"a\" # c\n: |", so go-yaml reads that layout. Go-yaml refuses
// an anchor or a tag on an implicit key before such a value, as
// anchoredKeyBeforeContinuedValue describes and as in "!!str \"a\": |". So
// the implicit key leaves out the anchor and the str tag, which changes
// nothing in the string of a quoted scalar. The text writes each alias of
// the anchor as the node of the anchor, so no alias in the text names the
// anchor. Comments can also stand between the props and the scalar, as in
// "? &k # c\n  \"a\"". implicitQuotedKey decides whether the text of the
// key keeps such a comment.
//
// A key under any other tag keeps its `?` and its props, because the tag
// can change the value of the key, as in "? !!int '1'\n: |". So does a key
// with an anchor that an alias in the text can name, because anchorNodeMap
// is nil. The decoder always sets anchorNodeMap, so only FormatNode and
// FormatFile write that key. Go-yaml refuses that layout too, but a comment
// after the key ends the count. So the formatter writes an empty comment
// there, as in "? !!int '1' #\n: |", and go-yaml reads that text as the
// decoder reads the pair. quotedKeyBeforeContinuedValue reports such a key
// with kept.
//
// quotedKeyBeforeContinuedValue reports a key with a comment between the
// key and the colon too, and it sets commented for such a key. That
// comment ends the count, so the key keeps its text and its comment. In
// each of these layouts, a "!!" tag outside the secondary scalar tags
// takes the verbatim form that verbatimKeyTag returns, as scalarKey
// describes. So "? !!foo 'a' # c\n: |" gives
// "? !<tag:yaml.org,2002:foo> 'a' # c\n: |".
func (f *Formatter) quotedKeyBeforeContinuedValue(n *ast.MappingValueNode) (s *ast.StringNode, kept, commented, ok bool) {
	if f.flow > 0 || !hasColon(n) || !isExplicitKey(n.Key) {
		return nil, false, false, false
	}
	explicit := n.Key.(*ast.MappingKeyNode)
	var last *token.Token
	key, followed, anchored, tagged := explicit.Value, false, false, false
	for s == nil {
		switch k := key.(type) {
		case *ast.AnchorNode:
			anchored = true
			key = k.Value
		case *ast.TagNode:
			tagged = tagged || !stringTag(k)
			key = k.Value
		case *ast.AliasNode:
			if followed || f.anchorNodeMap == nil {
				return nil, false, false, false
			}
			followed = true
			last = k.Start
			key = f.anchorNodeMap[f.aliasKey(k)]
		case *ast.StringNode:
			s = k
		default:
			return nil, false, false, false
		}
	}
	kept = tagged || anchored && f.anchorNodeMap == nil
	if s.Token == nil || (s.Token.Type != token.SingleQuoteType && s.Token.Type != token.DoubleQuoteType) {
		return nil, false, false, false
	}
	if last == nil {
		last = s.Token
	}
	inKey := false
	for tk := explicit.Start.Next; tk != n.Start; tk = tk.Next {
		if tk == nil {
			return nil, false, false, false
		}
		inKey = inKey || tk == last
		commented = commented || inKey && tk.Type == token.CommentType
	}
	if !inKey {
		return nil, false, false, false
	}
	return s, kept, commented, f.continuedValue(n.Value)
}

// quotedTextBeforeContinuedValue reports whether text holds a quoted scalar
// without a comment after it and continuedValue reports the value of n. The
// argument text is the text of the explicit key of n, a pair of a block
// mapping. Tags, anchors, and comments can stand between the `?` and the
// scalar. niceyaml: go-yaml refuses such a pair, as
// quotedKeyBeforeContinuedValue describes. The formatter can write the
// quotes for a key that the document does not quote, as in
// "? !!binary \"\"" for "? !!binary" and for an alias of it, and as in
// "? !!str \"12\"" for "? !!str *x" with "x: &x 12". It also writes them
// for a block scalar, as in "? \"a\"" for "? |-\n  a".
// quotedKeyBeforeContinuedValue does not report these keys. An empty
// comment after the scalar lets go-yaml read the pair, as in
// "? !!binary \"\" #\n: |".
func (f *Formatter) quotedTextBeforeContinuedValue(n *ast.MappingValueNode, text string) bool {
	if f.flow > 0 || !hasColon(n) || !isExplicitKey(n.Key) || !f.continuedValue(n.Value) {
		return false
	}
	_, text, ok := strings.Cut(text, "?")
	if !ok {
		return false
	}
	quoted := false
	tks := yamlscan.Tokenize(strings.TrimLeft(text, " \t"))
	for i := 0; i < len(tks); i++ {
		switch tks[i].Type {
		case token.CommentType, token.TagType:
			if quoted {
				return false
			}
		case token.AnchorType:
			// The name of an anchor follows its "&".
			i++
		case token.SingleQuoteType, token.DoubleQuoteType:
			quoted = true
		default:
			return false
		}
	}
	return quoted
}

// commentAfterKey returns key, the text of an explicit key whose colon
// starts a later line, with an empty comment after the node of the key,
// as in "? !!int '1' #\n". It returns key when its text does not hold a
// line break after the node.
func commentAfterKey(key string) string {
	trimmed := strings.TrimRight(key, " \t\r\n")
	if !strings.ContainsAny(key[len(trimmed):], "\r\n") {
		return key
	}
	return trimmed + " #" + key[len(trimmed):]
}

// implicitQuotedKey returns key, the text of an explicit key that
// quotedKeyBeforeContinuedValue reports, as the implicit key s. It keeps the
// blanks and the line breaks before the `?`. The scalar s takes the place of
// the `?` and of the props of the key. So an alias key writes the quoted
// scalar of its anchor. Go-yaml refuses an implicit key on more than one
// line, so a quoted scalar on several lines becomes a double-quoted scalar
// on one line. Each comment between the `?` and the key moves above the key,
// at the column of the `?`. That holds for a comment after the `?` and for a
// comment after the props, so "? # c\n  !!str # d\n  \"a\"" gives
// "# c\n# d\n\"a\"". indent holds the blanks of that column.
//
// implicitQuotedKey reports false when a comment follows the start of the
// key node, as in "? &k \"a\"\n  # c". The text then keeps the explicit
// key, because the implicit key leaves out that comment.
func implicitQuotedKey(key string, s *ast.StringNode, indent string) (string, bool) {
	i := strings.Index(key, "?")
	if i < 0 {
		return key, false
	}
	text := strings.TrimSpace(s.Token.Origin)
	if strings.ContainsAny(text, "\r\n") {
		text = strconv.Quote(s.Value)
	}
	lineBreak := "\n"
	if strings.Contains(key[i:], "\r\n") {
		lineBreak = "\r\n"
	}
	var above strings.Builder
	tks := yamlscan.Tokenize(strings.TrimLeft(key[i+1:], " \t"))
	j := 0
	for ; j < len(tks); j++ {
		tk := tks[j]
		switch tk.Type {
		case token.CommentType:
			above.WriteString(strings.TrimSpace(tk.Origin) + lineBreak + indent)
			continue
		case token.TagType:
			continue
		case token.AnchorType:
			// The name of an anchor follows its "&".
			j++
			continue
		}
		break
	}
	if j >= len(tks) {
		return key, false
	}
	for _, tk := range tks[j:] {
		if tk.Type == token.CommentType {
			return key, false
		}
	}
	return key[:i] + above.String() + text, true
}

// implicitMergeKey returns key, the text of the explicit key of n, a pair
// of a block mapping, as an implicit key. It does so when the node of
// that key is a merge key, as in "? <<\n: {a: 1}", "? &m <<\n: {a: 1}",
// or "? ! <<\n: {a: 1}". niceyaml: the scanner reads such a "<<" as a
// merge key. Go-yaml reads a "<<" as a merge key only when the colon
// follows it on its line. So it reads the explicit key as the string key
// "<<". ParseBytes reads the key as a merge key, as the scanner does. The
// implicit key "<<: {a: 1}" reads as a merge in each parse.
//
// The text keeps the blanks and the line breaks before the `?`. The props of
// the key and the "<<" take the place of the `?`, on one line. Each comment
// between the `?` and the colon moves above the key, at the column of the
// `?`, so "? # c\n  &m <<\n# d\n: {a: 1}" gives "# c\n# d\n&m <<". The
// caller writes the colon and the value after the key.
//
// An implicit key cannot take a block collection that starts on the line
// of its colon, as in "? <<\n: a: 1\n  b: 2". The caller moves such a
// value to the next line with compactValueBelow. An alias key and a "<<"
// under a local tag read as a string, so they keep their explicit key.
//
// In a flow collection, the key keeps its `?`, and the props of the key
// and the "<<" stand on one line. The colon follows the "<<" on its line,
// as in "{? <<: {a: 1}}". Each comment between the `?` and the colon
// moves after the `?`, each on a line of its own, at the indent of the
// line of the colon. So "{? <<\n  # c\n  : {a: 1}}" gives
// "{? # c\n  <<: {a: 1}}".
func (f *Formatter) implicitMergeKey(n *ast.MappingValueNode, key string) (string, bool) {
	if !explicitMergeKey(n) {
		return key, false
	}
	i := strings.Index(key, "?")
	if i < 0 {
		return key, false
	}
	comments, props, ok := mergeKeyParts(key[i+1:])
	if !ok {
		return key, false
	}
	lineBreak := "\n"
	if strings.Contains(key[i:], "\r\n") {
		lineBreak = "\r\n"
	}
	text := strings.Join(append(props, "<<"), " ")
	if f.flow > 0 {
		if len(comments) == 0 {
			return key[:i] + "? " + text, true
		}
		indent := leadingBlanks(key[strings.LastIndexAny(key, "\r\n")+1:])
		var below strings.Builder
		for _, c := range comments {
			below.WriteString(c + lineBreak + indent)
		}
		return key[:i] + "? " + below.String() + text, true
	}
	indent := strings.Repeat(" ", n.Key.GetToken().Position.Column-1)
	var above strings.Builder
	for _, c := range comments {
		above.WriteString(c + lineBreak + indent)
	}
	return key[:i] + above.String() + text, true
}

// explicitMergeKey reports whether the key of n, a pair with a colon, is a
// merge key under a `?`, as in "? &m <<\n: {a: 1}".
func explicitMergeKey(n *ast.MappingValueNode) bool {
	if !hasColon(n) || !isExplicitKey(n.Key) {
		return false
	}
	_, ok := nodeUnderProps(n.Key.(*ast.MappingKeyNode).Value).(*ast.MergeKeyNode)
	return ok
}

// mergeKeyParts splits text, the text of an explicit key after its `?`,
// into its comments and the props of its "<<". It reports false when text
// holds anything else, or when no "<<" follows the props.
func mergeKeyParts(text string) (comments, props []string, ok bool) {
	merge := false
	tks := yamlscan.Tokenize(text)
	for j := 0; j < len(tks); j++ {
		tk := tks[j]
		switch {
		case tk.Type == token.CommentType:
			comments = append(comments, strings.TrimSpace(tk.Origin))
		case tk.Type == token.TagType && !merge:
			props = append(props, strings.TrimSpace(tk.Origin))
		case tk.Type == token.AnchorType && !merge && j+1 < len(tks):
			// The name of an anchor follows its "&".
			j++
			props = append(props, "&"+strings.TrimSpace(tks[j].Origin))
		case tk.Value == "<<" && !merge:
			merge = true
		default:
			return nil, nil, false
		}
	}
	return comments, props, merge
}

// compactValueBelow returns value, the text after the colon of n, with
// the collection of n on a line of its own when compactBlockValue reports
// n. The props of the value remain after the colon. The props of the first
// key of the collection move with the key. A line break and the indent of
// the column of the collection in the document take the place of the
// blanks before the collection. So ": a: 1\n  b: 2" gives
// ":\n  a: 1\n  b: 2", and ": !!str a: 1" gives ":\n  !!str a: 1". It
// returns value unchanged otherwise, also when the collection already
// starts a line of its own in value, as in ": !!map\n  a: 1", which
// collectionTagBeforeKey describes.
func (f *Formatter) compactValueBelow(n *ast.MappingValueNode, value string) string {
	if !compactBlockValue(n) {
		return value
	}
	start := getFirstToken(nodeUnderProps(n.Value))
	props := 0
	for v := n.Value; v != nodeUnderProps(v); {
		switch vv := v.(type) {
		case *ast.AnchorNode:
			props++
			v = vv.Value
		case *ast.TagNode:
			props++
			v = vv.Value
		}
	}
	text := strings.TrimLeft(value, " \t")
	head := ""
	for range props {
		k := strings.IndexAny(text, " \t\r\n")
		if k < 0 {
			return value
		}
		head += " " + text[:k]
		text = strings.TrimLeft(text[k:], " \t")
	}
	if strings.HasPrefix(text, "\n") || strings.HasPrefix(text, "\r") {
		return value
	}
	return head + f.lineBreakAfter(start, "") + strings.Repeat(" ", start.Position.Column-1) + text
}

// compactBlockValue reports whether the value of n, past its props, is a
// block mapping or a block sequence that starts on the line of the colon
// of n, as in "? a\n: b: 1".
func compactBlockValue(n *ast.MappingValueNode) bool {
	value := nodeUnderProps(n.Value)
	switch v := value.(type) {
	case *ast.MappingNode:
		if v.IsFlowStyle {
			return false
		}
	case *ast.SequenceNode:
		if v.IsFlowStyle {
			return false
		}
	case *ast.MappingValueNode:
	default:
		return false
	}
	start := getFirstToken(value)
	return start != nil && start.Position != nil && n.Start.Position != nil &&
		start.Position.Line == n.Start.Position.Line
}

// colonText returns the text of the colon of n without the text after the
// ":". That text is ":", unless the key of n is a tag whose line holds the
// colon. The key under the `?` of an explicit key counts too. The scanner
// gives the blanks between such a tag and its colon to the colon token.
// Go-yaml reads a tag through a ":" that touches it, as in "!!str: 1".
// So colonText writes a space for each of those blanks before the ":".
// It writes a tab as a space, because go-yaml reads a tab after a tag
// into the tag. After a key that bareTagKeyBeforeColon reports, the text
// is ":", because the colon starts its own line at the column of the `?`.
//
// Outside a flow collection, an anchor can stand before a tag that
// bareNullTag reports, as in "? &x !t  : 1". In a flow collection, the
// formatter writes "null" in place of the tag of such a key.
func (f *Formatter) colonText(n *ast.MappingValueNode) string {
	var key ast.Node = n.Key
	if k, ok := key.(*ast.MappingKeyNode); ok {
		key = k.Value
	}
	if anchor, ok := key.(*ast.AnchorNode); ok && f.flow == 0 {
		if tag, ok := anchor.Value.(*ast.TagNode); ok && bareNullTag(tag) {
			key = tag
		}
	}
	tag, ok := key.(*ast.TagNode)
	if !ok || !hasColon(n) || tag.Start.Position.Line != n.Start.Position.Line || f.bareTagKeyBeforeColon(tag) {
		return ":"
	}
	lead, _, _ := strings.Cut(n.Start.Origin, ":")
	return strings.Repeat(" ", len(lead)) + ":"
}

// colonTail returns the text after the ":" of the colon of n when that
// text holds a line break, and "" otherwise. When blanks follow the colon,
// or when a line of blanks alone follows its line, the colon token holds
// more than the ":". It then holds the spaces and the tabs after the colon,
// the line break that ends its line, and the lines of blanks alone that
// follow. The token after the colon then holds only the indent of its own
// line. The formatter writes the colon as ":", so the value or the next
// entry needs that text to start its own line. The formatter writes the tail
// after the "null" of an implicit null, so the "null" follows the colon on
// its line.
//
// The tail is "" when the pair has no colon. The last token of a flow
// key that the document writes without a colon can hold a ":" and a
// line break, as in `{"a:\n  b"}`.
func (f *Formatter) colonTail(n *ast.MappingValueNode) string {
	if !hasColon(n) {
		return ""
	}
	text := f.textOf(n.Start)
	if f.existsComment {
		text = lineBlanks(n.Start)
	}
	i := strings.LastIndex(text, ":")
	if i < 0 || !strings.ContainsAny(text[i+1:], "\r\n") {
		return ""
	}
	return text[i+1:]
}

// keyComment returns the comment of key, an explicit key, or else the
// comment of the first tag, anchor, or node under the `?` that holds one.
// The parser puts the line comment of a key that holds only a tag on the
// tag. It puts the line comment of a key that holds a tag and an anchor
// without content after it on the name of the anchor, as in
// "? !!str &x # c", so keyComment reads that name before the node under
// the anchor. The parser keeps the line comment of a node below comment
// lines after those lines, in one group, as in "[? &x\n  # c\n  a # d\n]".
// keyComment then returns only the comments on the line of the node or
// after it.
func keyComment(key ast.Node) *ast.CommentGroupNode {
	for key != nil {
		if g := key.GetComment(); g != nil && len(g.Comments) > 0 {
			return lineGroup(g, key.GetToken())
		}
		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.TagNode:
			key = k.Value
		case *ast.AnchorNode:
			if k.Name != nil {
				if g := k.Name.GetComment(); g != nil && len(g.Comments) > 0 {
					return g
				}
			}
			key = k.Value
		default:
			return nil
		}
	}
	return nil
}

// lineGroup returns the comments of g on the line of tk or after it, when
// g starts on a line above tk and holds such comments. It returns g
// otherwise.
func lineGroup(g *ast.CommentGroupNode, tk *token.Token) *ast.CommentGroupNode {
	if tk == nil || tk.Position == nil {
		return g
	}
	for i, cm := range g.Comments {
		if cm != nil && cm.Token != nil && cm.Token.Position.Line >= tk.Position.Line {
			if i == 0 {
				return g
			}
			return commentGroup(g.Comments[i:])
		}
	}
	return g
}

// commentText returns the text of the comments of g from their tokens.
// It leaves the state of the formatter unchanged. formatCommentGroup
// clears the mark that the text of an alias ended its line.
func commentText(g *ast.CommentGroupNode) string {
	if g == nil {
		return ""
	}
	var text string
	for _, cm := range g.Comments {
		if cm != nil && cm.Token != nil {
			text += lineBlanks(cm.Token)
		}
	}
	return text
}

// formatAfterColon writes comment, the comment after the colon of a pair,
// and value, the value of the pair. The parser gives the comment after the
// colon of an explicit key to the key, and it gives an implicit null the
// text " null". That text follows the comment, so it starts the next line
// and joins the next entry. When value is an implicit null, the formatter
// writes "null" before the comment instead. The text of an implicit key
// with a comment after its colon has the same layout.
//
// The text of an implicit key in a flow mapping that the document writes
// without a colon has the same layout too. A plain key keeps the space
// before the "#" of its line comment in its own text. So the formatter
// writes a space between "null" and a comment that starts with its "#".
// The parser copies the comment of such a key onto the null, so the
// formatter leaves out the comment of the null. A null after a colon
// does not hold a comment.
func (f *Formatter) formatAfterColon(comment string, value ast.Node) string {
	if null, ok := value.(*ast.NullNode); ok && comment != "" && isImplicitNull(null) {
		if strings.HasPrefix(comment, "#") {
			comment = " " + comment
		}
		return " null" + comment
	}
	return comment + f.formatNode(value)
}

// formatNullKeyWithColon writes key, the explicit key of n that nullKey
// reports, and a colon after it. It returns the comment after the colon
// apart. In a block mapping, the document writes that colon. In a flow
// collection, the formatter writes a colon after every key. The formatter
// writes the text of the key as formatNullKey does. The colon takes a line
// of its own at the column of the `?`. The scanner of
// internal/yamlscan gives the line breaks before the colon to the text of
// the colon, so the text of a `?` alone does not hold them. A colon on the
// line of the `?` reads as part of the key, so the text "?: 1" reads as
// the key "?". The parser also refuses a colon on the line of a local tag.
// A comment on the line of the `?` remains on the line of the key, and a
// comment after the colon remains after the colon. The parser gives the key
// the comment after the colon, or else the comment of the line of the `?`.
// A null after a `?` alone then does not hold a comment, so the formatter takes
// the comment of the line of the `?` from the token after the `?`.
//
// The comment lines in above stand between the key and the colon, and
// formatNullKeyWithColon writes them as formatAboveColon does.
//
// A key that ends with `""` right before the colon of a continued value
// takes an empty comment, as in "? !!binary \"\" #\n: |", because
// quotedTextBeforeContinuedValue reports it.
//
// In a flow collection, a key without a colon can end its line with a
// line comment. When the text of the key does not end with a tag, the colon
// then follows the key on its line, and formatNullKeyWithColon returns the
// comment as the text after the colon. The caller writes the null value
// before that comment.
func (f *Formatter) formatNullKeyWithColon(
	n *ast.MappingValueNode,
	key *ast.MappingKeyNode,
	above []*ast.CommentNode,
) (string, string) {
	text, comment := f.formatNullKey(key)
	var after string
	if g := key.Comment; g != nil && len(g.Comments) > 0 &&
		(g.Comments[0].Token.Position.Line > key.Start.Position.Line ||
			hasColon(n) && g.Comments[0].Token.Position.Line >= n.Start.Position.Line) {
		after = comment
		if !hasColon(n) {
			// niceyaml: a key without a colon also holds the line comment
			// of its last tag or anchor when the "?" stands on a line
			// above, as in "[? &x\n    !!int # c\n  ]". The formatter
			// leaves that comment out of the comments of the properties,
			// so the text holds it once.
			f.move(g.Comments)
			defer f.unmove(g.Comments)
		}
		_, comment = f.formatNullProps(key.Value)
		if tk := key.Start.Next; comment == "" && !isProperty(key.Value) && f.existsComment && tk != nil &&
			tk.Type == token.CommentType && tk.Position.Line == key.Start.Position.Line {
			comment = lineBlanks(tk)
		}
		if comment == "" && !hasColon(n) {
			comment, after = after, ""
		}
	}
	trimmed := strings.TrimRight(text, " \t\r\n")
	breaks := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return r
		}
		return -1
	}, text[len(trimmed):])
	if breaks == "" {
		breaks = f.lineBreakAfter(cmp.Or(keyEnd(key), key.Start), text+comment)
	}
	if fields := strings.Fields(trimmed); comment != "" && after == "" && !hasColon(n) && isImplicitNull(n.Value) &&
		len(fields) > 0 && !strings.HasPrefix(fields[len(fields)-1], "!") {
		// niceyaml: in a flow collection, the line comment of a key
		// without a colon follows the colon and the null on the line of
		// the key, as in "[{? &x null: null # c\n  }]", as it does for
		// a key with a node. The parser refuses a colon on the line of
		// a key that ends with a tag, as in "[{? !t : null}]", so such a
		// key keeps the colon on the line after the comment.
		return trimmed + ":", strings.TrimLeft(comment, " \t")
	}
	if comment != "" {
		trimmed += " " + strings.Trim(comment, " \t\r\n")
	} else if len(above) == 0 && f.quotedTextBeforeContinuedValue(n, trimmed) {
		trimmed += " #"
	}
	if len(above) > 0 {
		return f.formatAboveColon(trimmed, above, n.Start) + ":", after
	}
	return trimmed + breaks + strings.Repeat(" ", key.Start.Position.Column-1) + ":", after
}

// formatAboveColon writes text, the text of a key, and the comment lines
// in above after it. The comment lines stand between the key and colon,
// the token of its colon. Each comment takes a line of its own at its
// column. The text keeps the blank lines between the comments and before the
// colon. The text ends with the indent of the colon line, which starts the line
// after the comments.
//
// The text of the key can end with the line break of its line, and the
// text of the first comment can start with that same line break. The
// formatter writes that line break once.
//
// Each line break that the formatter adds is a CRLF when the origins of the
// comments hold one, as lineBreakIn returns it.
func (f *Formatter) formatAboveColon(text string, above []*ast.CommentNode, colon *token.Token) string {
	text = strings.TrimRight(text, " \t")
	breaks := lineBreaks(text[len(strings.TrimRight(text, "\r\n")):])
	var origins strings.Builder
	for _, cm := range above {
		origins.WriteString(cm.Token.Origin)
	}
	lineBreak := lineBreakIn(origins.String())
	line := 0
	for i, cm := range above {
		tk := cm.Token
		body := strings.Trim(tk.Origin, " \t\r\n")
		var gap int
		if i == 0 {
			lead := tk.Origin[:len(tk.Origin)-len(strings.TrimLeft(tk.Origin, " \t\r\n"))]
			gap = max(lineBreaks(lead)-breaks, 0)
			if breaks+gap == 0 {
				gap = 1
			}
		} else {
			gap = max(tk.Position.Line-line, 1)
		}
		text += f.capCommentIndent(f.afterAlias(strings.Repeat(lineBreak, gap) +
			strings.Repeat(" ", tk.Position.Column-1) + body))
		line = tk.Position.Line
	}
	return text + strings.Repeat(lineBreak, max(colon.Position.Line-line, 1)) +
		strings.Repeat(" ", colon.Position.Column-1)
}

// droppedLineComment returns the last token of the value of n and the
// comment after that token on its line, when no node that the formatter
// writes holds that comment. The value is a scalar, the header of a block
// scalar, or a flow collection, under any anchor or tag. The parser keeps
// the line comment of such a value after a head comment from the lines
// above the colon of n, as in "? a\n# c\n: b # v", or from the lines
// between the colon and the value, as in "k:\n  # c\n  b # v". It keeps
// the comment on the last line of a value that spans lines too, as in
// "k:\n  # c\n  a\n  b # v". It drops the line comment on the header line
// of a block scalar below such a head comment, as in
// "k:\n  # c\n  | # v\n  b". droppedLineComment returns nil otherwise.
func (f *Formatter) droppedLineComment(n *ast.MappingValueNode) (*token.Token, *token.Token) {
	end := lastValueToken(n.Value)
	cm := f.unheldLineComment(end)
	if cm == nil {
		return nil, nil
	}
	return end, cm
}

// commentAboveValue reports whether the value of n holds a comment that
// comes before the last token of the value. The parser gives the comment
// lines between the colon of n and the value to the value as its head
// comment. commentAboveValue reports false for a pair of a flow
// sequence, because formatFlowSequenceEntry writes the line comment of
// the value.
func (f *Formatter) commentAboveValue(n *ast.MappingValueNode) bool {
	end := lastValueToken(n.Value)
	return end != nil && !f.inFlowSequence(n.Start) && len(f.commentsBefore(n.Value, end, false)) > 0
}

// unheldLineComment returns the comment after end on the line of end, when
// no node that the formatter writes holds that comment. It returns nil
// otherwise, and when end is nil.
func (f *Formatter) unheldLineComment(end *token.Token) *token.Token {
	if end == nil || end.Next == nil || end.Next.Type != token.CommentType {
		return nil
	}
	cm := end.Next
	if startsBelow(cm, end) || f.held[cm] {
		return nil
	}
	return cm
}

// hold adds to the held comments of f each comment token that a node of n
// holds.
func (f *Formatter) hold(n ast.Node) {
	if n == nil {
		return
	}
	ast.Walk(holdVisitor{f: f}, n)
}

// holdGroup adds to the held comments of f each comment token of g.
func (f *Formatter) holdGroup(g *ast.CommentGroupNode) {
	if g == nil {
		return
	}
	for _, c := range g.Comments {
		if c == nil || c.Token == nil {
			continue
		}
		if f.held == nil {
			f.held = make(map[*token.Token]bool)
		}
		f.held[c.Token] = true
	}
}

// holdVisitor is an [ast.Visitor] that adds each comment of the nodes that
// it visits to the held comments of f. [ast.Walk] skips the foot comments
// and the comments of sequence entries, so the visitor adds those itself.
type holdVisitor struct {
	f *Formatter
}

// Visit adds the comments that n holds to the held comments of v.f.
func (v holdVisitor) Visit(n ast.Node) ast.Visitor {
	switch nn := n.(type) {
	case *ast.CommentGroupNode:
		v.f.holdGroup(nn)
	case *ast.MappingNode:
		// A walk of a flow collection alone does not reach the comments
		// that the parser moved off it either.
		v.f.holdGroup(yamlparse.ValueComment(nn))
		v.f.holdGroup(nn.FootComment)
	case *ast.MappingValueNode:
		v.f.holdGroup(nn.FootComment)
	case *ast.NullNode, *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.StringNode,
		*ast.InfinityNode, *ast.NanNode, *ast.LiteralNode:
		// A walk of a scalar alone does not reach the comments that the
		// parser moved off the scalar to the foot comment of its pair.
		v.f.holdGroup(yamlparse.ValueComment(nn))
	case *ast.SequenceNode:
		v.f.holdGroup(yamlparse.ValueComment(nn))
		v.f.holdGroup(nn.FootComment)
		for _, g := range nn.ValueHeadComments {
			v.f.holdGroup(g)
		}
		for _, e := range nn.Entries {
			if e != nil {
				v.f.holdGroup(e.HeadComment)
				v.f.holdGroup(e.LineComment)
			}
		}
	}
	return v
}

// lastValueToken returns the last token of n, a scalar or a flow
// collection, or the header of n, a block scalar. It looks through the
// anchors and the tags of n. It returns nil for any other node.
func lastValueToken(n ast.Node) *token.Token {
	switch nn := n.(type) {
	case *ast.NullNode:
		return nn.Token
	case *ast.BoolNode:
		return nn.Token
	case *ast.IntegerNode:
		return nn.Token
	case *ast.FloatNode:
		return nn.Token
	case *ast.StringNode:
		return nn.Token
	case *ast.InfinityNode:
		return nn.Token
	case *ast.NanNode:
		return nn.Token
	case *ast.LiteralNode:
		return nn.Start
	case *ast.SequenceNode:
		if nn.IsFlowStyle {
			return nn.End
		}
	case *ast.MappingNode:
		if nn.IsFlowStyle {
			return nn.End
		}
	case *ast.AnchorNode:
		return lastValueToken(nn.Value)
	case *ast.TagNode:
		return lastValueToken(nn.Value)
	}
	return nil
}

// lineBreaks counts the line breaks in text. A CRLF counts as one.
func lineBreaks(text string) int {
	return strings.Count(normalizeNewLineChars(text), "\n")
}

// lineBreakIn returns the line break that the formatter adds beside text.
// That is a CRLF when text holds one, and "\n" otherwise.
func lineBreakIn(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// anchoredNull reports whether n, a node that nullKey reports, holds an
// anchor.
func anchoredNull(n ast.Node) bool {
	for {
		switch k := n.(type) {
		case *ast.TagNode:
			n = k.Value
		case *ast.AnchorNode:
			return true
		default:
			return false
		}
	}
}

// nullBelowAnchors reports whether n, after the anchors that it holds, is
// a null that the document leaves out.
func nullBelowAnchors(n ast.Node) bool {
	for {
		a, ok := n.(*ast.AnchorNode)
		if !ok {
			return isImplicitNull(n)
		}
		n = a.Value
	}
}

// tagOverNull reports whether n, an anchor, holds a tag whose node,
// after the anchors that it holds, is a null that the document leaves
// out.
func tagOverNull(n *ast.AnchorNode) bool {
	tag, ok := n.Value.(*ast.TagNode)
	return ok && nullBelowAnchors(tag.Value)
}

// customStringNull reports whether n, a node that nullKey reports, holds
// a tag that customStringTag reports.
func customStringNull(n ast.Node) bool {
	for {
		switch k := n.(type) {
		case *ast.TagNode:
			if customStringTag(k) {
				return true
			}
			n = k.Value
		case *ast.AnchorNode:
			n = k.Value
		default:
			return false
		}
	}
}

// customNullText returns the text of node, the node that an alias reads.
// It returns false unless node is an implicit null under a tag that
// customStringTag reports. The text is `""`, after the tag when groupedTag
// reports the tag, as in "!<tag:x,2000:int> \"\"". So "!!seq &x" gives `""`.
// The text leaves out the anchors and the comments of node.
func (f *Formatter) customNullText(node ast.Node) (string, bool) {
	if !nullKey(node) || !customStringNull(node) {
		return "", false
	}
	text := `""`
	for {
		switch k := node.(type) {
		case *ast.TagNode:
			if customStringTag(k) && groupedTag(k) {
				text = f.tagValue(k.Start) + ` ""`
			}
			node = k.Value
			continue
		case *ast.AnchorNode:
			node = k.Value
			continue
		}
		break
	}
	return text, true
}

// customStringTag reports whether tag is a "!!" tag under a "%TAG !!"
// directive with a custom prefix. The text holds such a tag in its verbatim
// form, such as "!<tag:x,2000:int>" for "!!int". The decoder reads a null
// under such a tag as an empty string. Go-yaml reads a tag without content
// as a null. So the formatter writes `""` after the tag of such a null key,
// as in "? !<tag:x,2000:int> \"\"\n: 1". It writes an anchor of the key
// before the tag.
func customStringTag(tag *ast.TagNode) bool {
	return tag.Directive != nil && !yamlscan.CoreDirective(tag)
}

// spelledStringTag reports whether tag is a tag that stringTag reports in
// a spelling other than "!!str", such as "!<tag:yaml.org,2002:str>" or
// "!e!str" under "%TAG !e! tag:yaml.org,2002:". The decoder reads such a
// tag without content as an empty string. Go-yaml reads it without
// content as a null, so it reads "? !<tag:yaml.org,2002:str>\n: 1" with
// the key null. It reads "!!str" without content as "". The spelling is
// that of the text that the formatter writes for the tag, as tagValue
// returns it, so a "!!str" that tagText writes in verbatim form counts
// too. Outside a flow collection, tagValue writes a verbatim str tag as
// "!!str". It keeps an "!e!str" whose %TAG directive tagText does not know.
func (f *Formatter) spelledStringTag(tag *ast.TagNode) bool {
	return stringTag(tag) && !customStringTag(tag) &&
		token.ReservedTagKeyword(f.tagValue(tag.Start)) != token.StringTag
}

// spelledStringDefault reports whether n is a tag inside a flow
// collection that spelledStringTag reports over the value that tagDefault
// reports, after the anchors that n holds, as in
// "[!<tag:yaml.org,2002:str>]" or "[!<tag:yaml.org,2002:str> &x]". The
// parser gives such a tag that value inside a flow collection. Go-yaml's
// scanner ends a tag at a "," there, also inside the "<>" of a verbatim
// tag, so it refuses the text "[!<tag:yaml.org,2002:str> \"\"]". The
// formatter writes `""` without the tag, and it keeps the anchors. Outside a
// flow collection, go-yaml reads that text, so the formatter keeps the tag
// there. The formatter leaves out the tag of an explicit key in a flow
// sequence too, as in "[{? \"\" : null}]", because the text writes each pair
// of a flow sequence in braces.
func (f *Formatter) spelledStringDefault(n *ast.TagNode) bool {
	if f.flow == 0 || !f.spelledStringTag(n) {
		return false
	}
	value := n.Value
	for {
		anchor, ok := value.(*ast.AnchorNode)
		if !ok {
			break
		}
		value = anchor.Value
	}
	_, ok := tagDefault(value)
	return ok
}

// stringNull reports whether n, a node that nullKey reports, holds a tag
// that stringTag reports, as in "&x !<tag:yaml.org,2002:str>". The
// decoder reads the null under such a tag as "".
func stringNull(n ast.Node) bool {
	return nullTag(n, stringTag) != nil
}

// nullTag returns the first tag of n, a node that nullKey reports, that
// match reports, or nil when n does not hold one.
func nullTag(n ast.Node, match func(*ast.TagNode) bool) *ast.TagNode {
	for {
		switch k := n.(type) {
		case *ast.TagNode:
			if match(k) {
				return k
			}
			n = k.Value
		case *ast.AnchorNode:
			n = k.Value
		default:
			return nil
		}
	}
}

// binaryTag reports whether tag is "!!binary", in any of its spellings,
// such as "!<tag:yaml.org,2002:binary>". The decoder reads such a tag
// without content as empty bytes.
func binaryTag(tag *ast.TagNode) bool {
	return !customStringTag(tag) && yamlscan.NodeTag(tag) == token.BinaryTag
}

// nullText returns the text that the formatter writes after the anchors
// of n, a node that nullKey reports, in place of its tags. The text is
// that of tagNullText for a tag of n that typedNullTag reports, and
// "null" otherwise.
func (f *Formatter) nullText(n ast.Node) string {
	if tag := nullTag(n, typedNullTag); tag != nil {
		return f.tagNullText(tag)
	}
	return "null"
}

// typedNullTag reports whether tag is a tag under which the decoder reads
// a null as another value, as emptyNullTag and binaryTag report.
func typedNullTag(tag *ast.TagNode) bool {
	return emptyNullTag(tag) || binaryTag(tag)
}

// tagNullText returns the text that the formatter writes for tag without
// content, in the place of the tag. The text is `""` for a tag that
// emptyNullTag reports. It is the tag with `""` after it for a tag that
// binaryTag reports, as in "!!binary \"\"", because only the tag makes the
// scalar binary data. Go-yaml refuses that tag without a scalar. For any
// other tag, the text is "null". Go-yaml reads each text as the decoder
// reads the null under tag.
func (f *Formatter) tagNullText(tag *ast.TagNode) string {
	switch {
	case emptyNullTag(tag):
		return `""`
	case binaryTag(tag):
		return f.tagValue(tag.Start) + ` ""`
	}
	return "null"
}

// replacedNull reports whether n, a node that nullKey reports, holds a
// tag that takes the text of nullText in its place. That holds for a node
// with a tag that binaryTag reports. niceyaml: go-yaml refuses a binary tag
// without a scalar, as in "? !!binary\n: 1" and "a: !!binary". The caller
// can also hand in the tag of an implicit null in another place, such as
// the tag of "a: !!binary". So the formatter writes
// "? !!binary \"\"\n: 1", which both read with the empty bytes. The formatter
// writes an anchor that stands before or after the tag before that text, as in
// "? &x !!binary \"\"".
func replacedNull(n ast.Node) bool {
	return nullTag(n, binaryTag) != nil
}

// nullAlias returns the text of node, the node that an alias reads. It
// returns false unless node is an implicit null that replacedNull or
// stringNull reports. The text is that of nullText. It leaves out the
// anchors and the comments of node, and each tag of node except the binary
// tag that nullText writes, as in "!!binary \"\"". Go-yaml reads a tag that
// stringTag reports in a spelling other than "!!str" without content as a
// null, but the decoder reads the null under it as "". So an alias of such a
// node writes `""` in place of the tag.
func (f *Formatter) nullAlias(node ast.Node) (string, bool) {
	if !nullKey(node) || !replacedNull(node) && !stringNull(node) {
		return "", false
	}
	return f.nullText(node), true
}

// customStringText returns the text that the formatter writes for tag, a
// tag that customStringTag reports, without a node under it. The text
// holds the tag with `""` after it, as in "!<tag:x,2000:int> \"\"", which
// go-yaml reads as "", as the decoder reads the null under the tag. For a
// tag that groupedTag does not report, such as "!!seq", the text holds `""`
// alone, which reads the same.
func (f *Formatter) customStringText(tag *ast.TagNode) string {
	if groupedTag(tag) {
		return f.tagValue(tag.Start) + ` ""`
	}
	return `""`
}

// blockNullText returns the text that the formatter writes for a tag
// without content before the next entry of a block collection. The
// argument tag is the text of the tag, and binaryTag does not report the
// tag. The value "null" follows a secondary scalar tag, as in
// "!!null null". Go-yaml reads a scalar under a custom tag as a string,
// and it refuses a scalar under "!!map". So the text is "null" for each
// other tag.
func blockNullText(tag string) string {
	if secondaryScalarTag(tag) {
		return tag + " null"
	}
	return "null"
}

// groupedTag reports whether the text keeps tag, a tag that
// customStringTag reports, before the `""` that it writes for a null. It
// keeps only a tag with the name of a secondary scalar tag, such as "!!int"
// or "!!str". The decoder and go-yaml read the `""` alone as they read it
// after any other tag, such as "!!seq".
func groupedTag(tag *ast.TagNode) bool {
	return secondaryScalarTag(tag.Start.Value)
}

// secondaryScalarTag reports whether value, the text of a tag, is the
// shorthand of a secondary scalar tag, such as "!!int" or "!!null".
func secondaryScalarTag(value string) bool {
	switch token.ReservedTagKeyword(value) {
	case token.IntegerTag, token.FloatTag, token.StringTag, token.BinaryTag,
		token.TimestampTag, token.BooleanTag, token.NullTag:
		return true
	}
	return false
}

// inFlowCollection reports whether tk stands inside a flow collection of
// the document, as flowEnd finds it.
func (f *Formatter) inFlowCollection(tk *token.Token) bool {
	return f.flowEnd(tk) != nil
}

// inFlowSequence reports whether the innermost flow collection that holds
// tk, as flowEnd finds it, is a flow sequence.
func (f *Formatter) inFlowSequence(tk *token.Token) bool {
	end := f.flowEnd(tk)
	return end != nil && end.Type == token.SequenceEndType
}

// endsFlowSequenceEntry reports whether tk is the last token of an entry
// of a flow sequence. The token after tk, as tokenAfter finds it, is then
// the "]" of the sequence or a "," in the sequence, as inFlowSequence
// finds it. Such a tk can close a flow collection of its own, as the "}"
// of "[{k: 1}]" does.
func (f *Formatter) endsFlowSequenceEntry(tk *token.Token) bool {
	next := tokenAfter(tk)
	if next == nil {
		return false
	}
	return next.Type == token.SequenceEndType || next.Type == token.CollectEntryType && f.inFlowSequence(next)
}

// flowEnd returns the token that closes the innermost flow collection of
// the document that holds tk, or nil when no flow collection holds tk. A
// "]" or a "}" that no "[" or "{" opens after tk closes such a collection.
// A tk that opens a collection stands inside the collection around it.
//
// flowEnd reads the tokens after tk. The implicit null that the parser
// adds to an entry, as in "{a}" or "? a", has no token before it, and it
// takes the place of the token before the next token. So a walk back
// from a later token stops at that null, as in "[{a}, ? b: 1]". The
// tokens of a stream run on into its later documents, so the walk stops
// at the "---" or "..." that ends the document of tk. A stray "]" of a
// later document then leaves the tokens before it outside any collection.
//
// niceyaml: readFlowEnds finds the result for each token of a parse in one
// pass, so flowEnd looks tk up in the Origins of f. An Origins does not hold
// a null that the parser inserted in front of another token. For such a
// null, flowEnd walks to the first token that an Origins holds and takes the
// result of that token. The walk skips each flow collection that opens after
// tk.
func (f *Formatter) flowEnd(tk *token.Token) *token.Token {
	depth := 0
	for p := tk; p != nil; p = p.Next {
		if p != tk && (p.Type == token.DocumentHeaderType || p.Type == token.DocumentEndType) {
			return nil
		}
		if depth == 0 {
			for _, o := range f.origins {
				if end, ok := o.flowEnds[p]; ok {
					return end
				}
			}
		}
		switch p.Type {
		case token.SequenceStartType, token.MappingStartType:
			depth++
		case token.SequenceEndType, token.MappingEndType:
			if depth == 0 {
				return p
			}
			depth--
		}
	}
	return nil
}

// endsWithProp reports whether the text of key, an explicit key, ends
// with a tag, an anchor, or an alias. A colon right after one of them
// reads as part of its name.
func endsWithProp(key ast.Node) bool {
	for {
		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.TagNode:
			if k.Value == nil {
				return true
			}
			key = k.Value
		case *ast.AnchorNode:
			if k.Value == nil {
				return true
			}
			key = k.Value
		case *ast.AliasNode:
			return true
		case nil:
			return false
		default:
			// The parser gives a tag alone a node without text.
			tk := key.GetToken()
			return tk == nil || strings.TrimSpace(tk.Origin) == "" || isImplicitNull(key)
		}
	}
}

// hasColon reports whether the document writes the colon of n. The parser
// sets the last token of the key as the start of a pair without a colon.
func hasColon(n *ast.MappingValueNode) bool {
	return n.Start != nil && n.Start.Type == token.MappingValueType
}

// formatKeyWithoutColon writes n, the pair of an explicit key in a block
// mapping that the document writes without a colon. The formatter writes
// a colon on the line after the key, at the column of the `?`. A colon on
// the line of the key turns the key into a mapping.
//
// The value of such a pair is mostly an implicit null without text in the
// document. The formatter writes "null" after the colon for it, as in
// "? a\n: null". It leaves out the comment of that null, because the parser
// copies the comment after the key onto it. The parser of go-yaml also reads
// a node below a tag on the line of the `?` as the value of the pair. The
// parser of internal/yamlparse reads that node as the node of the key.
// A block mapping or a block sequence keeps its own lines after the colon
// line, because its indent marks its entries. Any other value follows the
// colon on its line, because a scalar at the indent of the mapping does
// not read as the value of the pair.
//
// The parser gives the key the comment on the line of the `?`, as in
// "? # d\n  a", or the line comment after a node that ends on a later line,
// as in "?\n  a # c". The node of the key holds that line comment too, so
// the text of the key ends with it, and the formatter does not write it
// again after the null. A comment above the node, on the line of the `?`,
// keeps that line.
//
// The text of the key can end with the line breaks that end its line and
// with the indent of the next line. The colon then takes the line after
// those line breaks, and a line break and that indent follow the colon
// line. Where the text of the key does not end with a line break, the
// comment of the key follows the key text. On the colon line, the comment
// can become content of a block scalar. Without a comment, the formatter
// writes a line break before the colon. The line break after the colon
// line then comes from the value or from the text of the next entry.
// Each line break that the formatter adds is the one that lineBreakAfter
// returns.
// The scanner of internal/yamlscan gives the line break and the indent
// before a `?` to the text of the `?`, as in "\n?" for "? &x\n? b".
// After an implicit null, the formatter writes them after the colon line, as
// lineAfter returns them, but not when the pair stands in a flow collection
// of the document. There, a "," or a closing bracket can follow the colon on
// its line.
//
// The text of a value on the colon line can end with its line break and
// the indent of the next entry. The formatter does not add a line break
// after that indent. A second line break moves the next entry to column
// 0, out of its mapping, and adds a line to a block scalar with keep
// chomping.
//
// The formatter returns the text up to and with the colon apart from the
// text after the colon.
func (f *Formatter) formatKeyWithoutColon(n *ast.MappingValueNode, explicit *ast.MappingKeyNode) (string, string) {
	var text, comment string
	if nullKey(explicit) {
		text, comment = f.formatNullKey(explicit)
	} else {
		f.verbatimKeyTags = f.scalarKey(n)
		text = f.formatKeyText(n.Key)
		f.verbatimKeyTags = false
		if indicatorLineComment(explicit) {
			comment = f.formatCommentGroup(n.Key.GetComment())
		}
		if comment != "" {
			// niceyaml: the comment remains on the line of the `?`, above
			// the node, as in "? # d\n  a\n: null".
			text = commentAfterIndicator(text, comment)
			comment = ""
		}
	}
	lineBreak := f.lineBreakAfter(cmp.Or(keyEnd(explicit), explicit.Start), text+comment)
	colon := explicit.Start.Position.Column
	line := strings.Repeat(" ", colon-1) + ":"
	var below string
	switch {
	case isImplicitNull(n.Value):
		line += " null"
	default:
		value := f.formatNode(n.Value)
		rest := trimLineBreak(value)
		_, alias := n.Value.(*ast.AliasNode)
		if blockCollection(n.Value) || (alias && rest != value) {
			below = rest
		} else {
			line += " " + strings.TrimLeft(rest, " \t")
		}
	}
	trimmed := strings.TrimRight(text, " \t\r\n")
	end := strings.LastIndexAny(text[len(trimmed):], "\r\n")
	if comment != "" && end < 0 {
		text = strings.TrimRight(text, " \t") + " " + strings.TrimLeft(comment, " \t")
		comment = ""
		if !endsLine(text) {
			text += lineBreak
		}
		end = len(text) - len(trimmed) - 1
	}
	if comment != "" {
		line = strings.TrimRight(line, " \t\r\n") + " " + strings.TrimLeft(comment, " \t")
	}
	if below != "" && !endsLine(strings.TrimRight(line, " \t")) {
		line += lineBreak
	}
	if end < 0 {
		after := line[colon:] + below
		if isImplicitNull(n.Value) && !endsLine(strings.TrimRight(after, " \t")) && !f.inFlowCollection(explicit.Start) {
			after += f.lineAfter(keyEnd(explicit))
		}
		return text + lineBreak + line[:colon], after
	}
	end += len(trimmed) + 1
	if !endsLine(strings.TrimRight(line, " \t")) {
		line += lineBreak
	}
	return text[:end] + line[:colon], line[colon:] + text[end:] + below
}

// keyEnd returns the last token of n, the node of an explicit key or the
// key itself. It looks through the anchors, the tags, and the `?` of n.
// For a "!!seq" or "!!omap" tag without content, it returns the tag, or the
// name of the anchor after the tag. It returns nil for a node that does not
// end with a token of its own, such as a block collection. It also returns
// nil for a block scalar, whose content holds the line breaks of its value.
func keyEnd(n ast.Node) *token.Token {
	switch nn := n.(type) {
	case *ast.MappingKeyNode:
		if isImplicitNull(nn.Value) {
			return nn.Start
		}
		return keyEnd(nn.Value)
	case *ast.AnchorNode:
		if isImplicitNull(nn.Value) || emptyBlockSequence(nn.Value) {
			return nn.Name.GetToken()
		}
		return keyEnd(nn.Value)
	case *ast.TagNode:
		if isImplicitNull(nn.Value) || emptyBlockSequence(nn.Value) {
			return nn.Start
		}
		return keyEnd(nn.Value)
	case *ast.AliasNode:
		return nn.Value.GetToken()
	case *ast.LiteralNode:
		return nil
	}
	return lastValueToken(n)
}

// lineAfter returns the line break and the indent that the text of the
// token after tk lacks to start its own line. It returns "" when that text
// starts with a line break, or with blanks and a line break. It also
// returns "" when the token stands on the line of tk, when no token follows
// tk, and when tk is nil. The scanner of internal/yamlscan gives the line
// break and the indent before a `?` to the text of the `?`, as in "\n?" for
// "? &x\n? b", so lineAfter returns "" for such a `?`. The indent that
// lineAfter returns brings the token to its column, past the blanks that
// its text starts with.
//
// lineAfter looks past the implicit nulls that the parser adds, which
// have no text in the document. Without comments, the text of a token
// holds a line break for each line of the comment lines before it, so
// lineAfter looks past them too. It leaves the state of the formatter
// unchanged.
func (f *Formatter) lineAfter(tk *token.Token) string {
	if tk == nil {
		return ""
	}
	next := tk.Next
	for next != nil && (next.Type == token.ImplicitNullType || !f.existsComment && next.Type == token.CommentType) {
		next = next.Next
	}
	if next == nil || next.Position == nil || tk.Position == nil || next.Position.Line <= tk.Position.Line {
		return ""
	}
	text := next.Origin
	if !f.existsComment {
		text = f.textOf(next)
	}
	lead := text[:len(text)-len(strings.TrimLeft(text, " \t\r\n"))]
	if strings.ContainsAny(lead, "\r\n") {
		return ""
	}
	return f.lineBreakAfter(tk, "") + strings.Repeat(" ", max(next.Position.Column-1-len(lead), 0))
}

// lineBreakAfter returns the line break that the formatter adds after tk. It
// returns a CRLF when a CRLF ends the line of tk in the document, and "\n"
// when another line break does. The parser takes the line comment of the last
// key out of the tokens, as in "? a # c\r\n", so the tokens can lack the line
// break after tk. The line break at the end of text, the text that the
// formatter writes for the key that tk ends, then decides. When text does not
// end with a line break either, a CRLF anywhere in the document gives a CRLF,
// also in a token that the parser dropped. The value that the parser gives a
// tag without content sits outside the tokens of the parse, so lineBreakAfter
// reads the token after it.
func (f *Formatter) lineBreakAfter(tk *token.Token, text string) string {
	for _, held := range []*token.Token{tk, tk.Next} {
		for _, o := range f.origins {
			if lineBreak, ok := o.lineBreaks[held]; ok {
				if end := text[len(strings.TrimRight(text, " \t\r\n")):]; lineBreak == "" && strings.ContainsAny(end, "\r\n") {
					return lineBreakIn(end)
				}
				return cmp.Or(lineBreak, "\r\n")
			}
		}
	}
	return lineBreakIn(text)
}

// blockCollection reports whether n is a block mapping or a block
// sequence, also under a tag or an anchor.
func blockCollection(n ast.Node) bool {
	for {
		switch nn := n.(type) {
		case *ast.TagNode:
			n = nn.Value
		case *ast.AnchorNode:
			n = nn.Value
		case *ast.MappingNode:
			return !nn.IsFlowStyle
		case *ast.SequenceNode:
			return !nn.IsFlowStyle
		case *ast.MappingValueNode:
			return true
		default:
			return false
		}
	}
}

// commentAboveColon reports whether the first comment of the key of n
// stands on a line above the colon of n, as in "{'a' # c\n  : 1}".
func commentAboveColon(n *ast.MappingValueNode) bool {
	g := n.Key.GetComment()
	if g == nil || len(g.Comments) == 0 || g.Comments[0] == nil || g.Comments[0].Token == nil {
		return false
	}
	pos := g.Comments[0].Token.Position
	return pos != nil && n.Start.Position != nil && pos.Line < n.Start.Position.Line
}

// keyLineComment reports whether a line comment follows the last token
// of key, as keyEnd finds it, as in "{&x a # c\n  }". The comment stands
// on the last line of that token, which can span lines, as in
// "{&x a\n  b # c\n  }". keyLineComment reports false for a comment that
// follows an earlier token of key, as in "{&x # c\n  !!str\n  }", and
// for a comment line below the key.
func keyLineComment(key ast.Node) bool {
	end := keyEnd(key)
	if end == nil || end.Position == nil {
		return false
	}
	next := end.Next
	last := end.Position.Line + lineBreaks(strings.TrimSpace(end.Origin))
	return next != nil && next.Type == token.CommentType && next.Position != nil && next.Position.Line == last
}

// emptyAnchorKeyComment returns the comments of the name of an anchor
// without content. That anchor ends the implicit key of n, a pair without
// a colon in a flow mapping, as in "{!!str &x # c\n  }" and
// "{!t &x # c\n  }". It holds a null, the value that tagDefault reports,
// or the empty sequence that the parser gives an anchor after a "!!seq"
// or "!!omap" tag. It returns nil unless the first of the comments
// follows the name on its line. It also returns nil when a tag or an
// anchor before the name holds a comment, as keyComment finds it. The
// parser gives that line comment to the name, and it does not copy it onto
// the null of the pair.
func (f *Formatter) emptyAnchorKeyComment(n *ast.MappingValueNode) *ast.CommentGroupNode {
	if f.flow == 0 || hasColon(n) || !isImplicitNull(n.Value) || n.Value.GetComment() != nil {
		return nil
	}
	var key ast.Node = n.Key
	tagged := false
	for {
		switch k := key.(type) {
		case *ast.TagNode:
			key, tagged = k.Value, true
			continue
		case *ast.AnchorNode:
			_, def := tagDefault(k.Value)
			seq := tagged && emptyBlockSequence(k.Value)
			if !def && !seq && !emptyAnchor(k) {
				key, tagged = k.Value, false
				continue
			}
			name, own := k.Name.GetToken(), nameGroup(k)
			if own == nil || keyComment(n.Key) != own {
				return nil
			}
			g := f.unclaimed(own)
			if g == nil || len(g.Comments) == 0 || g.Comments[0] == nil || g.Comments[0].Token == nil ||
				name == nil || g.Comments[0].Token.Position.Line != name.Position.Line {
				return nil
			}
			return g
		}
		return nil
	}
}

// emptyBlockSequence reports whether n is the empty sequence that the
// parser gives a "!!seq" or "!!omap" tag without content, as
// emptySequenceTag finds it.
func emptyBlockSequence(n ast.Node) bool {
	seq, ok := n.(*ast.SequenceNode)
	return ok && !seq.IsFlowStyle && len(seq.Values) == 0
}

// plainMergeKey reports whether key is the plain scalar "<<", alone or
// under an anchor. Go-yaml reads that "<<" as a merge key when the colon
// follows it on its line.
func plainMergeKey(key ast.Node) bool {
	if anchor, ok := key.(*ast.AnchorNode); ok {
		key = anchor.Value
	}
	s, ok := key.(*ast.StringNode)
	return ok && s.Token.Type == token.StringType && s.Value == "<<"
}

// mergeKeyWithoutColon returns the plain "<<" of the key of n, a pair
// without a colon in a flow collection. It returns nil when plainMergeKey
// does not report that key, when the key ends its line, and for any other
// pair.
//
// The document reads that "<<" as a string, as in "{<<}" and "{&x <<}".
// The formatter writes ": null" right after it. Go-yaml and the decoder
// refuse "{<<: null}", because they read the "<<" as a merge key and a
// null is not a mapping. So formatKey puts the scalar into mergeKey, and
// the text quotes it, as in "{\"<<\": null}". A key that ends its line, as
// in "{<<\n  }" and "{<< # c\n  }", takes its colon on the next line.
func (f *Formatter) mergeKeyWithoutColon(n *ast.MappingValueNode) *ast.StringNode {
	if f.flow == 0 || hasColon(n) {
		return nil
	}
	s := mergeKeyScalar(n.Key)
	if s == nil {
		return nil
	}
	if next := tokenAfter(s.Token); next != nil && next.Position.Line > s.Token.Position.Line {
		return nil
	}
	return s
}

// copiedComments returns the comments of g whose tokens are the tokens of
// comments of from. The parser copies the line comment of a key without a
// colon onto the null that it gives the pair, as in "{<< # c\n  }".
func copiedComments(g, from *ast.CommentGroupNode) []*ast.CommentNode {
	if g == nil || from == nil {
		return nil
	}
	var copied []*ast.CommentNode
	for _, cm := range g.Comments {
		if cm == nil || cm.Token == nil {
			continue
		}
		for _, src := range from.Comments {
			if src != nil && src.Token == cm.Token {
				copied = append(copied, cm)
				break
			}
		}
	}
	return copied
}

// endsLine reports whether text ends with a line break.
func endsLine(text string) bool {
	return strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\r")
}

// nullKey reports whether key is a null that the document leaves out,
// also under the `?` of an explicit key, a tag, or an anchor.
func nullKey(key ast.Node) bool {
	for {
		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.TagNode:
			key = k.Value
		case *ast.AnchorNode:
			key = k.Value
		default:
			return isImplicitNull(key)
		}
	}
}

// formatNullKey writes key, a key that nullKey reports, without its
// comment, and it returns the comment apart. The parser gives the null
// the text "null", which reads as a key of its own when it sits on the
// line after the `?`. A tag or an anchor of the null gets the text that
// formatNullProps returns, as in "? !t" and "? &x null". Right after the
// `?`, the formatter writes "null" on the line of the `?`, because the lexer
// of go-yaml reads a `?` that ends its line as a plain scalar.
//
// The text of a key with a tag or an anchor also holds the comment on the
// line of the `?` above the tags and the anchors, as in "? # c\n  &x". The
// parser gives that comment to the key, or it gives the key a later comment
// and leaves this one to the tokens alone. The returned comment is then the
// one after the last tag or anchor, so the text of "? # d\n  !t # c" holds
// both comments.
//
// The scanner of internal/yamlscan gives the blanks between a `?` and a
// line comment after it to the text of the comment, as in " # c" for
// "? # c", and the formatter can leave out that comment. The text of the
// tags and the anchors below the `?` then starts with a line break, and
// the `?` ends its line. So formatNullKey writes a space after such a
// `?`, as formatMappingKey does, as in "? \n  !!str".
func (f *Formatter) formatNullKey(key *ast.MappingKeyNode) (string, string) {
	text := f.keyIndicator(key.Start)
	var above string
	group := key.Comment
	if isProperty(key.Value) {
		if group != nil && len(group.Comments) > 0 &&
			group.Comments[0].Token.Position.Offset < key.Value.GetToken().Position.Offset {
			above = f.formatCommentGroup(group)
			group = nil
		} else if tk := key.Start.Next; f.existsComment && tk.Type == token.CommentType &&
			tk.Position.Line == key.Start.Position.Line {
			// The key holds a later comment, so only the tokens hold the
			// comment on the line of the `?`.
			f.write(tk)
			above = lineBlanks(tk)
		}
	}
	props, comment := f.formatNullProps(key.Value)
	if c := f.formatCommentGroup(group); c != "" {
		comment = c
	}
	props = above + props
	if props == "" {
		trimmed := strings.TrimRight(text, " \t\r\n")
		return trimmed + " null" + strings.TrimLeft(text[len(trimmed):], " "), comment
	}
	if strings.HasSuffix(text, key.Start.Value) && startsWithLineBreak(props) {
		text += " "
	}
	return text + props, comment
}

// nullKeyLines returns the comment lines between key, an explicit key that
// nullKey reports, and its colon. In a flow collection, the parser gives
// those lines to the null of the key, as in "{? # d\n  # c\n  : 2}".
func nullKeyLines(key *ast.MappingKeyNode) []*ast.CommentNode {
	g := nodeUnderProps(key.Value).GetComment()
	if g == nil {
		return nil
	}
	end := keyEnd(key)
	var lines []*ast.CommentNode
	for _, cm := range g.Comments {
		if startsBelow(cm.Token, end) {
			lines = append(lines, cm)
		}
	}
	return lines
}

// formatNullProps writes the tags and the anchors of n, a node that
// nullKey reports. It returns the comment of n apart. For a node with an
// anchor, it writes what formatAnchoredNullProps returns. A tag alone
// stands for a node without text, as in "? !t". Go-yaml does not read some
// tags right without a scalar. In the place of a tag that customStringTag
// reports, formatNullProps writes the text of customStringText. In the place
// of a tag that spelledStringTag or binaryTag reports, it writes the text of
// tagNullText, as in "? \"\"" and "? !!binary \"\"". The blanks and the
// line breaks around the tag remain, and so do the comment lines above it.
func (f *Formatter) formatNullProps(n ast.Node) (string, string) {
	if anchoredNull(n) {
		return f.formatAnchoredNullProps(n)
	}
	tag, ok := n.(*ast.TagNode)
	if !ok {
		return "", f.formatCommentGroup(n.GetComment())
	}
	above, comment := f.propComments(tag.Start, []*ast.CommentGroupNode{tag.Comment})
	text := f.propOrigin(tag.Start)
	switch value := f.tagValue(tag.Start); {
	case customStringTag(tag):
		text = strings.Replace(text, value, f.customStringText(tag), 1)
	case f.spelledStringTag(tag), binaryTag(tag):
		text = strings.Replace(text, value, f.tagNullText(tag), 1)
	}
	if comment == "" {
		comment = f.formatCommentGroup(tag.Value.GetComment())
	}
	return above + text, comment
}

// formatAnchoredNullProps writes the tags and the anchors of n, a node
// that anchoredNull reports, as the anchor and the text of nullText. The
// anchor takes the place of the last property, and the text of the null
// follows it, because go-yaml reads an anchor only with a node on its
// line. The text keeps each line that held a property, with its comments,
// as in "? # c\n  &x null" for "? !t # c\n  &x". formatAnchoredNullProps
// returns the comment on the line of the last property apart. It writes a
// tag that customStringTag and groupedTag report after the anchor, as in
// "? &x !<tag:x,2000:int> \"\"". It leaves out each other tag, because
// go-yaml reads "&x !t null" as the string "null". The text of nullText
// holds a binary tag of n. Go-yaml refuses a tab at the start of a line,
// also on a blank line. So a space takes the place of each tab in the
// blanks that the origins of the tags and the anchors hold. The text
// keeps a tab on a blank line below the `?` or below a comment, because
// the origin of the `?` or of the comment holds it.
func (f *Formatter) formatAnchoredNullProps(n ast.Node) (string, string) {
	var text, anchor, tag string
	null := " " + f.nullText(n)
	line := 0
	for {
		// The property starts at tk and ends with last.
		var tk, last *token.Token
		var groups []*ast.CommentGroupNode
		switch k := n.(type) {
		case *ast.TagNode:
			tk, last, n = k.Start, k.Start, k.Value
			groups = append(groups, k.Comment)
			if customStringTag(k) && groupedTag(k) {
				tag = " " + f.tagValue(k.Start)
			}
		case *ast.AnchorNode:
			tk, last, n = k.Start, k.Name.GetToken(), k.Value
			groups = append(groups, k.Comment, k.Name.GetComment())
			anchor = "&" + last.Value
		}
		above, after := f.propComments(tk, groups)
		text += above
		if tk.Position.Line != line {
			// The blanks before the first property of a line indent the
			// anchor.
			text += strings.ReplaceAll(leadingBlanks(f.origin(tk)), "\t", " ")
		}
		line = tk.Position.Line
		_, rest, _ := strings.Cut(f.origin(last), f.tagValue(last))
		if strings.ContainsAny(rest, "\r\n") {
			rest = strings.ReplaceAll(rest, "\t", " ")
		} else {
			rest = ""
		}
		if !isProperty(n) {
			if after == "" {
				after = f.formatCommentGroup(n.GetComment())
			}
			return text + anchor + tag + null + rest, after
		}
		text += rest + after
	}
}

// propComments writes the comments of groups, the comments of a tag or an
// anchor at tk. It returns the comment lines above the property apart from
// the comment on its line.
func (f *Formatter) propComments(tk *token.Token, groups []*ast.CommentGroupNode) (string, string) {
	var above, after string
	for _, g := range groups {
		if g == nil {
			continue
		}
		for _, c := range g.Comments {
			if c.Token.Position.Offset < tk.Position.Offset {
				above += f.formatComment(c)
			} else {
				after += f.formatComment(c)
			}
		}
	}
	return above, after
}

// stringTag reports whether tag is "!!str", in any of its spellings,
// such as "!<tag:yaml.org,2002:str>". The decoder reads such a tag
// without content as an empty string.
func stringTag(tag *ast.TagNode) bool {
	return yamlscan.NodeTag(tag) == token.StringTag
}

// isProperty reports whether n is a tag or an anchor.
func isProperty(n ast.Node) bool {
	switch n.(type) {
	case *ast.TagNode, *ast.AnchorNode:
		return true
	}
	return false
}

// isImplicitNull reports whether n is a null that the document leaves
// out.
func isImplicitNull(n ast.Node) bool {
	null, ok := n.(*ast.NullNode)
	return ok && null.Token != nil && null.Token.Type == token.ImplicitNullType
}

// trimLineBreak returns text without the spaces and the first line break
// at its start, when text starts with a line break after its spaces.
func trimLineBreak(text string) string {
	rest := strings.TrimLeft(text, " \t")
	switch {
	case strings.HasPrefix(rest, "\r\n"):
		return rest[2:]
	case strings.HasPrefix(rest, "\n"), strings.HasPrefix(rest, "\r"):
		return rest[1:]
	}
	return text
}

// formatKeyText writes key without the comment of key. An implicit key
// sits on one line. So a key that keyAlias finds an alias in writes the
// anchor of the alias in flow style on one line. Under the `?` of an
// explicit key, the comments after the name of that anchor end their
// lines inside the key.
//
// While formatKeyText writes a plain "<<" key under a tag, mergeKey holds
// the key, as mergeKeyNode finds it. So flowPlain quotes it, as in
// "!!str \"<<\": x". The scanner reads such a "<<" as a string, because a
// tag other than "!" or "!!merge" makes it a scalar. Go-yaml reads "<<:"
// as a merge key after any tag. It refuses the merge key after a core
// scalar tag, as in "!!str <<: x", and it merges the value after any
// other tag. An alias key whose anchor holds a plain "<<" reads as the
// string "<<" too. So the text of that anchor takes the quotes, as in
// "\"<<\": y" for the "*a : y" of "a: &a <<\n*a : y".
//
// mergeKey also holds a longer plain key that endsMergeKey reports, with
// or without a tag. The scanner reads such a key as a string, but go-yaml
// finds a merge key at its end, as in "b<<: x" and "<<:: x". So the text
// quotes it, as in "\"b<<\": x" and "\"<<:\": x".
//
// niceyaml: go-yaml refuses a tab before a plain key of a flow mapping, as
// in "{\ta: 1}" and "{? \ta : 1}". So the text of a key in a flow collection
// holds a space for each such tab, as keyLeadTabs writes it. Go-yaml reads
// a tab after the `?` of a key in a block mapping.
func (f *Formatter) formatKeyText(key ast.Node) string {
	if !isExplicitKey(key) {
		f.implicitKey++
		defer func() { f.implicitKey-- }()
	}
	if s := f.mergeKeyNode(key); s != nil {
		prev, prevPair := f.mergeKey, f.mergePair
		f.mergeKey, f.mergePair = s, f.keyPair
		defer func() { f.mergeKey, f.mergePair = prev, prevPair }()
	}
	inFlow := f.flow > f.keyFlow
	if keyAlias(key) != nil {
		f.flow++
		f.keyFlow++
		defer func() {
			f.flow--
			f.keyFlow--
		}()
	}
	text := f.formatKeyNode(key)
	if inFlow {
		return keyLeadTabs(text)
	}
	return text
}

// keyLeadTabs returns text with a space for each tab of the blanks before
// the content of its key. The text is the key of a flow mapping, or the
// single pair of a flow sequence up to and with its colon. Those blanks can
// stand before and after the `?` of an explicit key, after the tag and the
// anchor of the key, and around the comments before the content. The
// comments keep their tabs.
func keyLeadTabs(text string) string {
	var b strings.Builder
	for {
		rest := strings.TrimLeft(text, " \t\r\n")
		b.WriteString(strings.ReplaceAll(text[:len(text)-len(rest)], "\t", " "))
		var end int
		switch {
		case strings.HasPrefix(rest, "?"):
			end = 1
		case strings.HasPrefix(rest, "#"):
			end = strings.IndexAny(rest, "\r\n")
		case strings.HasPrefix(rest, "!"), strings.HasPrefix(rest, "&"):
			end = strings.IndexAny(rest, " \t\r\n")
		}
		if end <= 0 {
			return b.String() + rest
		}
		b.WriteString(rest[:end])
		text = rest[end:]
	}
}

// aliasKey reports whether key, past the `?` of an explicit key, tags,
// and anchors, is an alias.
//
// niceyaml: ParseBytes reads a plain "<<" under the `?` of an explicit
// key as a merge key, as in "? <<\n: x". So the text of an explicit alias
// key of a "<<" string quotes the "<<", as the text of an implicit key
// does.
func aliasKey(key ast.Node) bool {
	for {
		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.TagNode:
			key = k.Value
		case *ast.AnchorNode:
			key = k.Value
		case *ast.AliasNode:
			return true
		default:
			return false
		}
	}
}

// isExplicitKey reports whether key is an explicit key, a key that
// stands under a `?`.
func isExplicitKey(key ast.Node) bool {
	explicit, ok := key.(*ast.MappingKeyNode)
	return ok && explicit.Start != nil && explicit.Start.Origin != ""
}

// formatKey writes the key of n without the comment of the key, which
// follows the colon. The text of the key comes from formatKeyText. Under
// the `?` of an explicit key in a block mapping, the key keeps the line
// breaks before the colon of n. The scanner of internal/yamlscan puts the
// line break after a plain scalar into the text of that scalar. It leaves
// the line breaks out of the text of an alias name, a quoted scalar, and
// the end of a flow collection. So formatKey writes them from the line of
// the colon when the text of the key does not end its line. The parser
// refuses a flow collection with a colon on its line after the `?`. Each
// line break that formatKey writes there is a CRLF when the document holds
// one between the key and the colon, as lineBreakIn returns it.
//
// When the text of the key ends its line, formatKey writes the indent of
// the colon line after the line break, in place of any indent that the
// text holds. So the colon keeps the column where the document puts it.
// A line comment at the end of the line of the key, or spaces or a tab
// after a plain scalar, leave that indent out of the text of the key.
//
// The single pair of a flow sequence can hold its colon on the line of
// its explicit key, as in "[? a : b]". The text of that pair stands
// outside the flow sequence, where a colon on the line of the key turns
// the key into a mapping, as in "? a: b". So formatKey writes a line break
// before that colon, and the colon starts its line at the column of the
// `?`. The `?` that the parser puts in front of a flow collection key has
// no text, and its key keeps the colon on its line, as in "[a]: b".
//
// The comment lines in above stand between the key and its colon, and
// formatKey writes them after the key as formatAboveColon does.
//
// The parser gives the empty key of a pair in a block mapping, as in
// ": b" and "a: b\n: c", a null at the colon. The null sits outside the
// tokens of the parse. Go-yaml reads a colon without a key on its line
// only at the start of the text, so formatKey writes "null" in place of
// the key. It writes the whitespace before the colon first, as the
// formatter keeps it in the text of the colon. That whitespace puts "null"
// on the line and at the column of the colon, also after a "-", the colon
// of an explicit key, or a comment line that the formatter leaves out. The
// text of the colon starts with a line break for each line break of the
// comments before it. The comments that the formatter writes hold their
// own line breaks, so formatKey leaves those out of the text of the colon.
// It also leaves out the line breaks of a comment that the formatter does
// not write, when a written comment follows it, as in "v: # c\n  # d\n  : 1".
// A line comment of a tag above the colon, as in "!t # c\n: 1", then does not
// add a blank line.
//
// The parser gives the empty key of a pair in a flow collection, as in
// "[: 1]" and "{a: 1, : 2}", a null at the colon too. Go-yaml refuses a
// ":" right after the "{", the "[", or a "," of a flow collection, and it
// reads a ":" before a "," or a "]" as a scalar. So formatKey writes
// "null" in place of that key, also when the node holds a comment. It
// leaves out the leading blank of the text that the parser gives the
// null, because the document does not hold that blank.
//
// A plain key of a flow collection can stand on a line above its colon.
// Go-yaml refuses a plain key whose colon sits on a later line, so such a
// key loses the blanks and the line breaks that end its text. The colon
// then follows the key on its last line. A `<<` key keeps them, because
// go-yaml reads "<<:" as a merge key, and the document reads the `<<` of
// that layout as a string key.
//
// Another key of a flow mapping can stand on a line above its colon too,
// as in "{!!str\n  : 1}" and "{? a # c\n  : 1}". The text of such a key
// ends its line, and formatKey writes the indent of the colon line after
// it, so the colon keeps the column where the document puts it. Without
// that indent, the colon starts its line at column 0, where the parser
// refuses it under a block node. A key that holds only a
// tag ends with the value that formatTag writes after or in place of
// the tag, as in "{!!str \"\"\n  : 1}" and "{null\n  : 1}".
//
// The implicit key of a pair without a colon in a flow mapping can end
// its line too, as in "{!!str\n  ,}". The pair has no colon line. So such
// a key loses the blanks and the line break that end its text, and one
// blank takes their place. The colon that the formatter adds then follows
// the key on its line, as in "{!!str \"\" : null}". Without that change,
// the colon starts the next line at column 0, where the parser refuses it
// under a block node. A key whose text ends with a line comment, as in
// "{&x a # c\n  }" and "{&x a\n  b # c\n  }", keeps its text. On the
// line of that comment, the colon reads as a part of the comment. A
// plain "<<" key that ends its line keeps its text too, alone or under
// an anchor, as in "{<<\n  }". With the colon on its line, go-yaml reads
// that "<<" as a merge key. The text that such a key keeps can end with
// its line break, as in "{<< \n  }" and "{&x a # c\n  }". Then formatKey
// adds the indent of the token that follows the key. The colon takes the
// column of that token, as in "{<< \n  : null  }" and
// "{&x a # c\n  : null  }". A plain "<<" key that does not end its line
// takes double quotes, as mergeKeyWithoutColon describes.
func (f *Formatter) formatKey(n *ast.MappingValueNode, above []*ast.CommentNode) string {
	if f.flow == 0 && hasColon(n) && isEmptyKey(n) {
		text := trimBreaks(f.textOf(n.Start), f.writtenBreaks(n.Start))
		if i := strings.Index(text, ":"); i >= 0 {
			text = text[:i]
		}
		// niceyaml: the text of an alias right before the empty key, as in
		// "m: *a\n: 1", can end its line already.
		// Go-yaml refuses a tab before the "null" in the text "\tnull: 1"
		// of "[\t: 1]", so keyLeadTabs puts a space for the tab.
		return keyLeadTabs(f.afterAlias(text)) + "null"
	}
	if f.flow > 0 && isEmptyKey(n) {
		// niceyaml: comment lines can stand before the colon of an empty
		// key, as in "[\n  # c\n  : a]". The formatter writes them in
		// their place, so the key starts a line. It writes the key at the
		// column of the colon, where the document puts the colon. At
		// column 0, the parser refuses the line under a block node. When
		// the formatter leaves the lines out, the indent adds only blanks.
		if lead, _ := f.leadOf(n.Start); len(lead.lines) != 0 {
			return strings.Repeat(" ", n.Start.Position.Column-1) + "null"
		}
		return "null"
	}
	defer f.quoteMergeKey(f.mergeKeyWithoutColon(n))()
	text := f.formatKeyText(n.Key)
	if f.flow > 0 && propsAboveFlowKey(n.Key) {
		// niceyaml: go-yaml refuses a tag or an anchor of an implicit
		// flow key on a line above the node, as in "{!!str\n  a: x}".
		text = liftFlowKeyProps(text)
	}
	if len(above) > 0 {
		return f.formatAboveColon(text, above, n.Start)
	}
	if s, ok := n.Key.(*ast.StringNode); ok && f.flow > 0 && s.Token.Type == token.StringType &&
		s.Value != "<<" && endsLine(strings.TrimRight(text, " \t")) {
		return strings.TrimRight(text, " \t\r\n")
	}
	if f.flow > 0 && hasColon(n) {
		// niceyaml: a key of a flow mapping can stand on a line above its
		// colon, as in "{!!str\n  : 1}" and "{? j # c\n  : 1}". Go-yaml
		// writes the colon at the start of its line, outside the block node
		// that holds the flow mapping.
		if trimmed := strings.TrimRight(text, " \t"); endsLine(trimmed) {
			return trimmed + strings.Repeat(" ", n.Start.Position.Column-1)
		}
	}
	if _, ok := n.Key.(*ast.MappingKeyNode); !ok && f.flow > 0 && !hasColon(n) && !keyLineComment(n.Key) &&
		!plainMergeKey(n.Key) {
		// niceyaml: the implicit key of a pair without a colon in a flow
		// mapping can end its line, as in "{!!str\n  ,}". Go-yaml writes
		// the colon at the start of the next line, outside the block node
		// that holds the flow mapping. A line comment that ends the text
		// of the key keeps the colon off that line, and so does a plain
		// "<<", which the colon on its line makes a merge key.
		if trimmed := strings.TrimRight(text, " \t"); endsLine(trimmed) {
			return strings.TrimRight(trimmed, " \t\r\n") + " "
		}
	}
	if _, ok := n.Key.(*ast.MappingKeyNode); !ok && f.flow > 0 && !hasColon(n) &&
		(plainMergeKey(n.Key) || keyLineComment(n.Key)) && endsLine(text) {
		// niceyaml: the text of a plain "<<" key can end with a line
		// break that the indent of the next line does not follow, as in
		// "{<< \n  }" and "{&x << # c\n  }". So can the text of a key
		// whose anchor or tag writes its line comment, as in
		// "{&x a # c\n  }", "{!t a # c\n  }", and "{&x a\n  b # c\n  }".
		// Go-yaml writes the colon at the start of the next line, outside
		// the block node that holds the flow mapping.
		if next := tokenAfter(keyEnd(n.Key)); next != nil && next.Position != nil {
			return text + strings.Repeat(" ", next.Position.Column-1)
		}
	}
	if _, ok := n.Key.(*ast.MappingKeyNode); !ok || f.flow > 0 || !hasColon(n) {
		return text
	}
	trimmed := strings.TrimRight(text, " \t")
	if endsLine(trimmed) {
		return trimmed + strings.Repeat(" ", n.Start.Position.Column-1)
	}
	colon := n.Start
	last := colon.Prev
	gap := colon.Origin
	for last != nil && last.Type == token.CommentType {
		gap = last.Origin + gap
		last = last.Prev
	}
	if last == nil {
		return text
	}
	end := last.Position.Line + lineBreaks(strings.TrimSpace(last.Origin))
	if last.Prev == nil {
		// The value that the parser gives a secondary scalar tag without
		// content sits outside the tokens of the parse, at the column
		// after the tag. The formatter writes it after the anchor of the
		// key, which can stand on a later line, as in
		// "[? !!str\n  &x\n  : b]".
		end = max(end, propsLine(n.Key))
	}
	breaks := colon.Position.Line - end
	if breaks <= 0 {
		key := n.Key.(*ast.MappingKeyNode)
		if key.Start.Origin == "" {
			return text
		}
		return trimmed + f.lineBreakAfter(key.Start, "") + strings.Repeat(" ", key.Start.Position.Column-1)
	}
	return trimmed + strings.Repeat(lineBreakIn(gap), breaks) + strings.Repeat(" ", colon.Position.Column-1)
}

// propsAboveFlowKey reports whether key, an implicit key of a flow
// mapping, holds a tag or the name of an anchor on a line above the node
// of the key. Two such keys are "{!!str\n  a: x}" and
// "{&a\n  !!str a: x}". It reports false for a key that holds only props,
// whose node the document leaves out.
func propsAboveFlowKey(key ast.Node) bool {
	if isExplicitKey(key) || nullKey(key) {
		return false
	}
	line := 0
	for {
		var prop *token.Token
		switch k := key.(type) {
		case *ast.TagNode:
			prop, key = k.Start, k.Value
		case *ast.AnchorNode:
			prop, key = k.Start, k.Value
		default:
			tk := getFirstToken(key)
			return line > 0 && tk != nil && tk.Position.Line > line
		}
		if prop != nil && (line == 0 || prop.Position.Line < line) {
			line = prop.Position.Line
		}
	}
}

// liftFlowKeyProps writes text, the text of a key that propsAboveFlowKey
// reports, with the props of the lines above the node of the key on the
// line of the node. Go-yaml reads a tag or an anchor of a flow key only
// on the line of the node. It refuses "{!!str\n  a: x}" and
// "{&a\n  !!str a: x}" with "could not find flow map content". So the
// text puts each such prop before the props of the line of the node. The
// props keep the order that the text gives them, as in
// "{\n  !!str a: x}". The text keeps the lines that held the props, with
// their comments, so its line count does not change. A comment that a
// line keeps takes a blank before its "#". liftFlowKeyProps returns text
// unchanged when a line above the node holds any other text.
//
// A CRLF and a lone carriage return end a line of the text too. When the
// text changes, each lone carriage return becomes "\n".
func liftFlowKeyProps(text string) string {
	lines, breaks := splitLines(text)
	var props []string
	for i, line := range lines {
		fields := strings.Fields(line)
		j := 0
		for j < len(fields) && strings.ContainsAny(fields[j][:1], "!&") {
			j++
		}
		if j == len(fields) || strings.HasPrefix(fields[j], "#") {
			rest := line
			for _, prop := range fields[:j] {
				k := strings.Index(rest, prop)
				rest = cutProp(rest, k, prop)
			}
			rest = strings.TrimLeft(rest, " \t")
			if strings.HasPrefix(rest, "#") {
				rest = " " + rest
			}
			lines[i] = rest
			props = append(props, fields[:j]...)
			continue
		}
		if i == 0 || len(props) == 0 {
			return text
		}
		node := strings.TrimLeft(line, " \t")
		lines[i] = line[:len(line)-len(node)] + strings.Join(props, " ") + " " + node
		return joinLines(lines, breaks)
	}
	return text
}

// isEmptyKey reports whether the key of n is the null that the parser
// gives an empty key at the colon of n.
func isEmptyKey(n *ast.MappingValueNode) bool {
	null, ok := n.Key.(*ast.NullNode)
	return ok && isImplicitNull(null) && *null.Token.Position == *n.Start.Position
}

// propsLine returns the last line that holds a tag or the name of an
// anchor of key, also under the `?` of an explicit key, or 0 when key has
// neither.
func propsLine(key ast.Node) int {
	line := 0
	for {
		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.TagNode:
			line = max(line, k.Start.Position.Line)
			key = k.Value
		case *ast.AnchorNode:
			if tk := k.Name.GetToken(); tk != nil {
				line = max(line, tk.Position.Line)
			}
			key = k.Value
		default:
			return line
		}
	}
}

// formatKeyNode writes key without the comment of key.
func (f *Formatter) formatKeyNode(key ast.Node) string {
	switch k := key.(type) {
	case *ast.AliasNode:
		return f.formatAlias(k)
	case *ast.AnchorNode:
		return f.formatAnchor(k)
	case *ast.TagNode:
		return f.formatTag(k)
	case *ast.MappingKeyNode:
		return f.formatMappingKey(k)
	case *ast.StringNode:
		return f.flowPlain(k)
	}
	return f.origin(key.GetToken())
}

// mergeKeyNode returns the plain scalar "<<" that key writes, when a tag
// or an alias holds the scalar. It also returns a longer plain scalar that
// endsMergeKey reports, such as "b<<" or "<<:", with or without a tag or an
// alias. It steps past the `?` of an explicit key and past anchors. It
// follows an alias to the node of its anchor, also under a tag, as in
// "!t *a". The decoder reads the alias under a custom tag as the alias
// alone, as aliasThroughTag describes. So the text of that key writes the
// scalar of the anchor, such as the "<<", without the tag. The node of the
// anchor can be another alias under a tag, as in "b: &b !t *a\n*b : y",
// so mergeKeyNode follows each alias on the way. It returns nil for any
// other key.
//
// It returns nil for an explicit key outside a flow collection too,
// unless the key is an alias of a "<<", as aliasKey describes. Go-yaml
// reads the "<<" under such a `?` as a string, as in "? !!str <<\n: x" and
// "? <<\n: x". It refuses a quoted explicit key before a block scalar,
// as in "? \"<<\"\n: |", and it reads "? !!str <<\n: |" with the key
// "<<". It reads a longer key there too, as in "? b<<\n: |", and so does
// ParseBytes. So that key keeps its text, also when an alias writes it.
func (f *Formatter) mergeKeyNode(key ast.Node) *ast.StringNode {
	explicit := isExplicitKey(key) && f.flow <= f.keyFlow
	if explicit && !aliasKey(key) {
		return nil
	}
	held := false
	for {
		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.TagNode:
			held = true
			key = k.Value
		case *ast.AnchorNode:
			key = k.Value
		case *ast.AliasNode:
			if f.anchorNodeMap == nil {
				return nil
			}
			held = true
			key = f.nodeUnderAliases(k)
			if _, ok := key.(*ast.AliasNode); ok {
				// The alias reads a null, as nodeUnderAliases describes.
				return nil
			}
		case *ast.StringNode:
			if k.Token == nil || k.Token.Type != token.StringType {
				return nil
			}
			if k.Value == "<<" && held || !explicit && endsMergeKey(k.Value) {
				return k
			}
			return nil
		default:
			return nil
		}
	}
}

// endsMergeKey reports whether value, the value of a plain key, is longer
// than "<<" and ends in "<<", also with spaces and colons after it, as
// "b<<", "<<<", and "<<:" do. Go-yaml's scanner looks for a merge key at
// each "<" of a plain scalar. It finds one in the last two "<" of such a key
// when a blank or a line break follows the colon of the key.
func endsMergeKey(value string) bool {
	return value != "<<" && strings.HasSuffix(strings.TrimRight(value, " :"), "<<")
}

// mergeKeyBeforeContinuedValue reports whether n, a tag, holds the scalar of
// mergeKey on an implicit key of a block mapping, as in "!!str <<: |",
// "!!str <<: x\n  y", and "!!str b<<: |". It reports true only when
// stringTag reports the tag and continuedValue reports the value of the key.
// The tag can hold the scalar through an alias, as in "!!str *a : |" when a
// anchors a plain "<<" or "b<<". The tag can also sit in the anchor of an
// alias key, as in "*a : |" when a anchors "!!str <<" or "!!str b<<".
// mergeKeyNode follows each alias on the way. niceyaml: go-yaml refuses a
// tagged key before such a value, as in "!!str \"<<\": |". It reads
// "\"<<\": |" with the key "<<" and "\"b<<\": |" with the key "b<<", as the
// decoder reads the keys. A double-quoted scalar reads as a string, so the
// text of such a key leaves out the tag.
func (f *Formatter) mergeKeyBeforeContinuedValue(n *ast.TagNode) bool {
	pair := f.mergePair
	if pair == nil || f.flow > f.keyFlow || isExplicitKey(pair.Key) || !hasColon(pair) || !stringTag(n) {
		return false
	}
	if n.Value != f.mergeKey && f.mergeKeyNode(n.Value) != f.mergeKey {
		return false
	}
	return f.continuedValue(pair.Value)
}

// keyAlias returns the alias that key is, also under the `?` of an
// explicit key, a tag, or an anchor. It returns nil for any other key.
func keyAlias(key ast.Node) *ast.AliasNode {
	for {
		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.TagNode:
			key = k.Value
		case *ast.AnchorNode:
			key = k.Value
		case *ast.AliasNode:
			return k
		default:
			return nil
		}
	}
}

func (f *Formatter) formatDirective(n *ast.DirectiveNode) string {
	ret := f.origin(n.Start) + f.formatNode(n.Name)
	for _, val := range n.Values {
		ret += f.formatNode(val)
	}
	return ret
}

// formatMapping writes n, a block or a flow mapping.
//
// The parser gives the comment lines above a flow mapping without a
// comment of its own to the first pair, which sits inside the braces.
// Go-yaml writes them after the "{", and the text of the first key does not
// hold an indent of its own, so the key starts a line at column 0. A flow
// mapping under a block node then fails to parse. The formatter writes the
// lines that come before the "{" in the document ahead of it, and it leaves
// the parsed pair unchanged. It writes the comment group of a flow mapping
// as formatSequence does.
func (f *Formatter) formatMapping(n *ast.MappingNode) string {
	var ret string
	var inside, after *ast.CommentGroupNode
	values := n.Values
	if len(values) == 0 {
		// An empty mapping counts its level, as each entry of a mapping
		// does.
		defer f.enterLevel()()
	}
	if !n.IsFlowStyle {
		defer f.enterBlock(n)()
	}
	if n.IsFlowStyle {
		f.flow++
		f.flowSequences = append(f.flowSequences, false)
		defer func() {
			f.flow--
			f.flowSequences = f.flowSequences[:len(f.flowSequences)-1]
		}()
		var above *ast.CommentGroupNode
		// niceyaml: yamlparse.ValueComment gives back the comments that
		// the parser moves off a flow collection.
		above, inside, after = splitFlowComment(yamlparse.ValueComment(n), n)
		ret = f.formatCommentGroup(above)
		if len(values) > 0 && values[0].Comment != nil {
			above, rest := splitCommentGroup(values[0].Comment, n.Start)
			if above != nil {
				ret += f.formatCommentGroup(above)
				first := *values[0]
				base := *first.BaseNode
				first.BaseNode = &base
				first.Comment = rest
				values = append([]*ast.MappingValueNode{&first}, values[1:]...)
			}
		}
		ret += f.propOrigin(n.Start) + f.formatCommentGroup(inside)
		f.claimFlowMappingLeads(n)
	} else {
		ret += f.formatCommentGroup(n.Comment) + f.keyLineStart(n)
	}
	// niceyaml: formatMapping adds the text of each pair to a builder. So the
	// formatter does not copy the text that it wrote before the pair. The
	// comma and the pair of a flow mapping read only the end of that text, as
	// textEnd gives it.
	var b strings.Builder
	b.WriteString(ret)
	for i, value := range values {
		if value.CollectEntry != nil {
			b.WriteString(f.entryComma(textEnd(b.String()), n, value.CollectEntry))
		}
		if n.IsFlowStyle {
			b.WriteString(f.formatFlowMappingEntry(textEnd(b.String()), value, flowEntryStart(n, value)))
		} else {
			f.entryText = b.String()
			leave := f.enterEntry(i < len(values)-1)
			f.laterPair = nil
			if i > 0 {
				f.laterPair = value
			}
			b.WriteString(f.formatMappingValue(value))
			leave()
		}
	}
	ret = b.String()
	if n.IsFlowStyle {
		// niceyaml: the foot comment of a flow mapping holds the line
		// comment after its last ",", as in "{a: 1, # c\n}". The text
		// writes that comment before the "}". Go-yaml's parser drops the
		// comment.
		foot := n.FootComment
		var inner *ast.CommentGroupNode
		if foot != nil && n.End != nil {
			inner, foot = splitCommentGroup(foot, n.End)
		}
		ret += f.closingBrace(ret, n, inner)
		ret += f.formatCommentGroup(after)
		// niceyaml: at the root, the foot comment also holds the comment
		// lines below the mapping, as in "{a: 1}\n# c\n". The text writes
		// them after the "}", as a flow sequence does.
		ret += f.formatCommentGroup(foot)
	} else if len(f.flowSequences) > 0 && f.flowSequences[len(f.flowSequences)-1] {
		// niceyaml: a block mapping in a flow sequence is a pair that the
		// document writes without braces, as "a: 1" in "[a: 1]". The text
		// keeps the document column of each line below the colon. The
		// text before the key on its line can be wider than in the
		// document, as when an alias writes out its anchor, so the value
		// can start left of the key. Go-yaml's parser reads such a value
		// of a pair in a flow sequence as no value, and then refuses the
		// value. It reads a flow mapping without that rule, so the text
		// writes the pair in braces. The flow sequence writes the "}".
		ret = beforeContent(ret, "{")
		f.openPair = true
	}
	return ret
}

// claimFlowMappingLeads marks the comment lines before each "," and before
// the end of n, a flow mapping in braces, as claimLead does. Those are
// the tokens that entryComma and closingBrace add to unread. A pair of n
// can hold such a line, as the key "&a" holds "# c" in "{&a\n# c\n}". The
// pair then leaves the line out of its text. Then entryComma or
// closingBrace writes the line in its place, as for a flow sequence that
// markUnread marks.
func (f *Formatter) claimFlowMappingLeads(n *ast.MappingNode) {
	if n.Start != nil && n.Start.Type == token.MappingStartType {
		for _, value := range n.Values {
			if value.CollectEntry != nil {
				f.claimLead(value.CollectEntry)
			}
		}
	}
	if n.End != nil && n.End.Type == token.MappingEndType {
		if comma := trailingComma(n.End); comma != nil {
			f.claimLead(comma)
		}
		f.claimLead(n.End)
	}
}

// beforeContent writes brace before the content of text, after the
// blanks, the line breaks, and the comment lines that start text. YAML
// starts a comment only after a blank, so a brace right before a "#"
// turns the comment into content.
func beforeContent(text, brace string) string {
	rest := strings.TrimLeft(text, " \t\r\n")
	for strings.HasPrefix(rest, "#") {
		end := strings.IndexAny(rest, "\r\n")
		if end < 0 {
			return text + brace
		}
		rest = strings.TrimLeft(rest[end:], " \t\r\n")
	}
	return text[:len(text)-len(rest)] + brace + rest
}

// entryComma writes comma, the "," before a pair of n, a flow mapping.
// The argument before is the end of the text that the formatter wrote
// before comma, as textEnd gives it.
//
// niceyaml: the parser refuses a comment line before a "," of a flow
// mapping. So niceyaml leaves such a line out of the tokens that the
// parser reads, and no node holds it. Go-yaml writes an empty line in its
// place, or nothing when the node that it formats holds a comment. When
// n stands in braces, the formatter writes the comment lines in their
// place, as unreadLead finds them, as it does before a "," of a flow
// sequence.
func (f *Formatter) entryComma(before string, n *ast.MappingNode, comma *token.Token) string {
	if n.Start == nil || n.Start.Type != token.MappingStartType {
		return f.origin(comma)
	}
	if f.unread == nil {
		f.unread = make(map[*token.Token]bool)
	}
	if !f.unread[comma] {
		f.unread[comma] = true
		f.claimLead(comma)
		defer delete(f.unread, comma)
	}
	return f.unreadLead(before, comma) + f.propOrigin(comma)
}

// closingBrace writes the end of n, a flow mapping, after inner, the part
// of the foot comment of n that comes before that end. The argument before
// is the text that the formatter wrote before them.
//
// niceyaml: the parser refuses a comment line before the "}" of a flow
// mapping or before a "," right before the "}". So niceyaml leaves such
// a line out of the tokens that the parser reads, and no node holds it.
// Go-yaml writes an empty line in its place, or nothing when the node
// that it formats holds a comment. The formatter writes the comment
// lines in their place, as unreadLead finds them, as it does before the
// "]" of a flow sequence. The text leaves out such a ",", as go-yaml's
// does. When comment lines come before the "," or the text before it
// ends its line, the formatter keeps the blanks before the ",".
func (f *Formatter) closingBrace(before string, n *ast.MappingNode, inner *ast.CommentGroupNode) string {
	end := n.End
	if end == nil || end.Type != token.MappingEndType {
		return f.formatCommentGroup(inner) + f.origin(end)
	}
	if f.unread == nil {
		f.unread = make(map[*token.Token]bool)
	}
	comma := trailingComma(end)
	for _, tk := range []*token.Token{comma, end} {
		if tk != nil && !f.unread[tk] {
			f.unread[tk] = true
			f.claimLead(tk)
			defer delete(f.unread, tk)
		}
	}
	var ret string
	if comma != nil {
		if _, ok := f.leadOf(comma); ok || endsWithLineBreak(before) {
			ret += f.unreadLead(before, comma)
			ret += strings.TrimSuffix(f.origin(comma), ",")
		}
	}
	ret += f.formatCommentGroup(inner)
	return ret + f.unreadLead(before+ret, end) + f.origin(end) + f.closingLineComment(yamlparse.ValueComment(n), n.Start, end)
}

// closingLineComment writes the comment after end, the closing bracket of
// a flow collection, on the line of end. The argument start is the opening
// bracket of the collection, and g is its comment group. The parser gives
// the comment lines between a flow collection and the `?`, the dash, or
// the colon before it to the collection, as in "?\n  # c\n  [a] # d\n: 1".
// It keeps the line comment of the collection after those lines, in one
// group. When g holds a comment on a line before start, closingLineComment
// writes a line comment that no node holds, as headLineComment finds it.
// formatScalar does the same for a scalar. The text of end does not hold a
// line break after it. Without the comment, the next entry of a block sequence
// joins the line of end, as in "-\n  # c\n  [a]  - b", and go-yaml refuses the
// text.
func (f *Formatter) closingLineComment(g *ast.CommentGroupNode, start, end *token.Token) string {
	if !commentAbove(g, start) {
		return ""
	}
	return f.headLineComment(end)
}

// formatFlowMappingEntry writes n, a pair of a flow mapping, as
// formatCommentsFirst writes it. The argument before is the end of the text
// that the formatter wrote before n, as textEnd gives it, and start is the
// first token of n, as flowEntryStart finds it.
//
// niceyaml: the parser refuses a comment line where a flow mapping
// expects a key. So niceyaml leaves such a line out of the tokens that
// the parser reads, and no node holds it. Go-yaml writes an empty line in its
// place, or nothing when the node that it formats holds a comment. The
// formatter writes the comment lines before start in their place, as
// unreadLead finds them. They follow the comments of n that come before
// its key, such as the line comment after the "," before n.
func (f *Formatter) formatFlowMappingEntry(before string, n *ast.MappingValueNode, start *token.Token) string {
	if start != nil && !f.unread[start] {
		f.claimLead(start)
	}
	lead := f.commentsBefore(n, getFirstToken(n.Key), false)
	var ret string
	for _, cm := range lead {
		ret += f.formatComment(cm)
	}
	if start != nil {
		if f.unread == nil {
			f.unread = make(map[*token.Token]bool)
		}
		if !f.unread[start] {
			f.unread[start] = true
			defer delete(f.unread, start)
		}
	}
	ret += f.unreadLead(before+ret, start)
	f.move(lead)
	ret += f.formatNode(n)
	f.unmove(lead)
	return ret
}

// flowEntryStart returns the first token of n, a pair of m, a flow
// mapping in braces. That is the token after the "{" or the "," before n
// that is not a comment. It returns nil when m does not start with a "{".
func flowEntryStart(m *ast.MappingNode, n *ast.MappingValueNode) *token.Token {
	tk := n.CollectEntry
	if tk == nil {
		if m.Start == nil || m.Start.Type != token.MappingStartType {
			return nil
		}
		tk = m.Start
	}
	tk = tk.Next
	for tk != nil && tk.Type == token.CommentType {
		tk = tk.Next
	}
	return tk
}

// keyLineStart returns the blanks and the line break that n, a block
// mapping, lacks before its first key when that key is an explicit key.
// The scanner of internal/yamlscan gives the blanks and the line break
// before such a `?` to the text of the `?`, as in "\n  ?" for
// "w:\n  ? a". A `?` whose text lacks them follows the token before it,
// as in "w:? a" for "w:\n  ? a" and ":? a" for ": ? a".
//
// When the `?` stands below the token before it, keyLineStart returns a
// line break and the indent of the `?`. The text of some tokens, such as
// a tag, ends with the line break, and keyLineStart then returns only the
// indent. When the `?` follows the colon of a value on its line,
// keyLineStart returns a space for each column between them, less the
// blanks that the text of the `?` holds. The text of a dash or of a `?`
// before the mapping keeps its blank.
//
// keyLineStart returns "" when the text of the `?` starts with a line
// break, as it does after a comment, and when the `?` starts an entry of
// a flow collection. It also returns "" for a `?` that the parser adds
// without text, as it does for a flow collection key.
func (f *Formatter) keyLineStart(n *ast.MappingNode) string {
	if len(n.Values) == 0 {
		return ""
	}
	key, ok := n.Values[0].Key.(*ast.MappingKeyNode)
	if !ok || key.Start == nil || key.Start.Position == nil || strings.TrimSpace(key.Start.Origin) == "" {
		return ""
	}
	tk := key.Start
	prev := tk.Prev
	if prev == nil || prev.Position == nil || opensFlowEntry(prev) {
		return ""
	}
	text := tk.Origin
	if !f.existsComment {
		text = f.textOf(tk)
	}
	lead := leadingBlanks(text)
	if prev.Position.Line >= tk.Position.Line {
		if prev.Type != token.MappingValueType {
			return ""
		}
		gap := tk.Position.Column - prev.Position.Column - 1
		return strings.Repeat(" ", max(gap-len(lead), 0))
	}
	if strings.ContainsAny(lead, "\r\n") {
		return ""
	}
	before := strings.TrimRight(prev.Origin, " \t")
	indent := tk.Position.Column - 1 - len(lead)
	if !endsLine(before) {
		return f.lineBreakAfter(prev, "") + strings.Repeat(" ", max(indent, 0))
	}
	return strings.Repeat(" ", max(indent-(len(prev.Origin)-len(before)), 0))
}

// opensFlowEntry reports whether tk, the token before a `?`, starts an
// entry of a flow collection.
func opensFlowEntry(tk *token.Token) bool {
	switch tk.Type {
	case token.SequenceStartType, token.MappingStartType, token.CollectEntryType:
		return true
	default:
		return false
	}
}

// splitFlowComment splits g, the comment group of n, a flow collection,
// by the place of each comment in the document. It returns three groups.
// The first holds the comments before the opening bracket of n. The second
// holds those between the brackets, and the third holds the others. Each
// group is nil when it does not hold a comment.
//
// The group of a flow collection can hold the comment lines above the
// collection, the comment after its opening bracket, and the comment after
// its closing bracket. Go-yaml writes the whole group after the closing
// bracket. A comment ends with its line break. So in another flow
// collection, the next "]", "}", or "," then starts a line at column 0.
// The parser refuses that text under a block node.
func splitFlowComment(g *ast.CommentGroupNode, n ast.Node) (above, inside, after *ast.CommentGroupNode) {
	var start, end *token.Token
	switch nn := n.(type) {
	case *ast.SequenceNode:
		start, end = nn.Start, nn.End
	case *ast.MappingNode:
		start, end = nn.Start, nn.End
	}
	if g == nil || start == nil || end == nil {
		return nil, nil, g
	}
	above, rest := splitCommentGroup(g, start)
	if rest == nil {
		return above, nil, nil
	}
	inside, after = splitCommentGroup(rest, end)
	return above, inside, after
}

// enterBlock sets the block column of the formatter to the column of n, a
// block collection, and returns a function that restores the column. A
// mapping whose first pair is movedPair stands at movedColumn in the text.
func (f *Formatter) enterBlock(n ast.Node) func() {
	block := f.block
	if tk := getFirstToken(n); tk != nil {
		f.block = tk.Position.Column - 1
	}
	if m, ok := n.(*ast.MappingNode); ok && len(m.Values) > 0 && m.Values[0] == f.movedPair {
		f.block = f.movedColumn
	}
	return func() { f.block = block }
}

// enterEntry counts, in following, a block collection whose entry the
// formatter writes next. The argument more reports whether another entry
// of the collection follows that entry. enterEntry returns a function that
// restores the count.
func (f *Formatter) enterEntry(more bool) func() {
	if !more {
		return func() {}
	}
	f.following++
	return func() { f.following-- }
}

// splitCommentGroup splits the comments of g at tk. It returns a group of
// the comments that come before tk in the document, and a group of the
// others. Each group is nil when it does not hold a comment.
func splitCommentGroup(g *ast.CommentGroupNode, tk *token.Token) (*ast.CommentGroupNode, *ast.CommentGroupNode) {
	var before, after []*ast.CommentNode
	for _, cm := range g.Comments {
		if cm.Token.Position.Offset < tk.Position.Offset {
			before = append(before, cm)
		} else {
			after = append(after, cm)
		}
	}
	if len(before) == 0 {
		return nil, g
	}
	return commentGroup(before), commentGroup(after)
}

// formatCommentsFirst writes n, a node whose text starts at tk, with each
// comment of n that comes before tk in the document ahead of the text of
// n. It leaves that comment out of the text of n.
//
// The parser gives a comment between two entries of a flow collection to a
// node of the later entry. That node can be the value of a pair or the
// node of a sequence entry. It also gives the comment lines between the
// `?` of an explicit key and the node of the key to that node. Go-yaml
// writes such a comment after the text of the node. In a flow collection,
// the line break of the comment then ends the line of the node. So the
// closing bracket of the collection starts a line at column 0. The parser
// refuses that text when the collection sits under a block node. Under a
// `?`, the comment moves below the node of the key.
func (f *Formatter) formatCommentsFirst(n ast.Node, tk *token.Token) string {
	lead := f.commentsBefore(n, tk, false)
	var ret string
	for _, cm := range lead {
		ret += f.formatComment(cm)
	}
	f.move(lead)
	ret += f.formatNode(n)
	f.unmove(lead)
	return ret
}

// move marks cms as comments that the formatter wrote ahead of the node
// that holds them.
func (f *Formatter) move(cms []*ast.CommentNode) {
	if len(cms) > 0 && f.moved == nil {
		f.moved = make(map[*token.Token]bool)
	}
	for _, cm := range cms {
		f.moved[cm.Token] = true
	}
}

// unmove clears the marks that move set on cms.
func (f *Formatter) unmove(cms []*ast.CommentNode) {
	for _, cm := range cms {
		delete(f.moved, cm.Token)
	}
}

// commentsBefore returns the comments that the nodes of n hold and that
// come before tk in the document, in the order of the document. It skips
// the entries of each collection under n unless entries is true, and it
// leaves out the comments that the formatter has moved already.
func (f *Formatter) commentsBefore(n ast.Node, tk *token.Token, entries bool) []*ast.CommentNode {
	if n == nil || tk == nil {
		return nil
	}
	var cms []*ast.CommentNode
	ast.Walk(commentVisitor{entries: entries, visit: func(g *ast.CommentGroupNode) {
		for _, cm := range g.Comments {
			if cm != nil && cm.Token != nil && !f.moved[cm.Token] &&
				cm.Token.Position.Offset < tk.Position.Offset {
				cms = append(cms, cm)
			}
		}
	}}, n)
	sort.SliceStable(cms, func(i, j int) bool {
		return cms[i].Token.Position.Offset < cms[j].Token.Position.Offset
	})
	return cms
}

// commentVisitor is an [ast.Visitor] that calls visit with each comment
// group that it visits.
type commentVisitor struct {
	visit func(*ast.CommentGroupNode)
	// entries reports whether the visitor visits the entries of each
	// collection.
	entries bool
}

// Visit calls the visit function of v with n when n is a comment group.
// For a collection, it calls the function with the comment of the
// collection. It visits the entries of the collection only when
// v.entries is true. The parser gives a comment between two entries to a
// node of the later entry, never to an entry of a nested collection. The
// formatter handles each entry of a nested flow collection with its own
// call to formatCommentsFirst.
//
// The parser moves some comments of the value of a pair to the foot
// comment of the pair, as yamlparse.ValueComment describes. Visit calls
// the visit function with those comments too, as comments of the value.
func (v commentVisitor) Visit(n ast.Node) ast.Visitor {
	switch nn := n.(type) {
	case *ast.CommentGroupNode:
		v.visit(nn)
		return v
	case *ast.MappingNode:
		if !v.entries {
			if g := yamlparse.ValueComment(nn); g != nil {
				v.visit(g)
			}
			return nil
		}
	case *ast.SequenceNode:
		if !v.entries {
			if g := yamlparse.ValueComment(nn); g != nil {
				v.visit(g)
			}
			return nil
		}
	}
	// niceyaml: the walk visits the comment group that n holds. The
	// comments that the parser moved off n follow the first comment of
	// that group.
	if g := yamlparse.ValueComment(n); g != nil && g != n.GetComment() {
		v.visit(commentGroup(g.Comments[1:]))
	}
	return v
}

// commentGroup returns a comment group of cms, or nil when cms is empty.
func commentGroup(cms []*ast.CommentNode) *ast.CommentGroupNode {
	if len(cms) == 0 {
		return nil
	}
	return &ast.CommentGroupNode{BaseNode: &ast.BaseNode{}, Comments: cms}
}

// formatTag writes n with the comment lines above it, as headComment
// writes them.
func (f *Formatter) formatTag(n *ast.TagNode) string {
	defer f.quoteUnder(n)()
	return f.headComment(n.Comment, n.Start) + f.formatTagBody(n)
}

// quoteUnder makes origin write the scalar under n, a tag, double-quoted
// when quotedScalar reports it, or as the text that taggedText returns for
// n. It also puts the "<<" key that flowMergeKey returns into mergeKey. The
// returned function restores the fields.
func (f *Formatter) quoteUnder(n *ast.TagNode) func() {
	prev, prevText := f.quoted, f.quotedText
	if tk := quotedScalar(n); tk != nil {
		f.quoted, f.quotedText = tk, ""
	} else if text, ok := taggedText(n); ok {
		f.quoted, f.quotedText = nodeUnderProps(n).GetToken(), text
	}
	restore := f.quoteMergeKey(f.flowMergeKey(n))
	return func() {
		restore()
		f.quoted, f.quotedText = prev, prevText
	}
}

// taggedText returns the text that the formatter writes in place of the
// string or the block scalar under tag, past its anchors. Under a tag that
// binaryTag reports, it returns the text of spacedBase64. Under an integer or
// a float tag, it returns the text of quotedNumber. It reports false for every
// other scalar and tag. That includes a tag that customStringTag reports,
// because the decoder reads the scalar under it as a string.
func taggedText(tag *ast.TagNode) (string, bool) {
	if customStringTag(tag) {
		return "", false
	}
	switch yamlscan.NodeTag(tag) {
	case token.BinaryTag:
		return spacedBase64(nodeUnderProps(tag))
	case token.IntegerTag, token.FloatTag:
		return quotedNumber(nodeUnderProps(tag))
	}
	return "", false
}

// quotedNumber returns the string of node, a scalar under an integer or a float
// tag. It reports true when the string spells a number that go-yaml can misread
// in a quoted scalar or a block scalar. Those numbers are a hexadecimal, an
// octal, or a binary integer, an infinity, a NaN, and a number that holds "_".
// The text then holds the number without quotes. niceyaml: go-yaml reads the
// string of such a scalar with strconv.Atoi or strconv.ParseFloat, and it drops
// the error. So it reads "!!int \"0x10\"", "!!int \"1_000\"", and
// "!!float \".inf\"" as 0. It reads "!!int \"017\"" as 17. It resolves a plain
// scalar before it applies the tag, so it reads "!!int 0x10" as 16. A number
// such as "12" or "1.5" keeps its quotes, because go-yaml reads it right with
// them.
func quotedNumber(node ast.Node) (string, bool) {
	var text string
	switch n := node.(type) {
	case *ast.StringNode:
		text = n.Value
	case *ast.LiteralNode:
		text = n.Value.Value
	}
	switch token.New(text, text, nil).Type {
	case token.HexIntegerType, token.OctetIntegerType, token.BinaryIntegerType, token.InfinityType, token.NanType:
		return text, true
	case token.IntegerType, token.FloatType:
		return text, strings.Contains(text, "_")
	}
	return "", false
}

// spacedBase64 returns the text that the formatter writes for node, a string
// or a block scalar under a binary tag, as compactBase64 returns it for the
// value of node. It reports false for any other node.
func spacedBase64(node ast.Node) (string, bool) {
	switch n := node.(type) {
	case *ast.StringNode:
		return compactBase64(n.Value)
	case *ast.LiteralNode:
		return compactBase64(n.Value.Value)
	}
	return "", false
}

// compactBase64 returns text, the string of a scalar under a binary tag, in
// double quotes and without its spaces, tabs, and line breaks. It reports
// false when text does not hold a space or a tab. niceyaml: the decoder
// ignores this white space. Go-yaml skips the line breaks, but it stops at a
// space or a tab without an error, so it reads "!!binary aGVs bG8=" as "hel".
// The value of a folded or plain scalar on several lines holds a space for
// each line break. The value of a literal block scalar keeps its line breaks,
// so its text keeps its lines, unless a line holds a space or a tab.
func compactBase64(text string) (string, bool) {
	if !strings.ContainsAny(text, " \t") {
		return "", false
	}
	return strconv.Quote(strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "").Replace(text)), true
}

// quotedScalar returns the token of the plain scalar under n, a tag, or
// under an anchor right under n, that the text writes double-quoted. It
// returns nil otherwise. niceyaml: the decoder reads a number, a bool, an
// infinity, or a NaN under a string tag as the text that the document
// writes, as in "0x10" for "!!str 0x10". Go-yaml resolves the plain
// scalar first and reads the string of the resolved value, as in "16".
// So the text writes such a scalar double-quoted when the two differ, as
// in "!!str \"0x10\"", which go-yaml reads as "0x10". A scalar whose text
// is the string of its value, such as "1" or "true", keeps its text.
//
// The decoder reads a null that the document writes under a string tag as
// its text too, as in "null" for "!!str null". Go-yaml reads it as "". So
// the text writes every such null double-quoted, as in "!!str \"null\"".
//
// The decoder also reads the text of a plain scalar under a tag that
// binaryTag reports. Go-yaml refuses each number, bool, and null there, such
// as "!!binary 1234". So the text writes all of them double-quoted, as in
// "!!binary \"1234\"" and "!!binary \"null\"". An implicit null has no text
// to quote, under either tag.
func quotedScalar(n *ast.TagNode) *token.Token {
	binary := binaryTag(n)
	if !binary && !stringTag(n) {
		return nil
	}
	value := n.Value
	if anchor, ok := value.(*ast.AnchorNode); ok {
		value = anchor.Value
	}
	switch value.(type) {
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
	case *ast.NullNode:
		if isImplicitNull(value) {
			return nil
		}
	default:
		return nil
	}
	scalar, ok := value.(ast.ScalarNode)
	tk := value.GetToken()
	if !ok || tk == nil || tk.Type == token.SingleQuoteType || tk.Type == token.DoubleQuoteType {
		return nil
	}
	if !binary && fmt.Sprint(scalar.GetValue()) == tk.Value {
		return nil
	}
	return tk
}

// indicatorScalar returns the token of the plain scalar that node holds, past
// its anchors and tags, when loneIndicator reports that scalar or its text
// ends in a colon. It returns nil otherwise. niceyaml: a flow sequence can
// hold a plain ":", as in "[&x :]". A key can end in a colon, as in
// "&x a:: 1", and it can be a plain "-" or "?", as in "&x -: 1". The text can
// write such a scalar in another place, as its root or for an alias. There, a
// reader takes the colon, the "-", or the "?" for an indicator in block text,
// as in "q: :" and "- -". So the text writes the scalar double-quoted, as in
// "q: \":\"" and "- \"-\"".
func indicatorScalar(node ast.Node) *token.Token {
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		case *ast.StringNode:
			if tk := n.Token; tk != nil && tk.Type == token.StringType && (loneIndicator(tk.Value) || strings.HasSuffix(tk.Value, ":")) {
				return tk
			}
			return nil
		default:
			return nil
		}
	}
}

// loneIndicator reports whether text is a "-" or a "?". Both are plain
// scalars only right before the colon of a pair, as in "-: 1". In every
// other place, niceyaml reads them as an indicator or refuses them.
func loneIndicator(text string) bool {
	return text == "-" || text == "?"
}

// formatTagBody writes n without the comment lines above it.
func (f *Formatter) formatTagBody(n *ast.TagNode) string {
	if f.mergeKeyBeforeContinuedValue(n) {
		// niceyaml: go-yaml refuses a tagged "<<" key, or a longer key
		// such as "b<<", before a continued value, as
		// mergeKeyBeforeContinuedValue describes. So the formatter writes
		// the key without the tag, and flowPlain quotes its scalar.
		if text, ok := f.aliasWithoutTag(n); ok {
			return text
		}
	}
	if f.aliasThroughTag(n) {
		// niceyaml: the decoder reads the alias under such a tag as the
		// alias alone, as aliasThroughTag describes. So the formatter
		// writes the alias without the tag.
		if text, ok := f.aliasWithoutTag(n); ok {
			return text
		}
	}
	if f.liftsAliasTag(n) {
		// niceyaml: the alias writes the tag right before the scalar
		// of its anchor, in place of the props of the anchor, as
		// liftsAliasTag describes. The tag leaves its own place.
		f.aliasTag = n
		text, ok := f.aliasWithoutTag(n)
		f.aliasTag = nil
		if ok {
			return text
		}
	}
	if anchor, ok := n.Value.(*ast.AnchorNode); ok && customStringTag(n) {
		if null, ok := anchor.Value.(*ast.NullNode); ok && outsideParse(null) {
			if f.anchoredKeyBeforeContinuedValue(anchor) {
				// niceyaml: on an implicit key before a continued value,
				// the formatter writes `""` without the anchor and the tag,
				// as anchoredKeyBeforeContinuedValue describes. Go-yaml
				// refuses the anchor there, and it refuses a tagged key
				// too, as in "!t \"\" : |". It reads `"" : |` with the
				// key "", as the decoder reads the key of the document.
				return leadingBlanks(f.origin(n.Start)) + f.headComment(anchor.Comment, anchor.Start) + `""`
			}
			// niceyaml: the decoder reads the null under such a tag as
			// "". The formatter writes the anchor first and the text of
			// customStringText after it, as in
			// "&x !<tag:x,2000:int> \"\"". Go-yaml reads "&x null" as a
			// null.
			start := leadingBlanks(f.origin(n.Start))
			text := f.anchorWithValue(anchor, null, f.customStringText(n))
			if anchor.Start.Position.Line == n.Start.Position.Line {
				// The anchor takes the column of the tag, so the key of
				// "!!int  &x : 1" keeps its column in its mapping.
				text = strings.TrimLeft(text, " \t")
			}
			return start + f.headComment(anchor.Comment, anchor.Start) + text
		}
	}
	if anchor, ok := n.Value.(*ast.AnchorNode); ok && f.tagKeyBeforeBlockScalar(n) {
		// niceyaml: an anchor after the tag holds the default value of
		// the tag, which formatAnchor writes after its name. On an
		// implicit key before a block scalar, the formatter writes the
		// tag alone without the anchor, as tagKeyBeforeBlockScalar
		// describes. colonText writes the blanks between the tag and the
		// colon. An anchor with content, as in "!!int &x 1 : |", and the
		// text of an alias of the anchor, which stands in a value, take
		// the other branches.
		return leadingBlanks(f.origin(n.Start)) + f.bareKeyTag(n, true) +
			f.formatCommentGroup(nameGroup(anchor))
	}
	if anchor, ok := n.Value.(*ast.AnchorNode); ok && f.flow == 0 && collectionTag(n) && emptyAnchor(anchor) &&
		anchor.Start.Position.Line > n.Start.Position.Line {
		// niceyaml: the text keeps the lines and the comments between a
		// collection tag and an anchor alone, as
		// formatCollectionTagAboveNull describes.
		return f.formatCollectionTagAboveNull(n, anchor)
	}
	if anchor, ok := n.Value.(*ast.AnchorNode); ok && emptyAnchor(anchor) {
		// An anchor alone after a tag other than a secondary scalar tag
		// holds a null outside the tokens of the parse. The formatter
		// writes "null" after the name of that anchor. A tag before an
		// anchor types the scalar after the anchor, so the text
		// "!t &x null" reads as the string "null". The formatter leaves
		// out the tag, as formatTag does for a tag without content in a
		// flow collection.
		if stringTag(n) || binaryTag(n) {
			// niceyaml: the decoder reads the null under a string tag as
			// "" and under a binary tag as empty bytes, but go-yaml reads
			// "&x null" as a null. So the formatter writes the text of
			// tagNullText after the name in place of "null", as the key
			// of the anchor and an alias inside the text write it. An
			// alias of the anchor that the formatter follows writes this
			// node too.
			return leadingBlanks(f.origin(n.Start)) + f.headComment(anchor.Comment, anchor.Start) +
				f.anchorWithValue(anchor, anchor.Value.(*ast.NullNode), f.tagNullText(n))
		}
		start := leadingBlanks(f.origin(n.Start))
		text := f.formatAnchor(anchor)
		if anchor.Start.Position.Line == n.Start.Position.Line {
			// niceyaml: the anchor takes the column of the tag, so the
			// text leaves out the blanks between the two. With them, the
			// key of "!!map  &x : 1" stands to the right of the other keys
			// of its mapping.
			text = strings.TrimLeft(text, " \t")
		}
		return start + text
	}
	if anchor, ok := n.Value.(*ast.AnchorNode); ok && f.spelledStringDefault(n) {
		// niceyaml: the anchor holds the default value of the tag, and
		// formatAnchor writes `""` after its name. The formatter leaves
		// out the tag, as spelledStringDefault describes.
		return leadingBlanks(f.origin(n.Start)) + f.formatAnchor(anchor)
	}
	if tag, ok := f.emptySequenceTag(n); ok {
		// The text of one item starts outside every flow collection, so
		// the formatter writes "[]" after such a tag at any flow depth.
		// The line comment of the tag follows the "[]".
		return tag + f.flowTagComment(n) + f.formatNode(n.Value)
	}
	if f.flow == 0 && f.implicitKey > 0 && f.bareTagKeyBeforeColon(n) {
		// niceyaml: go-yaml refuses the bare tag of such a key in
		// every layout, as bareTagKeyBeforeColon describes.
		if text, ok := f.explicitKeyBeforeColon(n); ok {
			return text
		}
	}
	if f.flow > 0 {
		// The parser keeps the value of a tag without content outside
		// the tokens of the parse. So the text of the parse ends at the
		// tag, and go-yaml refuses such a tag before most flow
		// indicators. After a secondary scalar tag, the formatter writes
		// the default value of the tag. In place of any other tag, it
		// writes "null". Go-yaml reads a scalar under a custom tag as a
		// string, and it refuses a null under "!!map" or "!!set".
		if text, ok := tagDefault(n.Value); ok {
			return f.tagWithDefault(n, text, f.flowTagComment(n))
		}
		if null, ok := n.Value.(*ast.NullNode); ok && outsideParse(null) {
			tag := f.origin(n.Start)
			lead := tag[:len(tag)-len(strings.TrimLeft(tag, " \t\r\n"))]
			trimmed := strings.TrimRight(tag, " \t\r\n")
			value := "null"
			if customStringTag(n) {
				// niceyaml: the decoder reads the null under such a tag
				// as "", and go-yaml reads "null" as a null.
				value = f.customStringText(n)
			}
			return lead + value + tag[len(trimmed):] + f.flowTagComment(n) + f.formatCommentGroup(null.Comment)
		}
	} else if text, ok := tagDefault(n.Value); ok && (n.Value.GetToken().Next.Type != token.MappingValueType || explicitKey(n) || keyBeforeColon(n) || f.expandsAlias(n)) {
		// The text of one entry of a flow collection needs the default
		// value of a secondary scalar tag too. So the formatter writes
		// that value outside a flow collection as well, as formatAnchor
		// does after an anchor. Without the value, the text "!!binary"
		// reads as a null, and go-yaml refuses a null under "!!binary".
		// The line comment of the tag follows the value. An explicit
		// key takes the value too, as in "? !!str \"\"\n# c\n: 2".
		// A tag right before the colon on its line takes the default
		// value too, as keyBeforeColon describes. niceyaml: the text of
		// an alias of the anchor of a key before a block scalar stands in
		// a value, as expandsAlias reports, so it takes the default value
		// too. Go-yaml refuses the null of the text "w: !!binary ".
		return f.tagWithDefault(n, text, f.tagLineComment(n))
	} else if _, ok := tagDefault(n.Value); ok {
		// An implicit key before a block scalar keeps the tag alone.
		// The formatter does not write the text that it keeps for the
		// token of the default value. That text can be "null" with no
		// blank ahead, as formatAnchorBody describes. Go-yaml refuses
		// such a value after a comment, as in "!!null # c\nnull: 1". It
		// also refuses a tag with content before a block scalar, as in
		// "!!null null: # c\n  |".
		return f.propOrigin(n.Start) + f.tagLineComment(n) + f.formatCommentGroup(yamlparse.ValueComment(n.Value))
	} else if null, ok := n.Value.(*ast.NullNode); ok && outsideParse(null) {
		// A tag without content at the end of the document holds a null
		// outside the tokens of the parse. Its text " null" follows the
		// line break after the tag, where "null" alone reads as a new
		// key. The formatter leaves out the text of the null, as it
		// does without comments. The line comment of the tag holds the
		// line break after the tag.
		tag, value := f.propOrigin(n.Start), f.tagValue(n.Start)
		if i := strings.Index(tag, value); i >= 0 && customStringTag(n) {
			// niceyaml: the decoder reads the null under such a tag as
			// "", and go-yaml reads the tag without content as a null. So
			// the formatter writes the text of customStringText in the
			// place of the tag.
			tag = tag[:i] + f.customStringText(n) + tag[i+len(value):]
		} else if i >= 0 && replacedNull(n) {
			// niceyaml: go-yaml refuses a binary tag without content, as
			// in "a: !!binary". So the formatter writes the text of
			// nullText in the place of the tag, as it does for a null
			// key.
			tag = tag[:i] + f.nullText(n) + tag[i+len(value):]
		} else if i >= 0 && stringTag(n) {
			// niceyaml: the decoder reads the null under a string tag
			// as "". Go-yaml reads the tag without content as a null
			// unless the tag is spelled "!!str". Outside a flow
			// collection, it reads "!!str" without content as "" only
			// at the end of the text, and it refuses "a: !!str\nb: 1"
			// and "- !!str\n- 1". So the formatter writes `""` in the
			// place of the tag in every spelling, as it does for a
			// null key.
			tag = tag[:i] + `""` + tag[i+len(value):]
		} else if i >= 0 && f.implicitKey == 0 && f.following > 0 {
			// niceyaml: go-yaml reads the entry after a tag without
			// content as the content of the tag, so it reads
			// "a: !t\nb: 1" as {a: {b: 1}}. So the formatter writes the
			// text of blockNullText in the place of the tag. At the end of
			// the text, go-yaml reads a tag alone as a null. So a tag there
			// keeps its text.
			tag = tag[:i] + blockNullText(value) + tag[i+len(value):]
		}
		return tag + f.tagLineComment(n) + f.formatCommentGroup(null.Comment)
	}
	if f.flow == 0 {
		if tagAboveNode(n) {
			return f.formatTagAboveNode(n)
		}
		if column, merge, ok := f.collectionTagBeforeKey(n); ok {
			// niceyaml: the key of the mapping starts the next line, and a
			// plain "<<" key takes quotes, as collectionTagBeforeKey
			// describes.
			defer f.quoteMergeKey(merge)()
			return f.tagAboveKey(n, f.propOrigin(n.Start), column) +
				strings.TrimLeft(f.formatNode(n.Value), " \t")
		}
		// The line comment of a tag holds the line break after the tag.
		// Go-yaml leaves the comment out, and with it the line break
		// before a block collection under the tag, when the node holds a
		// comment.
		return f.joinTagNode(n, f.tagLineComment(n))
	}
	if f.implicitKey == 0 && tagAboveNode(n) {
		// Go-yaml reads the node under the `?` of a flow key only on the
		// line of its tag, as the parser does in a block key.
		return f.formatTagAboveNode(n)
	}
	// Inside a flow collection, the line comment holds the line break after
	// the tag too. Without the comment, the tag and its node run together
	// on one line.
	return f.joinTagNode(n, f.flowTagComment(n))
}

// collectionTag reports whether n is a !!map, !!set, !!seq, or !!omap tag,
// in any spelling that names the tag of the YAML core schema, such as
// "!<tag:yaml.org,2002:map>", or "!e!map" under
// "%TAG !e! tag:yaml.org,2002:".
func collectionTag(n *ast.TagNode) bool {
	switch yamlscan.NodeTag(n) {
	case token.MappingTag, token.SetTag, token.SequenceTag, token.OrderedMapTag:
		return true
	}
	return false
}

// formatCollectionTagAboveNull writes n, a collection tag in a block
// context, and anchor, its node. The anchor stands on a later line and holds
// a null that the document leaves out, as in "a: !!map # c\n  &x". Go-yaml
// refuses a collection tag before an anchor, and it refuses "&x null" under
// one. So the text leaves out the tag, and "null" follows the name of the
// anchor, as in "a: # c\n  &x null". The line comment of the tag and the
// comment lines above the anchor keep their lines.
func (f *Formatter) formatCollectionTagAboveNull(n *ast.TagNode, anchor *ast.AnchorNode) string {
	text, value := f.propOrigin(n.Start), f.tagValue(n.Start)
	comment := f.tagLineComment(n)
	if i := strings.Index(text, value); i >= 0 && comment == "" {
		// Without a comment after the tag, the blanks around the tag end its
		// line. So the text leaves them out.
		text = strings.TrimRight(text[:i], " \t") + strings.TrimLeft(text[i+len(value):], " \t")
	} else if i >= 0 {
		text = f.dropProp(text, i, n.Start) + comment
	}
	return text + f.formatAnchor(anchor)
}

// aliasThroughTag reports whether n is a tag right before an alias that
// the formatter writes out as the node of its anchor. The decoder reads
// such an alias as if n were not there. It honors only a secondary
// scalar tag, such as "!!int" or "!!str", and a "!!" tag of a %TAG
// directive with a custom prefix. So it reads "a: &x 1\nc: !t *x" as
// {a: 1, c: 1}. Go-yaml and the decoder read the text "c: !t 1" with c
// as the string "1". They refuse "c: !t !!int 1". So the text of such an
// alias leaves out the tag.
//
// The decoder honors a "!!" tag of a %TAG directive with a custom prefix
// only on a scalar. It reads an alias of a collection under such a tag as
// the collection. So the text of an alias of a collection leaves out that
// tag too, as in "c:\n  b: 1" for "c: !!u *x" when x anchors {b: 1}. The
// anchor can hold another alias of the collection, as in "&y !!u *x", so
// aliasOfCollection follows each alias on the way. Go-yaml and the decoder
// refuse a text with two tags on the collection, such as
// "!<tag:x,2000:u> !<tag:x,2000:w> [1]" for "!!u *x" when x anchors
// "!!w [1]". The decoder reads an alias inside the content of its own
// anchor as a null and not as the collection, so liftsAliasTag reports the
// tag of such an alias.
//
// Under a merge key, the decoder reads the entries of an alias of a
// collection under any tag, also under a core scalar tag such as "!!str".
// It refuses such a tag before a collection elsewhere. So the text of the
// value of a merge key leaves out the tag, as in "<<: !!map {k: 1}" for
// "<<: !!str *x" when x anchors "!!map {k: 1}". The same holds for each
// alias in a sequence under a merge key. Go-yaml refuses a core scalar tag
// before a collection there too.
//
// The text also leaves out that tag before an alias of a scalar under a
// binary tag, which the decoder reads as bytes and not as a string. So
// under "%TAG !! tag:x,2000:", "c: !!u *x" gives "c: !!binary aGk=" when x
// anchors "!<tag:yaml.org,2002:binary> aGk=".
func (f *Formatter) aliasThroughTag(n *ast.TagNode) bool {
	alias, ok := n.Value.(*ast.AliasNode)
	if !ok || f.anchorNodeMap == nil {
		return false
	}
	if throughTag(n) {
		return true
	}
	end := f.aliasScalar(alias)
	_, null := end.node.(*ast.NullNode)
	if (f.underMerge || customStringTag(n) && !null) && f.aliasOfCollection(alias) {
		return true
	}
	return end.ok && customStringTag(n) && end.tag != nil && yamlscan.NodeTag(end.tag) == token.BinaryTag
}

// aliasOfCollection reports whether alias leads to a mapping or a
// sequence, through every anchor, tag, and other alias on the way. It
// returns false for a chain of aliases that loops.
//
// The formatter calls aliasOfCollection at each level of a chain of
// aliases, so aliasOfCollection keeps its result in collections under the
// key of each anchor that it followed. It keeps false for each of them
// during the walk, which ends a loop.
func (f *Formatter) aliasOfCollection(alias *ast.AliasNode) bool {
	if f.collections == nil {
		f.collections = map[string]bool{}
	}
	var keys []string
	found := false
	for alias != nil {
		key := f.aliasKey(alias)
		if kept, ok := f.collections[key]; ok {
			found = kept
			break
		}
		f.collections[key] = false
		keys = append(keys, key)
		target := nodeUnderProps(f.anchorNodeMap[key])
		found = collectionNode(target)
		alias, _ = target.(*ast.AliasNode)
	}
	for _, key := range keys {
		f.collections[key] = found
	}
	return found
}

// aliasWithoutTag writes n, a tag right before an alias, without the tag,
// as dropProp drops a tag, and the alias after it. The text keeps the line
// comment of the tag. A tag that the alias writes itself, as aliasTag holds
// it, also leaves its own place this way. The text of the tag ends with the
// blanks after it, or with the indent of its line when the tag starts the
// line. So aliasWithoutTag leaves out the blanks at the start of the text of
// the alias on that line, and an alias key in "!t  *x : 1" takes the column
// of its tag. When a line break ends the text of the tag, those blanks are
// the indent of the alias, so the text keeps them. Before a line break, such
// as the one that starts a block collection, aliasWithoutTag leaves out the
// blanks of the tag too. It returns false when the text of the tag does not
// hold the tag.
func (f *Formatter) aliasWithoutTag(n *ast.TagNode) (string, bool) {
	tag := f.propOrigin(n.Start)
	i := strings.Index(tag, f.tagValue(n.Start))
	if i < 0 {
		return "", false
	}
	comment := f.tagLineComment(n)
	if f.flow > 0 {
		comment = f.flowTagComment(n)
	}
	head, body := f.dropProp(tag, i, n.Start)+comment, f.formatNode(n.Value)
	if comment == "" && (head == "" || strings.HasSuffix(head, " ") || endsLine(head) && !endsLine(tag)) {
		body = strings.TrimLeft(body, " \t")
		if strings.HasPrefix(body, "\n") || strings.HasPrefix(body, "\r") {
			head = strings.TrimRight(head, " \t")
		}
	}
	return head + body, true
}

// liftsAliasTag reports whether the formatter writes n, a tag right before
// an alias that aliasThroughTag does not report, right before the scalar
// that the alias writes out. The anchor of the alias holds that scalar
// under its props, as aliasScalar finds it. The text of the alias then
// leaves out the props of the anchor, and the alias writes n in their
// place, as aliasTag tells it to. The decoder honors the tag of the alias
// and not the tags of the anchor. So that holds when the anchor holds a
// tag of its own, as in "a: &x !t 1\nc: !!int *x". Go-yaml and the
// decoder refuse the text with two tags, as in "c: !!int  !t 1". They read
// "c: !!int 1" as the decoder reads the alias. The same holds for an
// implicit key, as in "!!int *x : 3". It holds too for an anchor whose node
// is an alias under a tag that the decoder reads as the alias alone, as in
// "b: &y !t *x\nc: !!int *y". It holds too for an anchor whose node is an
// alias under a tag that emptyNullTag reports, as overString describes. So
// "b: &y !!str *x\nc: !!str *y" gives "c: !!str \"1\"" when x anchors 1. An
// alias under any other core tag of a scalar converts the value of its
// anchor, as overCore describes. So "b: &y !!int *x\nc: !!str *y" gives
// "c: !!str \"1\"" too. The same holds for an alias under the core tag of
// nulls, as overNull describes, when n is a string tag, a null tag, or a
// binary tag. In flow text, the alias writes a block scalar of the anchor
// double-quoted after n, as formatFlow writes a block scalar. It holds too when
// liftedScalar writes a string in place of the scalar, also for an anchor
// without a tag. So "a: &x 0x10\nc: !!str *x" gives "c: !!str \"16\"", which
// both readers read as the decoder reads the alias.
//
// It also holds for an alias of a null under a tag that customStringTag
// reports. The decoder reads the alias as "". Go-yaml and the decoder read
// "c: !<tag:x,2000:u> null" as {c: "null"}. So the alias writes the text
// of customStringText in place of the tag and the null, as in "c: \"\"".
// The same holds for an alias of a null under a tag that stringTag
// reports, as in "a: &x null\nc: !!str *x", which gives
// "c: !!str \"\"". A null or a block scalar under a core tag of the
// anchor, such as "!!binary", gives the string that liftedScalar finds,
// after n. So "a: &x !!binary\nc: !!str *x" gives "c: !!str \"[]\"". A
// written null under a core string tag of the anchor holds its text, so
// "a: &x !!str null\nc: !!str *x" gives "c: !!str \"null\"". A collection
// tag of the anchor without content, such as "!!seq", holds a null, so
// "a: &x !!seq\nc: !!str *x" gives "c: !!str \"\"".
//
// It also holds for an alias of a null under the core tag of nulls or of
// binary data. The decoder reads such an alias as a null or as empty bytes,
// also when the anchor holds a tag without content. So
// "a: &x !!map\nc: !!null *x" gives "c: !!null null", and
// "a: &x !t\nc: !!binary *x" gives "c: !!binary \"\"". Under the tag of
// binary data, the same holds for an alias of any scalar under the core tag
// of nulls. It holds too for a number or a bool without a tag, and for a
// written null, a number, or a bool under an anchor tag that textTag
// reports. So "a: &x !!null aGk=\nc: !!binary *x" gives
// "c: !!binary \"\"", and "a: &x !t null\nc: !!binary *x" gives
// "c: !!binary \"null\"", as binaryText describes.
//
// The decoder reads an alias inside the content of its own anchor as a
// null, so the rules for a null hold for such an alias too. So the text of
// v in "v: &v {k: !!str *v}" is "{k: !!str \"\"}".
//
// It also holds for a secondary scalar tag, such as "!!int", before an
// alias of a block scalar whose header stands below the line of its anchor.
// Go-yaml refuses a header on the line below such a tag, as headerBelow
// describes. So "a: &x\n  |-\n  12\nc: !!int *x" gives
// "c: !!int |-\n  12".
func (f *Formatter) liftsAliasTag(n *ast.TagNode) bool {
	alias, ok := n.Value.(*ast.AliasNode)
	if !ok || f.anchorNodeMap == nil || f.aliasThroughTag(n) {
		return false
	}
	end := f.aliasScalar(alias)
	if !end.ok {
		return false
	}
	text, ok := liftedScalar(n, end)
	if !ok {
		return false
	}
	switch end.node.(type) {
	case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode,
		*ast.NullNode, *ast.InfinityNode, *ast.NanNode, *ast.LiteralNode, *ast.MergeKeyNode:
	default:
		return false
	}
	if _, ok := end.node.(*ast.NullNode); ok {
		return text != ""
	}
	if end.tagged || text != "" {
		return true
	}
	if f.flow > 0 || !secondaryScalarTag(f.tagValue(n.Start)) {
		return false
	}
	lit, ok := end.node.(*ast.LiteralNode)
	if !ok {
		return false
	}
	prev := lit.Start.Prev
	return prev != nil && prev.Position.Line < lit.Start.Position.Line
}

// aliasScalar returns the node that alias reads, under the props of its
// anchor, and the tag right before that node, or nil. When that node is
// an alias under tags that throughTag reports, aliasScalar follows it to
// the node of its own anchor, as the decoder reads such an alias. It
// follows an alias under any other tag too. The result then comes from
// overString for a tag that emptyNullTag reports, from overNull for the core
// tag of nulls, and from overCore for each other core tag of a scalar. The
// field ok of the result is false at an anchor that the formatter does not
// hold and at an alias of a collection under one of those tags.
//
// At an anchor that the formatter is writing out, and at an alias that
// aliasScalar followed already, the decoder reads a null. The node of the
// result is then a null that holds the token of the alias, as
// [FormatNodeWithResolvedAlias] describes such a null.
//
// The formatter calls aliasScalar at each level of a chain of aliases, so
// aliasScalar keeps its result in ends under the key of each anchor that it
// followed. It reads a kept result only when the anchor where that walk
// stopped is open now if and only if it was open then. The formatter opens
// an anchor for the time that it writes the anchor out. An earlier anchor of
// the chain holds only the next alias, so no alias inside it leads back to
// it, unless the chain is a loop.
func (f *Formatter) aliasScalar(alias *ast.AliasNode) scalarEnd {
	var (
		keys []string
		// over holds, for each anchor of keys, the tags before the alias
		// that the anchor holds.
		over   [][]*ast.TagNode
		tagged []bool
		end    scalarEnd
		seen   = map[string]bool{}
	)
	for alias != nil {
		key := f.aliasKey(alias)
		if kept, ok := f.ends[key]; ok && !seen[key] && f.expanding[kept.at] == kept.open {
			end = kept
			break
		}
		node := f.anchorNodeMap[key]
		end = scalarEnd{at: key, open: f.expanding[key]}
		if node == nil {
			break
		}
		if end.open || seen[key] {
			end.node, end.ok = ast.Null(alias.Start), true
			break
		}
		seen[key] = true
		var tags []*ast.TagNode
		for {
			if anchor, ok := node.(*ast.AnchorNode); ok {
				node = anchor.Value
			} else if tag, ok := node.(*ast.TagNode); ok {
				tags = append(tags, tag)
				node = tag.Value
			} else {
				break
			}
		}
		keys = append(keys, key)
		tagged = append(tagged, len(tags) > 0)
		next, ok := node.(*ast.AliasNode)
		if !ok {
			end.node, end.ok = node, true
			if len(tags) > 0 {
				end.tag = tags[len(tags)-1]
			}
			tags = nil
		}
		over = append(over, tags)
		alias = next
	}
	if f.ends == nil {
		f.ends = map[string]scalarEnd{}
	}
	for i, key := range slices.Backward(keys) {
		for _, tag := range slices.Backward(over[i]) {
			if emptyNullTag(tag) {
				end = overString(tag, end)
			} else if yamlscan.NodeTag(tag) == token.NullTag {
				end = overNull(tag, end)
			} else if !throughTag(tag) {
				end = overCore(tag, end)
			}
		}
		end.tagged = end.ok && (end.tagged || tagged[i])
		f.ends[key] = end
	}
	return end
}

// scalarEnd holds the result of aliasScalar for the anchor of an alias.
type scalarEnd struct {
	// node is the node that the alias reads, and tag is the tag that the
	// decoder reads it under, or nil.
	node ast.Node
	tag  *ast.TagNode
	// text is the double-quoted string that the decoder reads under tag in
	// place of node, or empty when it reads node. A tag before an alias on
	// the way to node sets it, as overString and overCore describe.
	text string
	// null reports whether the decoder reads a null for the alias in place
	// of node. The core tag of nulls before an alias on the way to node
	// sets it, as overNull describes.
	null bool
	// bad reports whether the decoder refuses the alias, because a tag on
	// the way to node cannot read its value, as in "!!int *x" when x
	// anchors 1.5.
	bad bool
	// at is the key of the anchor where aliasScalar stopped, and open
	// reports whether the formatter was writing out that anchor.
	at   string
	open bool
	// tagged reports whether a tag stands before node or before an alias
	// on the way to node.
	tagged bool
	ok     bool
}

// overString returns the end of an anchor whose node is an alias under
// tag, a tag that emptyNullTag reports. That alias reads end. The decoder
// reads the anchor as the string of end. So the result holds tag in place
// of the tag of end, and the text that liftedScalar finds for tag. A tag
// before an alias of the anchor then replaces tag. So when x anchors 1, and
// y anchors "!!str *x", the alias of "c: !!int *y" gives "c: !!int \"1\"".
//
// The text of the result is empty when node, a block scalar or a quoted
// scalar, holds the string. The field ok is false when node is not a
// scalar, and bad is true when liftedScalar does not find a string. A "!!"
// tag of a %TAG directive with a custom prefix keeps binary data as bytes,
// so overString returns end for an alias of binary data under such a tag.
func overString(tag *ast.TagNode, end scalarEnd) scalarEnd {
	if !end.ok || customStringTag(tag) && end.tag != nil && yamlscan.NodeTag(end.tag) == token.BinaryTag {
		return end
	}
	if _, scalar := end.node.(ast.ScalarNode); !scalar {
		end.ok = false
		return end
	}
	text, ok := liftedScalar(tag, end)
	if !ok {
		end.bad = true
		return end
	}
	if _, literal := end.node.(*ast.LiteralNode); text == "" && !literal {
		if tk := end.node.GetToken(); tk != nil && tk.Type != token.SingleQuoteType && tk.Type != token.DoubleQuoteType {
			// liftedScalar keeps the text of a plain scalar under a tag
			// that customStringTag reports. Another tag in place of tag
			// can read that text as a number or a null.
			text = strconv.Quote(tk.Value)
		}
	}
	end.tag, end.text, end.null = tag, text, false
	return end
}

// overNull returns the end of an anchor whose node is an alias under tag,
// the core tag of nulls. That alias reads end. The decoder reads the anchor
// as a null, whatever scalar end holds. So the result holds tag in place of
// the tag of end, and null in place of its text. When x anchors 1, and y
// anchors "!!null *x", the alias of "c: !!str *y" gives "c: !!str \"\"".
// The decoder does not read the value of that alias, so bad is false. The
// field ok reports whether node is a scalar.
func overNull(tag *ast.TagNode, end scalarEnd) scalarEnd {
	_, end.ok = end.node.(ast.ScalarNode)
	end.tag, end.text, end.null, end.bad = tag, "", true, false
	return end
}

// overCore returns the end of an anchor whose node is an alias under tag, a
// core tag of integers, floats, bools, timestamps, or binary data. That
// alias reads end. The decoder converts the value of end to the type of tag.
// So the result holds tag in place of the tag of end, and the text that
// liftedScalar finds for tag. When x anchors 0x10, and y anchors "!!int *x",
// the alias of "c: !!str *y" gives "c: !!str \"16\"".
//
// The field ok is false when node is not a scalar, and bad is true when the
// decoder refuses the value of end under tag.
func overCore(tag *ast.TagNode, end scalarEnd) scalarEnd {
	if _, scalar := end.node.(ast.ScalarNode); !scalar {
		end.ok = false
		return end
	}
	text, ok := liftedScalar(tag, end)
	v, reads := end.value()
	if written, ok := end.written(); ok && binaryTag(tag) {
		v = written
	}
	if reads {
		_, reads = yamlscan.CoreValue(yamlscan.NodeTag(tag), v)
	}
	if !ok || !reads {
		end.bad = true
		return end
	}
	end.tag, end.text, end.null = tag, text, false
	return end
}

// value returns the value that the decoder reads for the alias of e: an
// integer, a float64, a bool, a time, bytes, a string, or nil for a null. It
// reports false when the decoder refuses the alias.
func (e scalarEnd) value() (any, bool) {
	switch {
	case e.bad:
		return nil, false
	case e.null:
		return nil, true
	case e.tag == nil || textTag(e.tag):
		return e.content(), true
	}
	return yamlscan.CoreValue(yamlscan.NodeTag(e.tag), e.content())
}

// written returns the text of the number or the bool that e holds. It
// reports false when e holds another scalar, and when the tag of e converts
// the scalar, as "!!int" does. The decoder reads the alias of e by this text
// under the core tag of binary data.
func (e scalarEnd) written() (string, bool) {
	if e.tag != nil && !throughTag(e.tag) {
		return "", false
	}
	switch e.node.(type) {
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
		if tk := e.node.GetToken(); tk != nil {
			return tk.Value, true
		}
	}
	return "", false
}

// content returns the value that the decoder reads before it converts that
// value to the type of a core tag. That value is the string of the text of
// e, or the value of its node. Under a tag that textTag or binaryTag
// reports, a plain number or bool reads as its text. So does a written null
// under a core string tag and under a tag that binaryTag reports.
func (e scalarEnd) content() any {
	if s, err := strconv.Unquote(e.text); err == nil {
		return s
	}
	text := e.tag != nil && (textTag(e.tag) || binaryTag(e.tag))
	switch n := e.node.(type) {
	case *ast.LiteralNode:
		// The value of a block scalar is the string of its content, and
		// not the text that GetValue gives.
		return n.Value.GetValue()
	case *ast.NullNode:
		switch {
		case !text || !typedNullTag(e.tag):
			return nil
		case customStringTag(e.tag) || isImplicitNull(n):
			return ""
		}
		return n.Token.Value
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
		if tk := n.GetToken(); text && tk != nil {
			return tk.Value
		}
	}
	if scalar, ok := e.node.(ast.ScalarNode); ok {
		return scalar.GetValue()
	}
	return nil
}

// throughTag reports whether the decoder reads an alias of a scalar under
// tag as the alias alone. It honors only a secondary scalar tag, such as
// "!!int" or "!!str", and a "!!" tag of a %TAG directive with a custom
// prefix.
func throughTag(tag *ast.TagNode) bool {
	if customStringTag(tag) {
		return false
	}
	switch yamlscan.NodeTag(tag) {
	case token.IntegerTag, token.FloatTag, token.StringTag, token.BinaryTag,
		token.TimestampTag, token.BooleanTag, token.NullTag:
		return false
	}
	return true
}

// liftedScalar returns the text that takes the place of the text of the
// node of end, the scalar that an alias under tag writes out, as
// liftsAliasTag describes. aliasScalar finds end. The text is empty when
// the alias writes that scalar as it is. The second result reports false
// when no scalar after tag reads as the decoder reads the alias.
//
// When end holds a text under a tag that textTag reports, that text is the
// string that the alias reads, so liftedScalar returns it. Under the core tag
// of nulls, it returns "null" for a null and in place of any text, because
// the decoder reads a null there, whatever scalar follows the tag. That holds
// also when the decoder refuses the value of end. For any other tag, the
// second result is then false.
//
// The decoder reads the alias under a tag that stringTag or
// customStringTag reports as the string of the value of the anchor. That
// value is the number or the bool of an integer, a float, or a bool
// without a tag, and "" for a null without a tag. Under a core tag
// outside those that textTag reports, convertedScalar gives the text from
// the value that yamlscan.CoreValue finds under that tag, such as true for
// "!!bool yes" and 1000 for "!!float 1e3". That holds for a
// block scalar too, such as [104 105] for "!!binary |\n  aGk=". It also
// holds for a null under a collection tag, such as "" for "!!seq". Under a
// tag that textTag reports, it is the text of value, or "" for a null.
// A written null under a core string tag is the exception, because the
// decoder reads it by its text, so "&x !!str ~" holds "~". Go-yaml
// resolves a plain scalar after a string tag, so it reads
// "c: !!str null" as {c: ""} and "c: !!str 0x10" as {c: "16"}. So under
// such a tag the alias writes that string double-quoted, as in
// "c: !!str \"null\"" when x anchors "!t null" and "c: !!str \"16\""
// when x anchors "!!int 0x10". Both go-yaml and the decoder read the text of
// a scalar after a tag that customStringTag reports, so that tag keeps the
// text of value under a tag that textTag reports.
//
// Under the core tag of nulls, the text of a null is "null", whatever tag
// the anchor holds, as in "c: !!null null" when x anchors "!!map". Under
// the core tag of binary data, binaryText gives the text, as in
// "c: !!binary \"\"" when x anchors a null.
// The decoder reads a scalar under "!!merge" there as it reads the scalar
// without that tag, so liftedScalar drops "!!merge" first.
func liftedScalar(tag *ast.TagNode, end scalarEnd) (string, bool) {
	_, null := end.node.(*ast.NullNode)
	name := yamlscan.NodeTag(tag)
	if name == token.NullTag && !customStringTag(tag) {
		if null || end.null || end.text != "" {
			return "null", true
		}
		return "", true
	}
	if end.bad {
		return "", false
	}
	if binaryTag(tag) && end.tag != nil && yamlscan.NodeTag(end.tag) == token.MergeTag {
		end.tag = nil
	}
	if end.null || end.tag != nil && !textTag(end.tag) {
		return convertedScalar(tag, end)
	}
	if end.text != "" {
		if s, err := strconv.Unquote(end.text); err == nil && binaryTag(tag) {
			// An alias under a string tag can give base64 text with a
			// space, as in "&y !!str *x" when x anchors "aG k=".
			if text, ok := compactBase64(s); ok {
				return text, true
			}
		}
		return end.text, true
	}
	value, anchorTag := end.node, end.tag
	if !emptyNullTag(tag) {
		if name == token.BinaryTag {
			return binaryText(value, anchorTag), true
		}
		return "", true
	}
	if value == nil || value.GetToken() == nil {
		return "", true
	}
	if _, ok := value.(*ast.LiteralNode); ok {
		return "", true
	}
	tk := value.GetToken()
	if null, ok := value.(*ast.NullNode); ok {
		// The decoder reads a null as "" under a string tag. A written
		// null under a core string tag of the anchor reads as its text,
		// so the anchor holds that string.
		if anchorTag != nil && stringTag(anchorTag) && !customStringTag(anchorTag) && !isImplicitNull(null) {
			return strconv.Quote(tk.Value), true
		}
		return `""`, true
	}
	if tk.Type == token.SingleQuoteType || tk.Type == token.DoubleQuoteType {
		return "", true
	}
	switch value.(type) {
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
		if scalar, ok := value.(ast.ScalarNode); ok && anchorTag == nil {
			return strconv.Quote(fmt.Sprint(scalar.GetValue())), true
		}
	}
	if customStringTag(tag) && tk.Value != "" {
		return "", true
	}
	// The parser gives a string tag without content in a flow collection the
	// string "", which has no text in the document, as in "[&x !!str ]". So
	// the text is `""` for it under every string tag.
	return strconv.Quote(tk.Value), true
}

// convertedScalar returns the text that liftedScalar returns when a core tag
// gives the value of end. tag is any tag other than the core tag of nulls.
// For a null, the text is `""` under a tag that emptyNullTag reports and
// under the core tag of binary data. For any other value, the text under a
// tag that emptyNullTag reports is the double-quoted string of that value.
//
// Under any other tag, the text is that of end when tag reads that text as
// it reads the value of end. The text "1.0" reads as the bool true under
// "!!bool" only as a number. So when x anchors "!!float \"1.0\"", the text
// for "!!bool *x" is "\"1\"", the string of the float. The core tag of
// binary data reads the text of a plain scalar and not its value. So its
// text is always the double-quoted string that the decoder reads, as in
// "!!binary \"4660\"" when x anchors "!!int 0x1234". The second result
// reports false when the decoder refuses the value under tag.
func convertedScalar(tag *ast.TagNode, end scalarEnd) (string, bool) {
	v, ok := end.value()
	if !ok {
		return "", false
	}
	if v == nil {
		return `""`, emptyNullTag(tag) || yamlscan.NodeTag(tag) == token.BinaryTag
	}
	quoted := strconv.Quote(fmt.Sprint(v))
	if emptyNullTag(tag) {
		return quoted, true
	}
	want, ok := yamlscan.CoreValue(yamlscan.NodeTag(tag), v)
	if !ok {
		return "", false
	}
	if binaryTag(tag) {
		return quoted, true
	}
	if got, ok := yamlscan.CoreValue(yamlscan.NodeTag(tag), end.content()); ok && fmt.Sprint(got) == fmt.Sprint(want) {
		return end.text, true
	}
	return quoted, true
}

// binaryText returns the text that takes the place of the text of value, the
// scalar that an alias under the core tag of binary data writes out, as
// liftedScalar describes. tag is the tag right before value, a tag that
// textTag reports, or nil. The decoder reads value under tag, and it decodes
// the string of that reading as base64.
//
// The text is `""`, the base64 text of empty bytes, for a null and for a
// string tag without content. The decoder reads "!!binary null" as the
// bytes that "null" spells in base64, and go-yaml refuses that text and
// "!!binary" alone.
//
// A number or a bool reads as the string of its text, without a tag and
// under a tag that textTag reports, as in "&x 1234" and "&x !!str 1234". A
// written null reads so only under such a tag, as in "&x !t null". Go-yaml
// refuses the same text without quotes under the core tag of binary data. So
// binaryText writes it double-quoted, as in "c: !!binary \"null\"".
//
// For a string or a block scalar that spacedBase64 reports, the text is the
// one that spacedBase64 returns, as in "c: !!binary \"aGk=\"" when x anchors
// "aG k=". The text is empty for any other scalar, which the alias writes as
// it is.
func binaryText(value ast.Node, tag *ast.TagNode) string {
	text := tag != nil && textTag(tag)
	null, ok := value.(*ast.NullNode)
	if ok && (!text || isImplicitNull(null)) {
		return `""`
	}
	if _, scalar := value.(ast.ScalarNode); !scalar {
		return ""
	}
	if spaced, ok := spacedBase64(value); ok {
		return spaced
	}
	if _, literal := value.(*ast.LiteralNode); literal {
		return ""
	}
	tk := value.GetToken()
	if tk.Type == token.SingleQuoteType || tk.Type == token.DoubleQuoteType {
		return ""
	}
	if tk.Value == "" {
		// The parser gives a string tag without content the string "",
		// which has no text in the document, as in "[&x !!str ]".
		return `""`
	}
	// The scanner types a plain scalar after a local tag as a string. A
	// token without the tag has the type that the text reads as on its own.
	if token.New(tk.Value, tk.Origin, tk.Position).Type == token.StringType {
		return ""
	}
	return strconv.Quote(tk.Value)
}

// aliasTagText returns the text that an alias under tag writes for a null or
// for a block scalar, with text, the scalar that liftedScalar gives. The
// text holds tag before that scalar. An empty string under a string tag
// takes the text of customStringText instead.
func (f *Formatter) aliasTagText(tag *ast.TagNode, text string) string {
	if text == `""` && emptyNullTag(tag) {
		return f.customStringText(tag)
	}
	return f.tagValue(tag.Start) + " " + text
}

// commentedNull returns text with the comments of node around it. The
// argument node is the node of an anchor that holds null, and text is the
// text that aliasTagText gives for an alias of node. The comments stand
// where the formatter writes those of any other scalar under the tag of an
// alias. So "a: &x null # c\nc: !!null *x" gives "c: !!null null # c".
// commentedNull leaves out the comments that skip holds. flowLead writes
// the comments of a null inside a flow collection and in a key.
func (f *Formatter) commentedNull(node ast.Node, null *ast.NullNode, skip []*ast.CommentNode, text string) string {
	lead := anchorLead(node)
	if len(lead) == 0 && !hasComment(node, skip) && !hasComment(null, skip) {
		return text
	}
	exists := f.existsComment
	f.existsComment = true
	defer func() { f.existsComment = exists }()
	var comments string
	for _, cm := range lead {
		comments += f.formatComment(cm)
	}
	f.lifted, f.liftedTag, f.liftedText = null.Token, "", text
	return comments + f.formatNull(null)
}

// nodeUnderProps returns n under its anchors and its tags.
func nodeUnderProps(n ast.Node) ast.Node {
	for {
		switch nn := n.(type) {
		case *ast.AnchorNode:
			n = nn.Value
		case *ast.TagNode:
			n = nn.Value
		default:
			return n
		}
	}
}

// textTag reports whether the decoder reads a scalar under n, a tag, as
// the text of the scalar. That holds for a tag that customStringTag or
// stringTag reports, and for each tag outside the core schema. So the
// decoder reads a block scalar under such a tag as it reads the block
// scalar without n.
func textTag(n *ast.TagNode) bool {
	if customStringTag(n) || stringTag(n) {
		return true
	}
	_, core := token.ReservedTagKeywordMap[yamlscan.NodeTag(n)]
	return !core
}

// collectionNode reports whether n, under any anchor, is a mapping or a
// sequence, in block or in flow style.
func collectionNode(n ast.Node) bool {
	if anchor, ok := n.(*ast.AnchorNode); ok {
		n = anchor.Value
	}
	switch n.(type) {
	case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
		return true
	}
	return false
}

// joinTagNode writes n, a tag, with comment, the line comment of n, after
// the tag, and the node of n after them, as joinTag joins them.
//
// When an anchor follows the tag, joinTagNode swaps the two props. It
// writes the anchor in the place of the tag, and the tag in the place of
// the anchor. It keeps the blanks, the line breaks, and the comments around
// them. A tag before an anchor types the scalar after the anchor. So the
// scanner copy reads "!t &x 1" as the string "1". Go-yaml types the scalar
// by a local tag only when the tag comes right before the scalar. So it
// reads that text as the integer 1, and "&x !t 1" as the string "1". Both
// props belong to one node, so the swapped text reads as the same node.
//
// A comment can stand between the place of the tag and a plain scalar
// under it, as liftsTag reports. joinTagNode then writes the tag right
// before the scalar, and the anchor in the place of the tag. Go-yaml
// reads a comment between a local tag and its scalar as it reads an
// anchor there. So it reads "!t # c\n  1" as the integer 1, and
// "# c\n  !t 1" as the string "1". The lines keep their comments, so
// the text keeps its line count. The tag moves in the same way to the
// header of a block scalar that headerBelow returns.
func (f *Formatter) joinTagNode(n *ast.TagNode, comment string) string {
	tag, value := f.propOrigin(n.Start), f.tagValue(n.Start)
	i := strings.Index(tag, value)
	lift := i >= 0 && f.liftsTag(n)
	anchor, ok := n.Value.(*ast.AnchorNode)
	if !ok {
		if lift {
			f.lift(n)
			return f.dropProp(tag, i, n.Start) + comment + f.formatNode(n.Value)
		}
		// niceyaml: a key whose text starts with a tag or a flow
		// collection starts the next line, as placeTaggedKey describes.
		text := f.formatNode(n.Value)
		tag, text = f.placeTaggedKey(n, tag, text)
		return joinTag(tag+comment, text)
	}
	if lift {
		f.lift(n)
	}
	head := f.headComment(anchor.Comment, anchor.Start)
	body := f.formatAnchorBody(anchor)
	name := "&" + anchor.Name.GetToken().Value
	j := strings.Index(body, name)
	if i < 0 || j < 0 {
		return joinTag(tag+comment, head+body)
	}
	tag = tag[:i] + name + tag[i+len(value):]
	if lift {
		body = cutProp(body, j, name)
		if rest := strings.TrimLeft(body, " \t"); comment == "" && (strings.HasPrefix(rest, "\n") || strings.HasPrefix(rest, "\r")) {
			// The anchor ends its line when the header below it takes
			// the tag, as headerBelow describes.
			tag = strings.TrimRight(tag, " \t")
		}
	} else {
		if emptyBlockSequence(anchor.Value) {
			// niceyaml: the parser gives the anchor after a "!!seq" or
			// "!!omap" tag without content an empty sequence, as in
			// "{!!seq &x}". The tag takes the place of the anchor, so
			// "[]" follows it there, as emptySequenceTag writes it
			// after "{&x !!seq}". Without "[]", the swapped tag touches
			// the ":" of a key and reads as "!!seq:", or it reads alone
			// as a null.
			value += " []"
		}
		body = body[:j] + value + body[j+len(name):]
	}
	return joinTag(tag+comment, head+body)
}

// liftsTag reports whether the formatter writes n, a tag, right before
// its node, a plain scalar, and not in its own place. For the tag,
// localScalar must return the token of the scalar. A comment that the
// formatter writes must stand between the tag and the scalar, on the line
// of the tag or on a line below it. An implicit key sits on one line, and
// a parse without comments writes none, so neither lifts a tag. The
// formatter also lifts each tag that headerBelow reports, before the
// header of a block scalar and without a comment.
func (f *Formatter) liftsTag(n *ast.TagNode) bool {
	if f.implicitKey > 0 {
		return false
	}
	if f.headerBelow(n) != nil {
		return true
	}
	if !f.existsComment {
		return false
	}
	scalar := f.localScalar(n)
	if scalar == nil {
		return false
	}
	comment := false
	for tk := n.Start.Next; tk != nil; tk = tk.Next {
		if tk == scalar {
			return comment
		}
		if tk.Type == token.CommentType {
			comment = true
		}
	}
	return false
}

// localScalar returns the token of the plain scalar under n, a tag, or
// under an anchor right under n, that needs n right before it when a
// comment stands between the two. It returns nil otherwise. A tag that
// go-yaml reserves, such as "!!str", types its scalar in any place, so
// localScalar returns nil for it. The spelling of the tag is the text that
// the formatter writes for it, as tagValue returns it. Go-yaml types a
// plain scalar by any other tag only when the tag comes right before the
// scalar. So localScalar returns the token of every plain string under such
// a tag. The parser gives a plain number, boolean, or null under a tag that
// customStringTag reports a string node whose token keeps its own type. So
// localScalar returns that token too, as in "# c\n  !<tag:x,2000:int> 12"
// for "!!int # c\n  12".
//
// The parse keeps the type of other plain scalars under a tag of the core
// schema, as in an integer for "1". So localScalar returns the token of a
// plain integer, float, boolean, null, infinity, or NaN only under a str
// tag. The text keeps such a tag as a local tag when tagText does not know
// its %TAG directive, as for an "!e!str". The document reads the scalar as
// a string, and go-yaml does so only with the tag right before it.
func (f *Formatter) localScalar(n *ast.TagNode) *token.Token {
	if _, ok := token.ReservedTagKeywordMap[token.ReservedTagKeyword(f.tagValue(n.Start))]; ok {
		return nil
	}
	value := n.Value
	if a, ok := value.(*ast.AnchorNode); ok {
		value = a.Value
	}
	switch s := value.(type) {
	case *ast.StringNode:
		if s.Token != nil && (s.Token.Type == token.StringType || customStringTag(n) &&
			s.Token.Type != token.SingleQuoteType && s.Token.Type != token.DoubleQuoteType) {
			return s.Token
		}
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.NullNode, *ast.InfinityNode, *ast.NanNode:
		tk := s.GetToken()
		if tk != nil && yamlscan.NodeTag(n) == token.StringTag &&
			tk.Type != token.SingleQuoteType && tk.Type != token.DoubleQuoteType {
			return tk
		}
	}
	return nil
}

// lift makes liftedOrigin write n, a tag that liftsTag reports, before
// the scalar of n, or before the header of a block scalar.
func (f *Formatter) lift(n *ast.TagNode) {
	f.lifted = cmp.Or(f.headerBelow(n), f.localScalar(n))
	f.liftedTag = f.tagValue(n.Start)
}

// headerBelow returns the header token of the block scalar under n, a tag,
// or under an anchor right under n. It returns nil when n is not a secondary
// scalar tag, such as "!!str", and when the header does not start on a line
// below the tag. niceyaml: go-yaml refuses a line break between such a tag
// and the header, as in "!!str\n  |\n  x". It takes the line break after any
// other tag. So the formatter writes the tag right before the header, as in
// "\n  !!str |\n  x", as liftsTag reports.
func (f *Formatter) headerBelow(n *ast.TagNode) *token.Token {
	if !secondaryScalarTag(f.tagValue(n.Start)) {
		return nil
	}
	value := n.Value
	if a, ok := value.(*ast.AnchorNode); ok {
		value = a.Value
	}
	lit, ok := value.(*ast.LiteralNode)
	if !ok || lit.Start.Position.Line <= n.Start.Position.Line {
		return nil
	}
	return lit.Start
}

// dropProp returns text, the text of tk, a tag, without the tag, which
// starts at i, and without the blanks on one side of the tag. When the tag
// starts its line, dropProp keeps the indent before the tag and leaves out the
// blanks after the tag. The same holds for a tag that startsBlockKey reports,
// as in "-  !t *x : 1". The rest of the key then takes the column of the tag,
// where the later keys of the mapping line up with it. Otherwise dropProp
// leaves out the blanks before the tag and keeps the blanks after the tag. A
// comment after the tag then keeps a blank before its "#". Go-yaml reads a
// "#" right after a flow indicator, as in "[# c", as part of a scalar.
func (f *Formatter) dropProp(text string, i int, tk *token.Token) string {
	after := text[i+len(f.tagValue(tk)):]
	if tk.Prev == nil || tk.Prev.Position.Line < tk.Position.Line || f.startsBlockKey(tk) {
		return text[:i] + strings.TrimLeft(after, " \t")
	}
	return strings.TrimRight(text[:i], " \t") + after
}

// startsBlockKey reports whether tk is the first token of the implicit key
// of a block mapping that the formatter is writing.
func (f *Formatter) startsBlockKey(tk *token.Token) bool {
	if f.implicitKey == 0 || f.flow > f.keyFlow || f.keyPair == nil {
		return false
	}
	return getFirstToken(f.keyPair.Key) == tk
}

// joinTag joins tag, the text of a tag and of its line comment, to value,
// the text of the node of the tag. It writes a space between the two when
// neither text has a blank at the join. The scanner gives the blanks after
// a tag to a colon on the line of the tag. The default value that the
// parser gives a tag without content, such as the "null" of
// "!!null  : 1", then follows the tag without a blank. Go-yaml reads a
// value that touches a tag into the tag, as in "!!nullnull".
func joinTag(tag, value string) string {
	if tag == "" || value == "" || strings.ContainsAny(tag[len(tag)-1:], " \t\r\n") ||
		strings.ContainsAny(value[:1], " \t\r\n,]}") {
		return tag + value
	}
	return tag + " " + value
}

// emptySequenceTag reports whether n holds the empty sequence that the
// parser gives a "!!seq" or "!!omap" tag without content, and returns the
// text of the tag with "[]" after it. The parser reads such a tag as an
// empty sequence in a flow collection and before the next key of a block
// mapping. Go-yaml and the parser read the tag alone as a null, so the text
// of an item that holds only the tag reads as a null without the "[]".
// Go-yaml reads a value with "[]" as an empty sequence, and it refuses a key
// with "[]", as it refuses every sequence key. The text holds the "[]"
// before the blanks and the line breaks that end the text of the tag. The
// parser refuses a tab between "[]" and the colon of a key. propOrigin
// writes a space in place of each tab in those blanks.
func (f *Formatter) emptySequenceTag(n *ast.TagNode) (string, bool) {
	seq, ok := n.Value.(*ast.SequenceNode)
	if !ok || seq.IsFlowStyle || len(seq.Values) > 0 {
		return "", false
	}
	tag := f.propOrigin(n.Start)
	trimmed := strings.TrimRight(tag, " \t\r\n")
	return trimmed + " []" + tag[len(trimmed):], true
}

// flowTagComment writes the line comment of n, a tag inside a flow
// collection or a tag that emptySequenceTag reports. An implicit key sits
// on one line, so flowTagComment leaves the comment out inside one.
func (f *Formatter) flowTagComment(n *ast.TagNode) string {
	if f.implicitKey > 0 {
		return ""
	}
	return f.tagLineComment(n)
}

// tagAboveNode reports whether the tag n is the first property of an
// explicit key and the node of n starts on a later line. The tag can stand
// on the line of the "?" or below it. The key can stand in a block mapping
// or in a flow collection. An anchor between the tag and its node can stand
// on either line, or on a line of its own. The node can be a scalar or a
// flow collection. It reports false for a block collection under n, which
// starts its own line in any layout.
func tagAboveNode(n *ast.TagNode) bool {
	if !startsExplicitKey(n.Start) {
		return false
	}
	value := n.Value
	if a, ok := value.(*ast.AnchorNode); ok && anchorAboveNode(a) {
		value = a.Value
	}
	tk := getFirstToken(value)
	return tk != nil && tk.Position.Line > n.Start.Position.Line && !blockCollection(value)
}

// formatTagAboveNode writes n, a tag that tagAboveNode reports. Go-yaml's
// parser refuses a tag that ends the line of the "?" above the node of the
// tag, as in "? !t\n  a\n: b", also with an anchor that ends a line between
// the two. It reads "? !t\n  a" with the tag on a null key. It also refuses
// or misreads a tag on a line of its own below the "?", as in
// "? \n  !t\n  a\n: b". Inside a flow collection, go-yaml refuses those
// layouts or reads another key from them. So the formatter writes the tag,
// and such an anchor after it, on the line of the node. It writes the
// anchor before the tag, as joinTagNode does. The text keeps the lines
// that held the two, with their comments, so its line count does not
// change. formatAnchor does the same for an anchor before the tag. The
// parser gives a comment line between the tag and the anchor to the
// anchor, so the formatter writes it before the line of the anchor.
func (f *Formatter) formatTagAboveNode(n *ast.TagNode) string {
	tag, props := f.propOrigin(n.Start), f.tagValue(n.Start)
	tagComment := f.tagLineComment(n)
	i := strings.LastIndex(tag, props)
	if i < 0 {
		return tag + tagComment + f.formatNode(n.Value)
	}
	layout := cutProp(tag, i, props) + tagComment
	value := n.Value
	if a, ok := value.(*ast.AnchorNode); ok && anchorAboveNode(a) {
		name := "&" + a.Name.GetToken().Value
		head := f.headComment(a.Comment, a.Start)
		anchor := f.origin(a.Start) + f.propOrigin(a.Name.GetToken())
		comment := f.formatCommentGroup(nameGroup(a))
		j := strings.Index(anchor, name)
		if j < 0 {
			return tag + tagComment + head + anchor + comment + f.formatNode(a.Value)
		}
		layout += head + cutProp(anchor, j, name) + comment
		props = name + " " + props
		value = a.Value
	}
	text := f.formatNode(value)
	lead := headLead(text)
	content := text[len(lead):]
	if a, ok := value.(*ast.AnchorNode); ok {
		// The anchor shares the line of the node, and the formatter writes
		// it before the tag there too.
		if name := "&" + a.Name.GetToken().Value; strings.HasPrefix(content, name) {
			props = name + " " + props
			content = strings.TrimLeft(content[len(name):], " \t")
		}
	}
	return liftedLines(layout+lead) + props + " " + content
}

// anchorAboveNode reports whether the anchor n ends its line and its node
// starts on a later line. The value that the parser gives an anchor alone
// does not start a later line.
func anchorAboveNode(n *ast.AnchorNode) bool {
	tk := getFirstToken(n.Value)
	return tk != nil && tk.Position.Line > n.Start.Position.Line && !blockCollection(n.Value)
}

// explicitKey reports whether the tag n follows the `?` of an explicit
// key.
func explicitKey(n *ast.TagNode) bool {
	prev := n.Start.Prev
	return prev != nil && prev.Type == token.MappingKeyType
}

// keyBeforeColon reports whether n, a secondary scalar tag without content
// on an implicit key, sits right before the colon of the key on the same
// line, as in "!!str : 1" or "!<tag:yaml.org,2002:str> : 1". niceyaml:
// go-yaml reads the bare tag of such a key only in the last pair of its
// mapping. Before another pair, it refuses "!!str : 1\nb: 2". It reads
// "!!str \"\" : 1\nb: 2" as {"": 1, b: 2}. So the formatter writes the
// default value of the tag after the tag, as it does after an anchor in
// "&x !!str \"\" : 1". A key whose value is a block scalar keeps the tag
// alone, as in "!!str : |", "!!str : &x |", or "!!str : # c\n  |".
// Go-yaml refuses a tagged key with content before a block scalar, as in
// "!!str \"\" : |", and it reads the bare tag there before another pair.
func keyBeforeColon(n *ast.TagNode) bool {
	colon := n.Value.GetToken().Next
	if n.Start.Next != colon || n.Start.Position.Line != colon.Position.Line {
		return false
	}
	return !blockScalarAfter(colon)
}

// tagKeyBeforeBlockScalar reports whether n is a secondary scalar tag
// without content on an implicit key whose value is a block scalar. It
// reports true only when the tag stands on the line of the colon of the key,
// with nothing but an anchor between the two. Such keys include "!!str : |",
// "!!str : &x |", "!!str : # c\n  |", "&x !!str : |", and "!!str &x : |".
// niceyaml: go-yaml refuses a key with an anchor, a tag, or both before a
// block scalar when the key holds a scalar, as in "!!str \"\" : |",
// "&x \"\" : |", "&x !!int 0 : |", and "&x a: |". It also refuses
// "&x !!str : |" before another pair, but it reads the bare tag of
// "!!str : |" there. So the formatter writes such a key as the tag alone,
// and it leaves out the anchor of the key. The text writes each alias of the
// anchor as the node of the anchor, so no alias in the text names the
// anchor. It reports false for a tag with content, as in "!!str &x a : |",
// so the text keeps that content. It also reports false when the formatter
// writes n as the text of an alias, as expandsAlias reports. That text
// stands in a value and not before the colon of n, so it keeps the default
// value of the tag. It reports false when the formatter writes an alias as
// its name, which needs the anchor.
func (f *Formatter) tagKeyBeforeBlockScalar(n *ast.TagNode) bool {
	if f.anchorNodeMap == nil || f.expandsAlias(n) {
		return false
	}
	value := n.Value
	for {
		anchor, ok := value.(*ast.AnchorNode)
		if !ok {
			break
		}
		value = anchor.Value
	}
	if _, ok := tagDefault(value); !ok {
		return false
	}
	colon := value.GetToken().Next
	if colon.Type != token.MappingValueType || n.Start.Position.Line != colon.Position.Line {
		return false
	}
	for tk := n.Start.Next; tk != colon; tk = tk.Next {
		if tk == nil || tk.Type == token.CommentType {
			return false
		}
	}
	return blockScalarAfter(colon)
}

// expandsAlias reports whether the formatter writes n as the text of an
// alias, in the place of the alias. It also reports true for the node of an
// anchor that the decoder reads when it hands the text to an unmarshaler.
func (f *Formatter) expandsAlias(n ast.Node) bool {
	for name := range f.expanding {
		if f.anchorNodeMap[name] == n {
			return true
		}
	}
	return false
}

// bareKeyTag writes n, a tag that tagKeyBeforeBlockScalar reports,
// without the blanks around it, and then the blanks between the props of
// its key and the colon of the key. The scanner gives those blanks to the
// colon. When written is true, colonText writes them before the ":", so
// bareKeyTag leaves them out. Go-yaml reads a tag through a ":" that
// touches it, as in "!!str: |", so bareKeyTag writes one space when no
// blank stands before the ":".
func (f *Formatter) bareKeyTag(n *ast.TagNode, written bool) string {
	value := n.Value
	for {
		anchor, ok := value.(*ast.AnchorNode)
		if !ok {
			break
		}
		value = anchor.Value
	}
	lead, _, _ := strings.Cut(value.GetToken().Next.Origin, ":")
	blanks := strings.Repeat(" ", len(lead))
	switch {
	case blanks == "":
		blanks = " "
	case written:
		blanks = ""
	}
	return strings.Trim(f.propOrigin(n.Start), " \t\r\n") + blanks
}

// anchoredKeyBeforeContinuedValue reports whether n, an anchor of a scalar
// without a tag, is an implicit key of a block mapping whose value
// continuedValue reports. Such keys include "&x a: |", "&x \"\" : >",
// "&x 1: # c\n  |", "&x a: x\n  y", and "&x : |", whose key does not hold
// content. The value can also be an alias, as in "&x a: *s". niceyaml:
// go-yaml refuses an implicit key with an anchor and a scalar before such a
// value, also as the only pair of its mapping. It reads the key without the
// anchor, as in "a: |". So the formatter writes such a key without its
// anchor, and it writes a key without content as "null". The text writes
// each alias of the anchor as the node of the anchor, so no alias in the
// text names the anchor. A custom tag can stand before an anchor without
// content, as in "!t &x : |". The parser gives that anchor a null, and
// formatTagBody writes the anchor without the tag. Go-yaml refuses
// "&x null : |" too, so the formatter writes such a key as "null" as well.
// The decoder reads the null after a tag that customStringTag reports as
// "", so formatTagBody writes such a key as `""` without the anchor and the
// tag. anchoredKeyBeforeContinuedValue reports false when the formatter
// writes an alias as its name, because that alias needs the anchor. It
// reports false for a merge key and for a tagged scalar. Go-yaml refuses a
// tagged key with a scalar before such a value, as in "!!str a: |", also
// without the anchor. propsKeyBeforeContinuedValue writes such a key, and
// tagKeyBeforeBlockScalar covers a secondary scalar tag without content.
func (f *Formatter) anchoredKeyBeforeContinuedValue(n *ast.AnchorNode) bool {
	if f.flow > 0 || f.anchorNodeMap == nil {
		return false
	}
	null, empty := n.Value.(*ast.NullNode)
	empty = empty && outsideParse(null)
	if prev := n.Start.Prev; !empty && prev != nil && prev.Type == token.TagType && prev.Position.Line == n.Start.Position.Line {
		// The tag before the anchor tags the scalar, as in "!!str &x a",
		// unless it tags the mapping of the key, as in "!!map &x a: |".
		// The formatter writes such a key on a line of its own, as
		// keyAfterCollectionTag describes.
		if _, ok := keyAfterCollectionTag(f.keyPair); !ok || f.keyPair.Key != n {
			return false
		}
	}
	switch n.Value.(type) {
	case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode,
		*ast.InfinityNode, *ast.NanNode, *ast.NullNode:
	default:
		return false
	}
	colon := n.Value.GetToken().Next
	if empty {
		// The key does not hold content, as in "&x : |", so the colon follows
		// the name of the anchor.
		colon = n.Name.GetToken().Next
	}
	if colon == nil || colon.Type != token.MappingValueType || n.Start.Position.Line != colon.Position.Line {
		return false
	}
	for tk := n.Start.Next; tk != colon; tk = tk.Next {
		if tk == nil || tk.Type == token.CommentType {
			return false
		}
	}
	if f.keyPair == nil {
		return false
	}
	var key ast.Node = f.keyPair.Key
	if tag, ok := key.(*ast.TagNode); ok && empty {
		// The anchor follows a tag, as in "!t &x : *s".
		key = tag.Value
	}
	if key != n {
		return false
	}
	return f.continuedValue(f.keyPair.Value)
}

// firstKeyUnderTag reports whether the key of n, a pair of a block mapping,
// is the first key below a tag and reads as a value other than a string, as in
// "!t\n  010: |". The tags "!!map", "!!set", and "!!merge" do not count. The
// text that tagShorthand returns decides, so "!<tag:yaml.org,2002:map>" counts
// as "!!map". Comments and the anchor of the mapping can stand between that
// tag and the key. A second tag of the mapping can stand before the key on its
// line, as in "!t\n  !!map 010: |". tagAboveKey leaves out that tag when the
// pair is movedPair, so the key then follows the first tag in the text. When
// the text keeps the second tag, as in "!t\n  !!map 010: x", go-yaml reads the
// value of the key, so firstKeyUnderTag reports false. It also reports false
// for a later key, because the tag before that key can be the value of the
// pair before it, as in "a: !!str\n010: |". The key can be an alias, and the
// tags before the anchor of that alias do not count.
//
// niceyaml: go-yaml reads a scalar right after such a tag as a string of its
// source text. So it reads the key of "!t\n  010: |" as "010" and the key of
// "!t\n  ~: |" as "~", where the decoder reads 8 and null. It reads the value
// of the key after "!!map", "!!set", or "!!merge", and after a `?`, as in
// "!t\n  ? 010\n  : |".
func (f *Formatter) firstKeyUnderTag(n *ast.MappingValueNode) bool {
	if n == f.laterPair {
		return false
	}
	var key ast.Node = n.Key
	if f.anchorNodeMap != nil {
		key = f.nodeUnderAliases(key)
	}
	switch nodeUnderProps(key).(type) {
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode, *ast.NullNode:
	default:
		return false
	}
	tk := getFirstToken(n.Key)
	if tk == nil {
		return false
	}
	line := tk.Position.Line
	prev := tk.Prev
	for prev != nil {
		switch {
		case prev.Type == token.CommentType:
			prev = prev.Prev
		case prev.Prev != nil && prev.Prev.Type == token.AnchorType:
			prev = prev.Prev.Prev
		case prev.Type == token.TagType && prev.Position.Line == line:
			if n != f.movedPair {
				return false
			}
			prev = prev.Prev
		default:
			if prev.Type != token.TagType {
				return false
			}
			switch f.tagShorthand(prev) {
			case "!!map", "!!set", "!!merge":
				return false
			}
			return true
		}
	}
	return false
}

// blockScalarAfter reports whether the value after colon is a block
// scalar. Anchors, tags, and comments can stand between the two.
func blockScalarAfter(colon *token.Token) bool {
	tk := colon.Next
	for tk != nil && (tk.Type == token.AnchorType || tk.Type == token.TagType || tk.Type == token.CommentType) {
		if tk.Type == token.AnchorType {
			tk = tk.Next
		}
		if tk != nil {
			tk = tk.Next
		}
	}
	return tk != nil && (tk.Type == token.LiteralType || tk.Type == token.FoldedType)
}

// bareTagKeyBeforeColon reports whether n, a tag that bareNullTag
// reports, is the whole implicit key of a pair of a block mapping, as in
// "!t : 1" or "!!map : 1". It reports true only when the tag stands
// right before the colon of the pair, on the line of that colon. An
// anchor can stand before the tag on its line, as in "&x !t : 1".
// niceyaml: go-yaml refuses the bare tag of such a key in every layout.
// It refuses "!t : 1", "!t : 1\nc: 3", "&x !t : 1", and "!!map : 1". So
// explicitKeyBeforeColon writes such a key under a `?`. The `?` takes
// the place of the key, and the colon starts the next line at the column
// of the key, as in "? !t\n: 1\nc: 3". The lines of the value keep their
// columns, because the parser reads them against the column of the key
// and not of the colon. The key starts its line or follows the "-" of a
// sequence entry, as in "- ? !t\n  : 1". It can also follow the "[" or a
// "," of a flow sequence, when the formatter writes the single pair of
// an item as the root of its text. So the item of "[!t : 1]" gives
// "? !t\n: 1".
//
// Go-yaml refuses an anchor before a bare tag under a `?`, as in
// "? &x !t\n: 1", so formatAnchorBody leaves out the anchor of such a key.
// The text writes out each alias of the anchor, as formatAliasHead
// describes, so no alias in the text needs the anchor.
// bareTagKeyBeforeColon reports false for an anchored key when the
// formatter writes an alias as its name, because that alias needs the
// anchor. It also reports false when the formatter writes n as the text of
// an alias, as expandsAlias reports.
func (f *Formatter) bareTagKeyBeforeColon(n *ast.TagNode) bool {
	if f.flow > 0 || explicitKey(n) || !bareNullTag(n) || f.expandsAlias(n) {
		return false
	}
	if !tagBeforeColon(n) {
		return false
	}
	start := keyStart(n)
	if start != n.Start && f.anchorNodeMap == nil {
		return false
	}
	prev := start.Prev
	if prev == nil || prev.Position.Line < start.Position.Line || prev.Type == token.SequenceEntryType ||
		prev.Type == token.SequenceStartType || prev.Type == token.CollectEntryType {
		return true
	}
	// The scanner puts the content of a block scalar without text on the
	// line of the token after it.
	header := prev.Prev
	for header != nil && header.Type == token.CommentType {
		header = header.Prev
	}
	return header != nil && (header.Type == token.LiteralType || header.Type == token.FoldedType)
}

// tagBeforeColon reports whether n, a tag without content, stands right
// before the colon of its key on the line of that colon, as in "!t : 1".
func tagBeforeColon(n *ast.TagNode) bool {
	colon := tagKeyColon(n)
	return colon != nil && colon.Type == token.MappingValueType && n.Start.Next == colon &&
		colon.Position.Line == n.Start.Position.Line
}

// keyStart returns the first token of the key that n, a tag, ends. That is the
// "&" of an anchor right before n on its line, as in "&x !t", or else the
// token of n.
func keyStart(n *ast.TagNode) *token.Token {
	name := n.Start.Prev
	if name != nil && name.Prev != nil && name.Prev.Type == token.AnchorType &&
		name.Prev.Position.Line == n.Start.Position.Line {
		return name.Prev
	}
	return n.Start
}

// explicitKeyBeforeColon writes n, a key that bareTagKeyBeforeColon
// reports, as an explicit key, with a `?` in the place of the key, as in
// "? !t\n: 1". The tag remains bare after the `?`, and go-yaml and the
// decoder read "? !t\n: 1\nb: 2" as {null: 1, b: 2}. The text of the key
// ends with the indent of the key on the next line, where the colon
// starts. So "!t : 1\nc: 3" gives "? !t\n: 1\nc: 3", and "- !t : 1" gives
// "- ? !t\n  : 1". The key of "&x !t : 1" starts at its anchor, which
// formatAnchorBody leaves out, so it gives "? !t\n: 1".
func (f *Formatter) explicitKeyBeforeColon(n *ast.TagNode) (string, bool) {
	tag, value := f.propOrigin(n.Start), f.tagValue(n.Start)
	i := strings.Index(tag, value)
	null, ok := n.Value.(*ast.NullNode)
	if i < 0 || !ok {
		return "", false
	}
	body, comment := tag[i:], f.tagLineComment(n)
	var node string
	if outsideParse(null) {
		node = f.formatCommentGroup(null.Comment)
	} else {
		node = f.formatNode(null)
	}
	if comment == "" && !strings.ContainsAny(body, "\r\n") {
		// niceyaml: the origin of a tag with blanks after it on its
		// line does not hold a line break, as in "!t : 1". The decoder
		// reads "? !t : 1" as an explicit key that holds the mapping
		// {null: 1}, so the text needs a line break after the tag.
		body = strings.TrimRight(body, " \t") + f.lineBreakAfter(n.Start, "")
	}
	body += strings.Repeat(" ", keyStart(n).Position.Column-1)
	return joinTag(tag[:i]+"? "+body+comment, node), true
}

// bareNullTag reports whether n is a tag without content that the parser
// gives an implicit null, such as the local tag "!t", the non-specific tag
// "!", the verbatim tag "!<!t>", the collection tag "!!map", or the
// unknown tag "!!foo". A secondary scalar tag, such as "!!int", does not
// count, because it takes a default value, as tagDefault describes. A "!!"
// tag that customStringTag reports does not count either.
func bareNullTag(n *ast.TagNode) bool {
	null, ok := n.Value.(*ast.NullNode)
	return ok && isImplicitNull(null) && !customStringTag(n) &&
		!secondaryScalarTag(string(yamlscan.NodeTag(n)))
}

// tagKeyColon returns the token after the value of n, a tag without
// content. The parser can keep the null of a tag that bareNullTag
// reports outside the tokens of the parse, where that null has no next
// token. tagKeyColon then returns the token after the tag, past the
// comments after it.
func tagKeyColon(n *ast.TagNode) *token.Token {
	tk := n.Value.GetToken()
	if tk == nil {
		return nil
	}
	if null, ok := n.Value.(*ast.NullNode); !ok || !outsideParse(null) {
		return tk.Next
	}
	tk = n.Start.Next
	for tk != nil && tk.Type == token.CommentType {
		tk = tk.Next
	}
	return tk
}

// tagWithDefault writes n, a secondary scalar tag without content, with
// text, the default value of the tag that tagDefault returns, after the
// tag. In place of a tag that spelledStringDefault reports, it writes
// text without the tag. The argument comment, the text of the line comment
// of the tag, follows the value, and the comment of the value follows it.
func (f *Formatter) tagWithDefault(n *ast.TagNode, text, comment string) string {
	tag, value := f.propOrigin(n.Start), f.tagValue(n.Start)
	if i := strings.Index(tag, value); i >= 0 && f.spelledStringDefault(n) {
		// niceyaml: the formatter writes text in the place of the tag,
		// as spelledStringDefault describes, and as formatTag does for
		// such a tag without a node outside a flow collection.
		return tag[:i] + text + tag[i+len(value):] + comment + f.formatCommentGroup(yamlparse.ValueComment(n.Value))
	}
	trimmed := strings.TrimRight(tag, " \t\r\n")
	return trimmed + " " + text + tag[len(trimmed):] + comment + f.formatCommentGroup(yamlparse.ValueComment(n.Value))
}

// tagDefault reports whether n is the value that the parser gives a
// secondary scalar tag without content, such as "!!null" or "!!str", and
// returns the text of that value. The token of such a value follows the
// tag outside the tokens of the parse. It has no Prev, and it is the Prev
// of its Next. The parser can insert one more token before that Next, such
// as the null of an explicit key without a colon in "[? &x !!str]". That
// token then takes the place of the Prev of the Next, and it also has no
// Prev. The text is "null" for "!!null", and for "!!int", "!!float",
// "!!bool", and "!!timestamp", which hold a null that a decode refuses. It
// is `""` for "!!str" and "!!binary".
func tagDefault(n ast.Node) (string, bool) {
	var (
		tk   *token.Token
		text string
	)
	switch nn := n.(type) {
	case *ast.NullNode:
		tk, text = nn.Token, "null"
	case *ast.StringNode:
		tk, text = nn.Token, `""`
	default:
		return "", false
	}
	if tk == nil || tk.Prev != nil || tk.Next == nil {
		return "", false
	}
	if prev := tk.Next.Prev; prev != tk && (prev == nil || prev.Prev != nil || prev.Next != tk.Next) {
		return "", false
	}
	return text, true
}

// formatMappingKey writes n, an explicit key, with the comment lines
// between its `?` and its node ahead of the node, as formatCommentsFirst
// does.
//
// The text of a line comment holds the blanks before it, as in " # c"
// for "? # c\n  a", and the formatter can leave that comment out. The `?`
// then ends its line, and go-yaml's lexer reads a `?` that ends its line
// as a plain scalar. So formatMappingKey writes a space after the `?`
// when the text of the node starts with a line break. A `?` whose text
// does not end with the `?` keeps its text, as the text "? \n" of
// "? \n  a" does.
//
// With comments, formatMappingKey leaves such a comment to its caller. The
// comment takes the line break after it along. The text of the node then
// starts with the indent of its line in the document. The formatter takes
// off the indent of the text only after a line break. On the line of the
// `?`, the first line of the node keeps that indent, but the lines after
// it lose it. For "? # c\n    ? b\n    ? a", the text then holds
// "?    ? b\n  : null\n  ? a", and go-yaml refuses it. In a flow collection
// under a block node, the lines after it can fall left of that node, as
// in "a: {?    j: # c\n2}". So formatMappingKey writes a space and a line
// break after the `?` when the node starts on a later line, unless
// flowSequenceKeyWithoutColon reports the key. A caller that writes the
// comment right after the `?` drops that line break. It keeps the blank
// line that the text of the node starts with, as in "? # c\n\n  a".
//
// The comment after the colon of the key takes the place of the comment on
// the line of the `?` in the comment group of the key, as in
// "? # d\n  a\n: # c\n  2". The line comment of a key without a colon takes
// that place too, as in "? # d\n  a # c" and "{? # d\n  a # c\n  }". No node
// holds the comment on the line of the `?` then. So formatMappingKey writes
// that comment after the `?`, as unheldLineComment finds it.
func (f *Formatter) formatMappingKey(n *ast.MappingKeyNode) string {
	outer := f.keyLiteral
	f.keyLiteral, _ = blockScalarOf(n.Value)
	defer func() { f.keyLiteral = outer }()
	indicator := f.keyIndicator(n.Start)
	start := getFirstToken(n.Value)
	node := f.formatCommentsFirst(n.Value, start)
	if !strings.HasSuffix(indicator, n.Start.Value) {
		return indicator + node
	}
	if cm := f.unheldLineComment(n.Start); cm != nil && f.existsComment {
		if !f.written[cm] {
			f.spend(cm)
		}
		f.write(cm)
		// The added line break is the one that commentAfterIndicator drops.
		// A node can start with the empty line of a property that moved to
		// a later line, and that line break remains.
		return commentAfterIndicator(indicator+" "+f.lineBreakAfter(n.Start, "")+node, lineBlanks(cm))
	}
	switch {
	case commentOnLine(n.Start) && f.existsComment && node != "" && start != nil &&
		start.Position != nil && start.Position.Line > n.Start.Position.Line && !f.flowSequenceKeyWithoutColon(n):
		indicator += " " + f.lineBreakAfter(n.Start, "")
	case startsWithLineBreak(node):
		indicator += " "
	}
	return indicator + node
}

// flowSequenceKeyWithoutColon reports whether n, an explicit key, stands
// in a flow sequence and the document does not write a colon after it, as
// in "[? # c\n  a]". The innermost flow collection that the formatter
// writes tells whether n stands in a flow sequence. The tokens of the document
// do not tell it reliably, because an implicit null that the parser adds after
// an earlier entry, as in "[{a}, ? # c\n  b]", has no token before it, so a
// walk back from the key stops there. The formatter writes ": null" after the
// node of such a key. Go-yaml inserts a null value in front of a value left of
// the `?` in a flow sequence, and it refuses the null that follows. So the
// text keeps the node of such a key on the line of the `?`, and
// formatMappingKey leaves out its line break after the `?`. Only a comment
// after the `?` that no node holds puts the node on the next line, because
// formatMappingKey writes that comment on the line of the `?`.
func (f *Formatter) flowSequenceKeyWithoutColon(n *ast.MappingKeyNode) bool {
	if len(f.flowSequences) == 0 || !f.flowSequences[len(f.flowSequences)-1] {
		return false
	}
	next := tokenAfter(keyEnd(n))
	return next == nil || next.Type != token.MappingValueType
}

// tokenAfter returns the token after tk, past comments and the implicit
// nulls that the parser adds. It returns nil for a nil tk and when no such
// token follows tk.
func tokenAfter(tk *token.Token) *token.Token {
	if tk == nil {
		return nil
	}
	next := tk.Next
	for next != nil && (next.Type == token.ImplicitNullType || next.Type == token.CommentType) {
		next = next.Next
	}
	return next
}

// tailIndent returns the blanks that bring the token after key to its
// column in the document. The formatter writes a line break and those
// blanks in front of that token. The argument key is the key of a pair in a
// flow collection. The text of that token can start with blanks and line
// breaks of its own, and tailIndent counts them toward that column. So it
// returns "" when that text starts a line of its own, and when no token
// follows key.
func tailIndent(key ast.Node) string {
	next := tokenAfter(keyEnd(key))
	if next == nil || next.Position == nil {
		return ""
	}
	lead := next.Origin[:len(next.Origin)-len(strings.TrimLeft(next.Origin, " \t\r\n"))]
	return strings.Repeat(" ", max(next.Position.Column-1-len(lead), 0))
}

// indicatorLineComment reports whether the first comment of key, an
// explicit key, stands on the line of its `?`, as in "? # c\n  a".
func indicatorLineComment(key *ast.MappingKeyNode) bool {
	g := key.Comment
	if g == nil || len(g.Comments) == 0 || g.Comments[0] == nil || g.Comments[0].Token == nil {
		return false
	}
	pos := g.Comments[0].Token.Position
	return pos != nil && key.Start.Position != nil && pos.Line == key.Start.Position.Line
}

// commentAfterIndicator returns key, the text of an explicit key, with
// comment on the line of its `?`, as in "? # c\n  a". The comment ends that
// line with its own line break, or with "\n" when it has none. The text of
// a comment also holds the blank lines below it when one of them holds
// spaces or tabs, as in "? # c\n  \n  a", and those lines remain.
// formatMappingKey can write a space and a line break after the `?` when a
// comment follows it on its line. The comment already ends the line of the
// `?`, so commentAfterIndicator drops that space and that line break.
func commentAfterIndicator(key, comment string) string {
	i := strings.Index(key, "?") + 1
	body := strings.TrimRight(comment, " \t\r\n")
	tail := strings.TrimLeft(comment[len(body):], " \t")
	lineBreaks := tail[:strings.LastIndexAny(tail, "\r\n")+1]
	if lineBreaks == "" {
		lineBreaks = "\n"
	}
	rest, ok := strings.CutPrefix(key[i:], " \r\n")
	if !ok {
		rest = strings.TrimPrefix(rest, " \n")
	}
	if strings.HasSuffix(lineBreaks, "\r") && strings.HasPrefix(rest, "\n") {
		// A "\r" right before a "\n" reads as one line break with it.
		lineBreaks += "\n"
	}
	return key[:i] + " " + strings.TrimLeft(body, " \t") + lineBreaks + rest
}

// commentOnLine reports whether a comment follows tk on its line.
func commentOnLine(tk *token.Token) bool {
	next := tk.Next
	return next != nil && next.Type == token.CommentType && next.Position != nil && tk.Position != nil &&
		next.Position.Line == tk.Position.Line
}

// keyIndicator writes tk, the `?` of an explicit key. The scanner of
// internal/yamlscan gives the blanks between a "-" or a `?` and a `?`
// after it on the same line to the text of the later `?`, as in " ?" for
// "- ? a". The parser refuses the key that follows "-?" or "??". So
// keyIndicator writes a space before the `?` for each column between the
// two tokens, when the text of the `?` does not start with blanks. The
// colon of the key then keeps its column relative to the `?`.
//
// The `?` that the parser puts in front of a flow collection key does not
// have text. The text of the key holds the blanks after the "-" or the
// `?`, as in " [" for "- [a]: b". So keyIndicator does not write blanks
// for such a `?`.
//
// Below a comment line, the scanner gives the indent of a `?` that starts
// its line to the text of the `?`, and the line break before it to the
// comment, as in "  ?" for "- ? a\n  # c\n  ? b". With comments, the
// formatter writes those comments, and each ends its line. A `?` at column 0
// reads as a key of an outer mapping. So keyIndicator writes the indent of a
// `?` whose text holds a line break before it, as keyLineIndent finds it. It
// also writes the indent of the `?` of an entry of a block mapping after the
// comments that the formatter writes.
//
// Above a line of spaces or tabs, the text of a `?` also holds the line
// break after it. Go-yaml reads a `?` that ends its line as a plain scalar,
// so keyIndicator writes a space after such a `?`, as in "? \n\n  a".
func (f *Formatter) keyIndicator(tk *token.Token) string {
	text := f.origin(tk)
	if tk.Position != nil {
		text = f.keyLineIndent(tk, text)
	}
	if tk.Origin == "" {
		return text
	}
	if i := strings.LastIndex(text, tk.Value) + 1; startsWithLineBreak(text[i:]) {
		text = text[:i] + " " + text[i:]
	}
	prev := tk.Prev
	if prev == nil || prev.Position == nil || tk.Position == nil || prev.Position.Line != tk.Position.Line ||
		(prev.Type != token.SequenceEntryType && prev.Type != token.MappingKeyType) || leadingBlanks(text) != "" {
		return text
	}
	gap := tk.Position.Column - prev.Position.Column - len(prev.Value)
	return strings.Repeat(" ", max(gap, 1)) + text
}

// keyLineIndent returns text, the text of tk, a `?`, with the blanks
// that bring the `?` to its column when tk starts its line. The `?`
// starts its line when text holds a line break before it. Without such a
// line break, keyLineIndent reads the line that the formatter wrote
// before the `?` of an entry of a block mapping, as markKey records it.
// The `?` starts its line when that line holds only blanks, and those
// blanks count toward its column. The line can hold the indent of the token
// before a comment that the formatter does not write. One such comment is a
// comment line in the text of an anchor that a parse without comments
// reads.
//
// Any other `?` without such a line break keeps its text. keyLineStart
// writes the line break and the indent before the first `?` of a block
// mapping. The column of a `?` in a flow collection does not change how
// the text reads. A `?` whose text already reaches its column keeps its
// text.
func (f *Formatter) keyLineIndent(tk *token.Token, text string) string {
	mark := strings.Index(text, tk.Value)
	if mark < 0 {
		return text
	}
	start := strings.LastIndexAny(text[:mark], "\r\n") + 1
	blanks := text[start:mark]
	if strings.Trim(blanks, " \t") != "" {
		return text
	}
	if start == 0 {
		if tk != f.keyStart || strings.Trim(f.keyLine, " \t") != "" {
			return text
		}
		// niceyaml: below a comment line, the scanner gives the `?` the
		// indent of its line, as in "  ?". The line that the formatter
		// wrote can hold the indent of the comment already, when it leaves
		// the comment out. The `?` then drops the blanks that push it past
		// its column.
		if over := len(f.keyLine) + len(blanks) - (tk.Position.Column - 1); over > 0 {
			cut := min(over, len(blanks))
			text, blanks = text[cut:], blanks[cut:]
		}
		blanks = f.keyLine + blanks
	}
	return text[:start] + strings.Repeat(" ", max(tk.Position.Column-1-len(blanks), 0)) + text[start:]
}

// markKey records the text that the formatter wrote before the `?` of
// key on the line of the `?`, for keyLineIndent. That text is before and
// then head. markKey records it only when before or head holds a line
// break. It returns a function that restores the record that it
// replaced.
func (f *Formatter) markKey(key *ast.MappingKeyNode, before, head string) func() {
	start, line := f.keyStart, f.keyLine
	if i := strings.LastIndexAny(head, "\r\n"); i >= 0 {
		f.keyStart, f.keyLine = key.Start, head[i+1:]
	} else if i := strings.LastIndexAny(before, "\r\n"); i >= 0 {
		f.keyStart, f.keyLine = key.Start, before[i+1:]+head
	}
	return func() { f.keyStart, f.keyLine = start, line }
}

// formatSequence writes n. A comment line before a "," or the "]" of a
// flow sequence does not belong to any node. Go-yaml writes an empty line
// in its place, or nothing when the node that it formats holds a comment.
// The formatter writes the comment line in its place. Go-yaml leaves out a
// "," right before the "]". Comment lines can come before such a ",", or
// a line comment can end the line before it. The formatter then writes
// the blanks before the ",", so the "]" keeps its column.
//
// The formatter writes each comment of the comment group of a flow
// sequence where splitFlowComment places it. It writes the comment lines
// above the sequence before the "[" and the comment after the "[" right
// after it. It writes the comment after the "]" after the "]", also when
// the parser drops that comment, as closingLineComment describes.
func (f *Formatter) formatSequence(n *ast.SequenceNode) string {
	defer f.enterLevel()()
	var ret string
	var after *ast.CommentGroupNode
	if !n.IsFlowStyle {
		defer f.enterBlock(n)()
	}
	if n.IsFlowStyle {
		f.flow++
		f.flowSequences = append(f.flowSequences, true)
		defer func() {
			f.flow--
			f.flowSequences = f.flowSequences[:len(f.flowSequences)-1]
		}()
		var above, inside *ast.CommentGroupNode
		// niceyaml: yamlparse.ValueComment gives back the comments that
		// the parser moves off a flow collection.
		above, inside, after = splitFlowComment(yamlparse.ValueComment(n), n)
		ret = f.formatCommentGroup(above) + f.origin(n.Start) + f.formatCommentGroup(inside)
		if n.Start != nil && n.Start.Type == token.SequenceStartType {
			defer f.markUnread(n)()
		}
	} else {
		// add head comment.
		ret += f.formatCommentGroup(headOnly(n))
	}
	// closePair reports whether the entry that the formatter wrote last
	// is a pair that formatMapping opened with a "{". The formatter writes the
	// "}" before the content of the text that follows the pair, which starts
	// with a "," or with the "]". The text of the pair can end with the line
	// break of a line comment. A "}" there starts its line at column 0, outside
	// the block node that holds the flow sequence.
	closePair := false
	// niceyaml: formatSequence adds the text of each entry to a builder. So the
	// formatter does not copy the text that it wrote before the entry. The
	// entry of a flow sequence reads only the end of that text, as textEnd
	// gives it.
	var b strings.Builder
	b.WriteString(ret)
	for i, entry := range n.Entries {
		if n.IsFlowStyle {
			text := f.formatFlowSequenceEntry(textEnd(b.String()), entry)
			if closePair {
				text = beforeContent(text, "}")
			}
			closePair, f.openPair = f.openPair, false
			b.WriteString(text)
		} else {
			leave := f.enterEntry(i < len(n.Entries)-1)
			b.WriteString(f.formatNode(entry))
			leave()
		}
	}
	ret = b.String()
	if n.IsFlowStyle {
		var end string
		if comma := trailingComma(n.End); comma != nil {
			if _, ok := f.leadOf(comma); ok || endsWithLineBreak(ret) {
				end += f.unreadLead(ret+end, comma)
				end += strings.TrimSuffix(f.origin(comma), ",")
			}
		}
		// niceyaml: the foot comment of a flow sequence holds the line
		// comment after its last ",", as in "[a, # c\n]", and the comment
		// lines below it at the root. The text writes the comments that
		// come before the "]" in the document before it, and the others
		// after it. Go-yaml's parser drops the line comment after the last
		// ",".
		foot := n.FootComment
		if foot != nil && n.End != nil {
			var inner *ast.CommentGroupNode
			inner, foot = splitCommentGroup(foot, n.End)
			end += f.formatCommentGroup(inner)
		}
		end += f.unreadLead(ret+end, n.End)
		end += f.origin(n.End) + f.closingLineComment(yamlparse.ValueComment(n), n.Start, n.End)
		if closePair {
			end = beforeContent(end, "}")
		}
		ret += end
		ret += f.formatCommentGroup(after)
		ret += f.formatCommentGroup(foot)
		return ret
	}
	ret += f.formatCommentGroup(n.FootComment)
	return ret
}

// headOnly returns the comment of n, a block sequence, without the line
// comment of its first entry. The parser gives the comment after the
// first "-" both to that entry and to n, unless comment lines above the
// "-" take its place in n. The entry writes the comment after its "-", so
// n leaves it out. A copy of the comment before the "-" ends the line of
// each "-" that comes before n on its line. For "- - # c\n    a: 1", the
// copy gives the text "- # c\n- # c\n    a: 1", which reads as
// [null, {a: 1}] in place of [[{a: 1}]].
func headOnly(n *ast.SequenceNode) *ast.CommentGroupNode {
	if n.Comment == nil || len(n.Entries) == 0 || n.Entries[0] == nil || n.Entries[0].LineComment == nil {
		return n.Comment
	}
	line := make(map[*token.Token]bool)
	for _, cm := range n.Entries[0].LineComment.Comments {
		if cm != nil {
			line[cm.Token] = true
		}
	}
	var head []*ast.CommentNode
	for _, cm := range n.Comment.Comments {
		if cm == nil || !line[cm.Token] {
			head = append(head, cm)
		}
	}
	if len(head) == len(n.Comment.Comments) {
		return n.Comment
	}
	return commentGroup(head)
}

// trailingComma returns the "," right before end, the "]" of a flow
// sequence or the "}" of a flow mapping, or nil when no "," comes right
// before end. Such a "," does not start an entry.
func trailingComma(end *token.Token) *token.Token {
	if end == nil {
		return nil
	}
	tk := end.Prev
	for tk != nil && tk.Type == token.CommentType {
		tk = tk.Prev
	}
	if tk == nil || tk.Type != token.CollectEntryType {
		return nil
	}
	return tk
}

// markUnread adds the tokens of n, a flow sequence in brackets, to
// unread, and returns a function that takes them out again. Those are
// each "," and the "]". The parser refuses a comment line before one of
// them, so no node holds such a line. Niceyaml leaves the line out of
// the tokens that it parses.
func (f *Formatter) markUnread(n *ast.SequenceNode) func() {
	tks := []*token.Token{n.End, trailingComma(n.End)}
	for _, entry := range n.Entries {
		if entry != nil {
			tks = append(tks, entry.Start)
		}
	}
	if f.unread == nil {
		f.unread = make(map[*token.Token]bool)
	}
	for _, tk := range tks {
		if tk != nil {
			f.unread[tk] = true
			f.claimLead(tk)
		}
	}
	return func() {
		for _, tk := range tks {
			delete(f.unread, tk)
		}
	}
}

// formatSequenceEntry writes n, an entry of a block sequence. The parser
// gives the comment on the line of the dash to n. It gives an empty
// entry an implicit null with the text " null". That text follows the
// comment, so it starts the next line and joins the next entry. When
// blanks follow the dash, the dash holds them and the line breaks after
// them. The text of the null then starts a line too. For an implicit null
// as the value of n, the formatter writes "null" right after the dash
// instead. The blanks and the line breaks of the dash and the comment
// follow the "null". formatAfterColon writes the null of a mapping value
// with a comment after its colon in the same way.
func (f *Formatter) formatSequenceEntry(n *ast.SequenceEntryNode) string {
	if null, ok := n.Value.(*ast.NullNode); ok && isImplicitNull(null) && n.Start != nil {
		head := f.formatCommentGroup(n.HeadComment)
		dash := f.origin(n.Start)
		trimmed := strings.TrimRight(dash, " \t\r\n")
		return head + trimmed + " null" + dash[len(trimmed):] +
			f.formatCommentGroup(n.LineComment) + f.formatCommentGroup(null.Comment)
	}
	return f.formatCommentGroup(n.HeadComment) + f.origin(n.Start) + f.formatCommentGroup(n.LineComment) + f.formatNode(n.Value)
}

// formatFlowSequenceEntry writes n, an entry of a flow sequence, as
// formatSequenceEntry does. It writes the value of n with
// formatCommentsFirst. The argument before is the end of the text that the
// formatter wrote before n, as textEnd gives it.
//
// The parser gives the comment lines above the value of n to the value as
// its head comment, as in "[\n# c\n2 # d\n]". That comment takes the
// place of the line comment of the value. The formatter writes the line
// comment after the value, as unheldLineComment finds it. The parser gives
// the comment on the last line of a value that spans lines to that value
// as its line comment, as in "[\nb\nc # d\n]" or "[\nx: b\nc # d\n]".
// So a head comment takes its place too. The key of a pair with a colon
// and an empty value ends before the colon, as in "[?\n# c\na # d\n:]".
// So formatScalar writes the comment of a scalar key, and
// closingLineComment writes the comment of a flow collection key, as in
// "[?\n# c\n[a] # d\n:]". The formatter writes the comment here only
// when the last token of the value ends the entry, as
// endsFlowSequenceEntry reports, or when no other formatter wrote it.
//
// A plain scalar keeps the blanks before the "#" of the comment in its
// own text. The formatter writes ": null" after the key of a pair without
// a colon, after those blanks, as in "[? &k\n# c\na # d\n]". So it writes
// a space between the null and a comment that starts with its "#", as
// formatAfterColon does.
func (f *Formatter) formatFlowSequenceEntry(before string, n *ast.SequenceEntryNode) string {
	head := f.formatCommentGroup(n.HeadComment)
	ret := head + f.unreadLead(before+head, n.Start) + f.origin(n.Start) + f.formatCommentGroup(n.LineComment) +
		f.formatCommentsFirst(n.Value, getFirstToken(n.Value))
	end := entryValueToken(n.Value)
	if cm := f.unheldLineComment(end); cm != nil &&
		(f.endsFlowSequenceEntry(end) || !f.written[cm]) {
		if !f.written[cm] {
			f.spend(cm)
		}
		f.write(cm)
		if strings.HasPrefix(cm.Origin, "#") && ret != "" && !strings.ContainsAny(ret[len(ret)-1:], " \t\r\n") {
			ret += " "
		}
		ret += lineBlanks(cm)
	}
	return ret
}

// entryValueToken returns the last token of n, the value of a flow
// sequence entry, as lastValueToken finds it. When n is the single pair
// of the entry, as in "[x: b]", it returns the last token of the value of
// the pair. When the pair leaves out its value, as in "[? b]", it returns
// the last token of its key.
func entryValueToken(n ast.Node) *token.Token {
	pair := flowSequencePair(n)
	if pair == nil {
		return lastValueToken(n)
	}
	if !isImplicitNull(pair.Value) {
		return lastValueToken(pair.Value)
	}
	if key, ok := pair.Key.(*ast.MappingKeyNode); ok {
		return lastValueToken(key.Value)
	}
	return lastValueToken(pair.Key)
}

// formatAnchor writes n with the comment lines above it, as headComment
// writes them.
func (f *Formatter) formatAnchor(n *ast.AnchorNode) string {
	return f.headComment(n.Comment, n.Start) + f.formatAnchorBody(n)
}

// formatAnchorBody writes n without the comment lines above it.
func (f *Formatter) formatAnchorBody(n *ast.AnchorNode) string {
	if tag, ok := n.Value.(*ast.TagNode); ok {
		// Some cases below write the node of the tag without formatTag.
		defer f.quoteUnder(tag)()
	}
	if null, ok := n.Value.(*ast.NullNode); ok && outsideParse(null) {
		if f.anchoredKeyBeforeContinuedValue(n) {
			// niceyaml: an anchored implicit key without content before a
			// continued value, as in "&x : |", holds a null. The formatter
			// writes that null without the anchor, as
			// anchoredKeyBeforeContinuedValue describes. The blanks before
			// the anchor start the key.
			return leadingBlanks(f.origin(n.Start)) + "null"
		}
		// The parser gives the null of an anchor alone the text " null".
		// That text follows the comment of the anchor, so it starts the
		// next line and joins the next entry. The formatter writes
		// "null" after the name and before its spaces and comment. The
		// text keeps the "null" for an anchor alone at the end of a
		// block collection too.
		return f.anchorWithValue(n, null, "null")
	}
	if tag, ok := n.Value.(*ast.TagNode); ok && f.tagKeyBeforeBlockScalar(tag) {
		// niceyaml: on an implicit key before a block scalar, the
		// formatter writes the tag alone without the anchor, as
		// tagKeyBeforeBlockScalar describes. The blanks before the
		// anchor start the key. colonText writes only ":" after an
		// anchored secondary scalar tag, so bareKeyTag writes the blanks
		// before the colon.
		return leadingBlanks(f.origin(n.Start)) + f.bareKeyTag(tag, false) + f.tagLineComment(tag)
	}
	if tag, ok := n.Value.(*ast.TagNode); ok && f.implicitKey > 0 && f.bareTagKeyBeforeColon(tag) {
		// niceyaml: go-yaml refuses the bare tag of such a key,
		// also under a `?` after the anchor, as bareTagKeyBeforeColon
		// describes. So the formatter writes the tag under a `?` without
		// the anchor. The blanks before the anchor start the key.
		start := leadingBlanks(f.origin(n.Start))
		if text, ok := f.explicitKeyBeforeColon(tag); ok {
			return start + strings.TrimLeft(text, " \t")
		}
	}
	if f.anchoredKeyBeforeContinuedValue(n) {
		// niceyaml: on an implicit key before a continued value, the
		// formatter writes the scalar of the key without the anchor, as
		// anchoredKeyBeforeContinuedValue describes. The blanks before the
		// anchor start the key.
		return leadingBlanks(f.origin(n.Start)) + strings.TrimLeft(f.formatNode(n.Value), " \t")
	}
	if text, ok := tagDefault(n.Value); ok {
		// An anchor alone after a secondary scalar tag holds the default
		// value of the tag, which the text of the parse leaves out. The
		// formatter writes that value after the name, as formatTag does
		// after the tag. The text of one entry of the collection needs
		// that value too, so the formatter writes it outside a flow
		// collection as well. It writes the value before the comment of the
		// name. The formatter does not write the text that it keeps for the
		// token of the value. That text can be "null" without a blank ahead,
		// and it then joins the name.
		name := f.propOrigin(n.Name.GetToken())
		trimmed := strings.TrimRight(name, " \t\r\n")
		return f.origin(n.Start) + trimmed + " " + text + name[len(trimmed):] +
			f.formatCommentGroup(nameGroup(n)) + f.formatCommentGroup(yamlparse.ValueComment(n.Value))
	}
	anchor := f.origin(n.Start) + f.propOrigin(n.Name.GetToken())
	comment := f.formatCommentGroup(nameGroup(n))
	name := "&" + n.Name.GetToken().Value
	var (
		tagText, tagName, tagComment string
		tagLine                      int
		aliasTag                     *ast.TagNode
		keyBelow                     bool
	)
	value := n.Value
	if tag, ok := value.(*ast.TagNode); ok && hasContent(tag) {
		tagHead := f.headComment(tag.Comment, tag.Start)
		tagText = f.propOrigin(tag.Start)
		if text, ok := f.emptySequenceTag(tag); ok {
			// The "[]" after a "!!seq" or "!!omap" tag without content
			// follows the tag, as formatTag writes it.
			tagText = text
		}
		if f.implicitKey == 0 {
			// The line comment of the tag ends the line of the tag, as
			// formatTag writes it.
			tagComment = f.tagLineComment(tag)
		}
		tagLine = tag.Start.Position.Line
		tagName = f.tagValue(tag.Start)
		lifts := f.liftsAliasTag(tag)
		if column, merge, ok := f.collectionTagBeforeKey(tag); ok {
			// niceyaml: the key of the mapping starts the next line, and a
			// plain "<<" key takes quotes, as collectionTagBeforeKey
			// describes.
			tagText = f.tagAboveKey(tag, tagText, column)
			keyBelow = true
			defer f.quoteMergeKey(merge)()
		} else if i := strings.Index(tagText, tagName); i >= 0 && (f.aliasThroughTag(tag) || lifts) {
			// niceyaml: the anchor holds a tag before an alias that the
			// decoder reads without the tag, as in "&y !t *x". The text
			// leaves out the tag, as formatTag does without the anchor. The
			// alias writes a tag that liftsAliasTag reports right before
			// the scalar of its anchor, as in "&y !!int 1" for
			// "&y !!int *x" when x anchors "!t 1".
			tagText, tagName = f.dropProp(tagText, i, tag.Start), ""
			if lifts {
				aliasTag = tag
			}
		}
		// The comment lines above the tag stand before it, as formatTag
		// writes them.
		tagText = tagHead + tagText
		value = tag.Value
	}
	var text string
	if tag, ok := value.(*ast.TagNode); ok && f.flow == 0 {
		if def, ok := tagDefault(tag.Value); ok {
			// Go-yaml groups an anchor only with a scalar on its line,
			// and the value of a secondary scalar tag without content
			// sits outside the tokens of the parse. So it refuses the
			// text "? &x !!str" before a colon on the next line. The
			// formatter writes the default value of the tag after the
			// tag, as it does in a flow collection. The line comment of
			// the tag follows, as formatTag writes it.
			text = f.tagWithDefault(tag, def, f.tagLineComment(tag))
		}
	}
	if tag, ok := n.Value.(*ast.TagNode); ok && text == "" && !propsAboveNode(n, value) {
		if i := strings.LastIndex(tagText, tagName); i >= 0 && tagName == f.tagValue(tag.Start) && f.liftsTag(tag) {
			// The formatter writes the tag right before its plain scalar, or
			// before the header of its block scalar, as joinTagNode does.
			f.lift(tag)
			tagText = f.dropProp(tagText, i, tag.Start)
		}
	}
	if text == "" {
		f.aliasTag = aliasTag
		text = f.formatNode(value)
		f.aliasTag = nil
	}
	if keyBelow {
		// tagText ends with the indent of the key.
		text = strings.TrimLeft(text, " \t")
	} else if tag, ok := n.Value.(*ast.TagNode); ok && tagName != "" {
		// niceyaml: a key whose text starts with a tag or a flow
		// collection starts the next line, as placeTaggedKey describes.
		tagText, text = f.placeTaggedKey(tag, tagText, text)
	}
	lead := headLead(text)
	content := text[len(lead):]
	if !propsAboveNode(n, value) || !strings.Contains(anchor, name) ||
		!strings.Contains(tagText, tagName) || content == "" {
		// A node without text, such as the value that the parser gives a
		// secondary tag before the end of a flow entry, does not give the
		// properties a line to move to.
		return anchor + comment + tagText + tagComment + text
	}
	// Go-yaml groups an anchor, and an anchor with a tag, only with a
	// scalar on their line. So the formatter writes the properties of an
	// explicit key that stand above its node on the line of the node,
	// unless the node is a block collection.
	// The text keeps the lines that held them, with their comments, so its
	// line count does not change. Only blanks stand before the anchor in its
	// text, and only blanks and line breaks after the tag in its text.
	props := name
	anchor = cutProp(anchor, strings.Index(anchor, name), name)
	if tagName != "" {
		props += " " + tagName
		tagText = cutProp(tagText, strings.LastIndex(tagText, tagName), tagName)
	}
	if value.GetToken().Position.Line == tagLine {
		// The node shares the line of the tag, and the blanks only
		// separate the two.
		lead = ""
	}
	return liftedLines(anchor+comment+tagText+tagComment+lead) + props + " " + content
}

// anchorWithValue writes n, an anchor that holds null, a null outside the
// tokens of the parse, with value after the name of the anchor. It writes
// the value before the blanks after the name and before the comments of the
// name and of the null.
func (f *Formatter) anchorWithValue(n *ast.AnchorNode, null *ast.NullNode, value string) string {
	start := f.origin(n.Start)
	name := f.propOrigin(n.Name.GetToken())
	trimmed := strings.TrimRight(name, " \t\r\n")
	return start + trimmed + " " + value + name[len(trimmed):] +
		f.formatCommentGroup(nameGroup(n)) + f.formatCommentGroup(null.Comment)
}

// liftedLines writes layout, the text from the "?" of an explicit key to
// the node of the key without the properties that move to the line of the
// node. Each line before the last keeps its text without the blanks at its
// end, and the first line then starts with one space. Go-yaml reads a "?"
// that ends its line as a plain scalar, so the space remains. When the
// formatter writes the comment on the line of the "?" before layout, the
// line below that comment takes the space, as in
// "{? # c\n \n    &x a : 1}".
func liftedLines(layout string) string {
	lines := strings.Split(layout, "\n")
	for i, l := range lines[:len(lines)-1] {
		body, cr := strings.CutSuffix(l, "\r")
		lines[i] = strings.TrimRight(body, " \t")
		if cr {
			lines[i] += "\r"
		}
	}
	lines[0] = " " + strings.TrimLeft(lines[0], " \t")
	return strings.Join(lines, "\n")
}

// headLead returns the blanks, the line breaks, and the comment lines
// at the start of text, the text of a node. The formatter writes the
// comment lines between a scalar and the "?" above it before the scalar,
// as formatScalar writes them. The formatter writes the properties that move
// to the line of the node after those comment lines, so they remain beside
// the node.
func headLead(text string) string {
	n := 0
	for {
		n = len(text) - len(strings.TrimLeft(text[n:], " \t\r\n"))
		if n == len(text) || text[n] != '#' {
			return text[:n]
		}
		end := strings.IndexAny(text[n:], "\r\n")
		if end < 0 {
			return text
		}
		n += end + 1
	}
}

// cutProp returns text without prop, which starts at i, and without the
// blanks after prop.
func cutProp(text string, i int, prop string) string {
	return text[:i] + strings.TrimLeft(text[i+len(prop):], " \t")
}

// hasContent reports whether the parse holds the value of the tag n. The
// value of a tag without content, which formatTag writes, sits outside the
// tokens of the parse.
func hasContent(n *ast.TagNode) bool {
	if _, ok := tagDefault(n.Value); ok {
		return false
	}
	null, ok := n.Value.(*ast.NullNode)
	return !ok || !outsideParse(null)
}

// startsExplicitKey reports whether prop, the "!" of a tag or the "&" of an
// anchor, is the first token after the `?` of an explicit key. Comments can
// stand between the two.
func startsExplicitKey(prop *token.Token) bool {
	prev := prop.Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}
	return prev != nil && prev.Type == token.MappingKeyType
}

// propsAboveNode reports whether the anchor n is the first property of an
// explicit key and value, its node, starts on a later line. The anchor can
// stand on the line of the "?" or below it. It reports false for a block
// collection, which starts its own line in any layout. The parser refuses
// such a collection on the line of the properties, as in "? &x !!map ? a",
// so the text keeps the properties above it.
func propsAboveNode(n *ast.AnchorNode, value ast.Node) bool {
	tk := value.GetToken()
	return startsExplicitKey(n.Start) &&
		tk != nil && tk.Position.Line > n.Start.Position.Line &&
		!blockCollection(value)
}

// leadingBlanks returns the blanks and line breaks at the start of text.
func leadingBlanks(text string) string {
	return text[:len(text)-len(strings.TrimLeft(text, " \t\r\n"))]
}

// emptyAnchor reports whether n is an anchor that holds a null outside
// the tokens of the parse. A secondary scalar tag before an anchor alone
// gives the anchor the default value of the tag in place of such a null.
func emptyAnchor(n ast.Node) bool {
	anchor, ok := n.(*ast.AnchorNode)
	if !ok {
		return false
	}
	null, ok := anchor.Value.(*ast.NullNode)
	return ok && outsideParse(null)
}

// outsideParse reports whether n is an implicit null that the parser keeps
// outside the tokens of the parse, such as the null of an anchor alone
// before the next entry. The text of the parse does not hold the token of
// such a null.
func outsideParse(n *ast.NullNode) bool {
	return isImplicitNull(n) && n.Token.Prev == nil && n.Token.Next == nil
}

// formatAlias writes n, an alias, with the comment lines above it, as
// formatAliasHead writes them.
func (f *Formatter) formatAlias(n *ast.AliasNode) string {
	return f.formatAliasHead(n, true)
}

// formatAliasHead writes n, an alias. Go-yaml drops the comment lines above
// an alias, and the line comment after it. When withHead is true,
// formatAliasHead writes the comment lines first, as aliasHead finds them,
// and the line comment at the end of the line of n, as aliasLineComment
// finds it. The text of the anchor then follows on the line of n, at the
// indent of n. formatFlow writes the aliases inside the flow text of an
// anchor without those comments.
func (f *Formatter) formatAliasHead(n *ast.AliasNode, withHead bool) (out string) {
	aliasTag := f.aliasTag
	f.aliasTag = nil
	if f.anchorNodeMap != nil {
		var head, comment, brk string
		if withHead {
			head = f.formatCommentGroup(aliasHead(n))
			comment, brk = f.aliasLineComment(n)
		}
		anchorName := f.aliasKey(n)
		node := f.anchorNodeMap[anchorName]
		null, ok := node.(*ast.NullNode)
		if ok && null.Token == n.Start || node != nil && f.expanding[anchorName] {
			text := "null"
			if aliasTag != nil {
				// niceyaml: the alias writes its tag with the scalar that
				// the decoder reads for the null under it, as
				// liftsAliasTag describes.
				quoted, _ := liftedScalar(aliasTag, f.aliasScalar(n))
				text = f.aliasTagText(aliasTag, quoted)
			}
			org := f.origin(n.Start)
			if comment == "" && f.flow == 0 {
				// niceyaml: the name of the alias holds the line breaks
				// after it when a blank follows the name.
				brk = f.aliasBreaks(n)
			}
			return head + org[:len(org)-len(strings.TrimLeft(org, " \t\r\n"))] + text + comment + brk
		}
		if node != nil && f.budget != nil && f.budget.Spent() {
			return ""
		}
		var (
			scalar ast.Node
			quoted string
		)
		if aliasTag != nil && node != nil {
			// niceyaml: the alias writes its tag right before the
			// scalar that aliasScalar finds, as liftsAliasTag
			// describes.
			end := f.aliasScalar(n)
			scalar = end.node
			quoted, _ = liftedScalar(aliasTag, end)
		}
		if node != nil {
			// The anchor can sit in another parse than n, such as a
			// document that a resolver from ResolveAlias reads.
			f.readParse(getFirstToken(node))
			if scalar != nil {
				f.readParse(getFirstToken(scalar))
			}
			f.hold(node)
			if scalar != nil {
				// The scalar can sit under another anchor than node.
				f.hold(scalar)
			}
			// The anchor can be the value of a pair whose colon holds a
			// comment, which the parser gives to a node of the anchor.
			// That comment belongs to the line of the key of the pair.
			var skip []*ast.CommentNode
			for _, cm := range valueColonComment(node) {
				if !f.moved[cm.Token] {
					skip = append(skip, cm)
				}
			}
			f.move(skip)
			defer f.unmove(skip)
			// The blanks and the line breaks before the alias place the
			// text of the anchor, such as on the line after a dash with a
			// line comment. The alias reads them before it writes the
			// anchor. An alias inside the anchor whose text ends its line
			// marks the line as ended. The formatter then strips the line
			// breaks from the next origin that it reads.
			org := f.origin(n.Start)
			lead := org[:len(org)-len(strings.TrimLeft(org, " \t\r\n"))]
			f.expanding[anchorName] = true
			if f.aliases == 0 {
				f.outer = n
			}
			f.aliases++
			// The alias takes its text off the budget when the text holds
			// its indent and its place, less what the aliases inside took.
			// An alias that the budget refuses before it writes its text
			// has taken that text already.
			start := f.charged
			refused := false
			defer func() {
				if !refused {
					f.charge(len(out)-len(head), start)
				}
			}()
			var formatted string
			nullNode, null := scalar.(*ast.NullNode)
			_, literal := scalar.(*ast.LiteralNode)
			if null || literal && f.flow == 0 && quoted != "" {
				// niceyaml: the decoder reads the alias of a null, or of a
				// block scalar under a core tag of the anchor, as the
				// scalar that liftedScalar gives. The alias writes the tag
				// with that scalar after it, without the props of the
				// anchor, as in "c: !!str \"[]\"" for "c: !!str *x" when
				// x anchors "!!binary" without content.
				text := f.aliasTagText(aliasTag, quoted)
				switch {
				case null && f.flow > 0:
					// flowLead writes the comments after the name of the
					// anchor, or else those right before the null.
					value := scalar
					if len(anchorLead(node)) > 0 {
						value = node
					}
					formatted = f.flowLead(lead, n, value, "", text)
				case null:
					formatted = lead + f.commentedNull(node, nullNode, skip, text)
				default:
					formatted = lead + text
				}
			} else if text, ok := f.customNullText(node); ok {
				// niceyaml: the decoder reads a null under a tag that
				// customStringTag reports as an empty string. So the
				// alias writes `""` after the tag, as the key of the anchor
				// writes it, but without the anchors of the null.
				formatted = lead + text
			} else if text, ok := f.nullAlias(node); ok {
				// niceyaml: go-yaml refuses a binary tag without content.
				// It reads a string tag without content as a null unless
				// the tag is spelled "!!str". So the alias writes the
				// scalar that the decoder reads for the null, as the key
				// of the anchor writes it, but without the anchors of
				// the null.
				formatted = lead + text
			} else if f.flow > 0 {
				// The layout of the anchor can be one that a flow
				// collection does not allow, such as a block mapping, so
				// the alias writes the anchor in flow style. It writes the tag
				// that liftsAliasTag reports right before the scalar of the
				// anchor, in place of the props of the anchor.
				tag, value := "", node
				if scalar != nil {
					tag, value = f.tagValue(aliasTag.Start), scalar
				}
				formatted = f.flowLead(lead, n, value, tag, quoted)
			} else if tag, ok := node.(*ast.TagNode); ok && bareNullTag(tag) && tagBeforeColon(tag) {
				// niceyaml: the anchor is a key that holds only a tag
				// right before its colon, as in "&x !t : 1". Go-yaml
				// reads every line after a bare tag into the value of the
				// tag, so it reads "c: !t \nd: 3" as {c: {d: 3}}.
				// The alias writes the null that the decoder reads for
				// the tag.
				formatted = lead + "null"
			} else if _, ok := tagDefault(node); ok {
				// The anchor holds the value that the parser gives a
				// secondary scalar tag without content before it, as in
				// "[!!null &x ]". The token of that value does not hold a
				// blank ahead of it. Without the blanks that the alias
				// writes before the value, the text "k:null" reads as a
				// string.
				formatted = f.formatFlow(node)
			} else {
				f.unwriteLead(node)
				// The anchor can hold a comment when the node that the
				// formatter formats does not hold one. The anchor then
				// writes its comments from its nodes, in the way that the
				// formatter writes the comments of a node that holds
				// one. The comments after the name of the anchor do not
				// belong to a node of the anchor, and they end the line of
				// the name. The alias writes them before the anchor.
				lead := anchorLead(node)
				exists := f.existsComment
				f.existsComment = exists || hasComment(node, skip) || len(lead) > 0
				for _, cm := range lead {
					formatted += f.formatComment(cm)
				}
				quotedToken := f.quoted
				if scalar != nil {
					// niceyaml: the alias writes its tag right before
					// the scalar of the anchor, in place of the props of
					// the anchor, as liftsAliasTag describes.
					f.lifted, f.liftedTag, f.liftedText = scalar.GetToken(), f.tagValue(aliasTag.Start), quoted
					f.quoted = indicatorScalar(scalar)
					formatted += f.formatNode(scalar)
				} else {
					f.quoted = indicatorScalar(node)
					formatted += withoutAnchorName(f.formatNode(node), node)
				}
				f.quoted = quotedToken
				if blockCollection(node) && !startsWithLineBreak(strings.TrimLeft(formatted, " \t")) {
					// niceyaml: both readers refuse a block collection on
					// the line of a colon, as in "c: k: 1". The scanner
					// gives the line break before the collection to the
					// name of the anchor when a blank follows the name, as
					// in "a: &x \n  k: 1". The alias leaves out the name,
					// so it writes that line break itself.
					formatted = nameBreaks(node) + formatted
				}
				f.existsComment = exists
			}
			f.aliases--
			delete(f.expanding, anchorName)
			if f.flow > 0 {
				return head + formatted + comment + brk
			}
			if breaks := f.aliasBreaks(n); breaks != "" && !endsWithLineBreak(strings.TrimRight(formatted, " \t")) {
				// niceyaml: the text of the anchor can end without a line
				// break, such as a scalar that the alias writes in its
				// place or the last node of a reference document. The
				// line breaks after the alias then end its line.
				formatted += breaks
			}
			if body := strings.TrimRight(formatted, "\r\n"); comment != "" && !strings.ContainsAny(body, "\r\n") {
				// The line comment of the alias holds the line break that
				// ends the line of the alias. It takes the place of the
				// line breaks after the text of an anchor on one line, so
				// the comment remains on the line of the alias.
				formatted = body
			}
			if body := strings.TrimRight(formatted, " \t"); endsWithLineBreak(body) {
				// The text of the anchor ends with the indent of the line
				// after the anchor. A block scalar at the end of the
				// anchor reads that indent as one more line of its
				// content. A scalar with keep chomping then reads one more
				// line break. The text of the alias ends its line without
				// that indent.
				formatted = body
			}
			indent := n.GetToken().Position.IndentNum
			f.lineEnded = strings.HasSuffix(formatted, "\n") || strings.HasSuffix(formatted, "\r")
			f.commentIndent = -1
			if f.lineEnded {
				f.commentIndent = indent
				if _, ok := blockScalarOf(f.nodeUnderAliases(n)); ok {
					// No line at the column of the collection that holds
					// the alias reads as content of the scalar.
					f.commentIndent = f.block
				}
			}
			if f.budget != nil && f.budget.Spent() {
				// An alias inside the anchor ran out a bound, so the
				// decoder drops the text.
				refused = true
				return ""
			}
			// If formatted text contains newline characters, indentation needs to be considered.
			// niceyaml: a lone carriage return ends a line too.
			if strings.ContainsAny(formatted, "\r\n") {
				layout := f.indentAlias(formatted, indent)
				if f.budget != nil {
					// The text of an alias deep in its line can run to
					// many times the size of the document, because each
					// line takes the indent of the alias. The alias weighs
					// that text before it writes it. The blanks that start
					// the first line can give way to the blanks before the
					// alias, so they do not count.
					first := layout.lines[0]
					size := layout.size() - (len(first) - len(strings.TrimLeft(first, " \t")))
					if size-(f.charged-start) > f.budget.Bytes {
						f.charge(size, start)
						refused = true
						return ""
					}
				}
				formatted = layout.text()
			}
			if text := strings.TrimLeft(formatted, " \t"); lead != "" && !strings.HasPrefix(text, "\n") && !strings.HasPrefix(text, "\r") {
				// The text of the anchor starts with the blanks after its
				// name. Those blanks place the value right only on the
				// line of a dash or a colon, and a name that ends with a
				// tab leaves none. The alias writes its own blanks and
				// line breaks before the value in their place, so the
				// value sits where the alias sits. The text of a block
				// collection starts with a line break and the indent of
				// its first entry, so it keeps that start. The blanks hold
				// the indent of the line of the alias, so the alias adds
				// them after it indents the lines of the text.
				formatted = lead + text
			}
			if comment == "" {
				return head + formatted
			}
			return head + f.placeAliasComment(formatted, comment, brk, node)
		}
	}
	return f.origin(n.Start) + f.formatNode(n.Value)
}

// withoutAnchorName returns text, the text that an alias writes for node,
// the node of its anchor, without the name of that anchor. Go-yaml does not
// read a null under an anchor as a plain null, so it refuses "{b: &x null}"
// for a map of ints. Go-yaml and the parser also refuse two anchors on one
// node, as in "&z &x !w [1]" for "&z !t *x" when x anchors "!w [1]".
//
// The text holds that name only when a tag stands before the anchor, as in
// "!w &x [1]". The formatter then holds the tag as the node of the anchor. It
// writes the anchor before the tag, as joinTagNode describes. The result
// keeps the blanks and the comment lines before the name.
func withoutAnchorName(text string, node ast.Node) string {
	tag, ok := node.(*ast.TagNode)
	for ok {
		node = tag.Value
		tag, ok = node.(*ast.TagNode)
	}
	anchor, ok := node.(*ast.AnchorNode)
	if !ok {
		return text
	}
	i := len(headLead(text))
	if name := "&" + anchor.Name.GetToken().Value; strings.HasPrefix(text[i:], name) {
		return cutProp(text, i, name)
	}
	return text
}

// nameBreaks returns the line breaks that the scanner gives to the name of
// the anchor of node, as in "&x \n  k: 1". It leaves out the blanks around
// them, because go-yaml refuses a line of only a tab before a block
// collection, as in "&x\n\t\n  k: 1". It returns "" when the name does not
// end its line, or when the first token after the name holds the line
// break, as in "&x\n  k: 1".
func nameBreaks(node ast.Node) string {
	first := getFirstToken(node)
	if first == nil {
		return ""
	}
	name := first.Prev
	for name != nil && name.Type == token.CommentType {
		name = name.Prev
	}
	if name == nil || !isAnchorName(name) {
		return ""
	}
	return tailBreaks(name)
}

// aliasBreaks returns the line breaks that the scanner gives to the name of
// the alias n, as in "*x \n". The scanner gives them to that name when a
// blank follows it, and to the next token otherwise. When the text of the
// anchor does not end with a line break, formatAliasHead writes them after
// it, so the next entry of a block collection starts its own line.
// formatAliasHead also writes them after the null of an alias inside its
// own anchor. aliasBreaks returns "" in an implicit key, because the colon
// follows the alias on its line there. It also returns "" for an alias that
// ends its document, because no entry follows it.
func (f *Formatter) aliasBreaks(n *ast.AliasNode) string {
	name := n.Value.GetToken()
	if f.implicitKey > 0 || name.Next == nil {
		return ""
	}
	return tailBreaks(name)
}

// tailBreaks returns the line breaks at the end of the origin of tk,
// without the blanks around them.
func tailBreaks(tk *token.Token) string {
	text := strings.TrimRight(tk.Origin, " \t\r\n")
	return strings.NewReplacer(" ", "", "\t", "").Replace(tk.Origin[len(text):])
}

// placeAliasComment returns text, the text of the anchor of an alias, with
// comment, the line comment of the alias, on the line where the alias sits
// in the document. After a block scalar header, a dash, or a colon, a
// comment on a later line reads as content of the block scalar or the block
// collection. There, comment follows the header, the tag, or the start of
// text, on the first line of text. Otherwise comment follows the last line
// of text. When text does not end its line, placeAliasComment adds brk, the
// line break of the comment, at its end. The anchor can hold another alias
// under a tag, as in "b: &y !t *x". The text then holds what that alias
// leads to, so placeAliasComment places comment by the node that
// nodeUnderAliases finds.
func (f *Formatter) placeAliasComment(text, comment, brk string, node ast.Node) string {
	target := f.nodeUnderAliases(node)
	if _, literal := target.(*ast.LiteralNode); literal || blockCollection(target) {
		start := len(text) - len(strings.TrimLeft(text, " \t"))
		if i := strings.IndexAny(text[start:], "\r\n"); i >= 0 {
			text = text[:start+i] + comment + text[start+i:]
			if !endsWithLineBreak(text) {
				text += brk
			}
			return text
		}
	}
	body := strings.TrimRight(text, "\r\n")
	if body == text {
		return text + comment + brk
	}
	return body + comment + text[len(body):]
}

// nodeUnderAliases returns the node that n leads to, through every anchor,
// tag, and alias on the way. It stops at an alias of an anchor that the
// formatter is writing out, whose text is "null", and it returns that
// alias. It does the same at an alias that it followed already, which ends
// a loop, and at an alias of an anchor that the formatter does not hold.
//
// The formatter calls nodeUnderAliases at each level of a chain of aliases,
// so nodeUnderAliases keeps its result in aliasEnds under the key of each
// anchor that it followed. It reads a kept result only when the anchor of
// the last alias is open now if and only if it was open then. The formatter
// opens an anchor for the time that it writes the anchor out. An earlier
// anchor of the chain holds only the next alias, so no alias inside it
// leads back to it, unless the chain is a loop. The result of a loop is an
// alias in each case.
func (f *Formatter) nodeUnderAliases(n ast.Node) ast.Node {
	var (
		keys []string
		end  aliasEnd
		seen = map[string]bool{}
	)
	for done := false; !done; {
		switch nn := n.(type) {
		case *ast.TagNode:
			n = nn.Value
		case *ast.AnchorNode:
			n = nn.Value
		case *ast.AliasNode:
			key := f.aliasKey(nn)
			if kept, ok := f.aliasEnds[key]; ok && f.expanding[kept.at] == kept.open {
				end, done = kept, true
				break
			}
			end.at, end.open = key, f.expanding[key]
			node := f.anchorNodeMap[key]
			if node == nil || end.open || seen[key] {
				end.node, done = n, true
				break
			}
			seen[key] = true
			keys = append(keys, key)
			n = node
		default:
			end.node, done = n, true
		}
	}
	if f.aliasEnds == nil {
		f.aliasEnds = map[string]aliasEnd{}
	}
	for _, key := range keys {
		f.aliasEnds[key] = end
	}
	return end.node
}

// aliasEnd holds the result of nodeUnderAliases for the anchor of an alias.
type aliasEnd struct {
	node ast.Node
	// at is the key of the anchor of the last alias that nodeUnderAliases
	// read, and open reports whether the formatter was writing out that
	// anchor.
	at   string
	open bool
}

// aliasHead returns the comment lines above n, an alias, or nil when n
// does not have any. The parser gives those lines to n as its comment, as
// in "-\n  # c\n  *x". The comment of n can also hold comments that do
// not sit above n, such as the comment after the colon of an alias key, as
// in "*x : # c\n  1". The formatter writes those where the parser reads
// them.
func aliasHead(n *ast.AliasNode) *ast.CommentGroupNode {
	if n.Comment == nil || n.Start == nil || n.Start.Position == nil {
		return nil
	}
	var cms []*ast.CommentNode
	for _, cm := range n.Comment.Comments {
		if cm != nil && cm.Token != nil && cm.Token.Position != nil && cm.Token.Position.Line < n.Start.Position.Line {
			cms = append(cms, cm)
		}
	}
	return commentGroup(cms)
}

// aliasComment returns the line comment of n, an alias that the formatter
// writes out, or nil when n does not have one. The parser gives that
// comment to the name of the alias, which the text of the anchor takes the
// place of. The comment holds the line break that ends the line of the
// alias. aliasLineComment and placeAliasComment write it on that line.
func (f *Formatter) aliasComment(n *ast.AliasNode) *ast.CommentGroupNode {
	if n.Value == nil {
		return nil
	}
	return f.lineComment(yamlparse.ValueComment(n.Value), n.Value.GetToken())
}

// aliasLineComment writes the line comment of n, an alias that the
// formatter writes out where n sits in the document. It returns the text of
// the comment without its line break, with a blank before the "#", and that
// line break. A tab before the "#" belongs to the name of the alias, which
// the text of the anchor takes the place of. An implicit key sits on one
// line, so an alias there leaves the comment out, and aliasLineComment
// returns empty strings. The explicit key of a pair in a flow sequence
// keeps the comment, because the text writes the pair in braces. In
// braces, the colon can start the next line, as in "[{? z # d\n  : 1}]".
// The node that the formatter formats might not hold a comment. The parse
// then gives the line break of the comment to the next token too, so
// aliasLineComment spends the comment.
func (f *Formatter) aliasLineComment(n *ast.AliasNode) (string, string) {
	g := f.aliasComment(n)
	if g == nil || f.implicitKey > 0 {
		return "", ""
	}
	for _, cm := range g.Comments {
		if !f.written[cm.Token] {
			f.spend(cm.Token)
		}
		f.write(cm.Token)
	}
	return aliasCommentText(g)
}

// aliasCommentText returns the text of g, the line comment of an alias,
// without its line break, with a blank before the "#", and that line
// break. It leaves the state of the formatter unchanged.
func aliasCommentText(g *ast.CommentGroupNode) (string, string) {
	text := commentText(g)
	body := strings.TrimRight(text, "\r\n")
	brk := text[len(body):]
	if body != "" && !strings.HasPrefix(body, " ") && !strings.HasPrefix(body, "\t") {
		body = " " + body
	}
	return body, brk
}

// lineComment returns the comments of g that the formatter has not moved
// and that stand on the line of tk, or nil when g has none. A tag or the
// name of an alias can also hold a comment line above it.
func (f *Formatter) lineComment(g *ast.CommentGroupNode, tk *token.Token) *ast.CommentGroupNode {
	if g == nil || tk == nil {
		return nil
	}
	var cms []*ast.CommentNode
	for _, cm := range g.Comments {
		if cm != nil && cm.Token != nil && !f.moved[cm.Token] && cm.Token.Position.Line == tk.Position.Line {
			cms = append(cms, cm)
		}
	}
	return commentGroup(cms)
}

// headComment writes the comments of g that the formatter has not moved
// and that stand on a line before the line of tk, the start of an anchor
// or a tag. The parser gives the comment lines above an anchored or a
// tagged value to the anchor or the tag, as in "-\n  # d\n  &x b".
// Go-yaml leaves them out, and with them the line break that ends the
// line before them, so "&x b" joins the line of the "-". The formatter
// writes them before the anchor or the tag, where they stand in the
// document.
func (f *Formatter) headComment(g *ast.CommentGroupNode, tk *token.Token) string {
	if g == nil || tk == nil {
		return ""
	}
	var ret string
	for _, cm := range g.Comments {
		if cm != nil && cm.Token != nil && cm.Token.Position.Line < tk.Position.Line {
			ret += f.formatComment(cm)
		}
	}
	return ret
}

// tagLineComment writes the line comment of the tag n, the comment after n
// on its line. The parser replaces the comment group of a tag with the
// comment lines above the tag, as in "-\n  # d\n  !t # c\n  k: b". The line
// comment then does not belong to any node, and the formatter writes it after
// the tag, as unheldLineComment finds it. The comment holds the line break
// after the tag. A parse without comments does not give any node a comment,
// so the formatter leaves the comment out there, as it leaves out the
// others.
func (f *Formatter) tagLineComment(n *ast.TagNode) string {
	ret := f.formatCommentGroup(f.lineComment(n.Comment, n.Start))
	if cm := f.unheldLineComment(n.Start); cm != nil && f.existsComment {
		if !f.written[cm] {
			f.spend(cm)
		}
		f.write(cm)
		ret += lineBlanks(cm)
	}
	return ret
}

// anchorLead returns the comments right before the first token of n, the
// node of an anchor, that no node of n holds. Those are the comments after
// the name of the anchor, which the anchor holds.
func anchorLead(n ast.Node) []*ast.CommentNode {
	first := getFirstToken(n)
	if first == nil {
		return nil
	}
	own := &Formatter{}
	own.hold(n)
	var lead []*ast.CommentNode
	for tk := first.Prev; tk != nil && tk.Type == token.CommentType; tk = tk.Prev {
		if !own.held[tk] {
			lead = append([]*ast.CommentNode{ast.Comment(tk)}, lead...)
		}
	}
	return lead
}

// flowLead writes node, the anchor of n, in flow style after blanks, the
// blanks before n. It writes a tag that is not empty right before the text
// of node. A scalar that is not empty takes the place of that text, as
// liftedScalar writes it. The comments after the name of the anchor end
// their lines, so flowLead writes them first. A blank comes before the "#"
// of the first comment. The text of node can start with a comment too, such
// as the comment after a tag that aliasThroughTag leaves out. A blank comes
// before that "#" as well. When n starts its line after a comment, the
// blanks are the indent of that line, and the first comment keeps them. The
// anchor follows on a line of its own at the column of n. The parser reads a
// line of a flow collection that starts at that column, because the document
// starts n at it. In the flow text of an outer alias, the anchor takes the
// column that flowIndent holds when that column lies further right, as
// flowProps does. An implicit key sits on one line, so flowLead leaves the
// comments out inside one.
//
// The text of the anchor can hold the lines of an alias inside it, at
// the columns that alias has in the document of the anchor. flowLead
// adds the indent of the line of n to them, as formatAlias does for the
// text of an alias outside a flow collection.
func (f *Formatter) flowLead(blanks string, n *ast.AliasNode, node ast.Node, tag, scalar string) string {
	outer, outerProps, outerLead := f.flowIndent, f.keyProps, f.keyLead
	f.flowIndent = max(n.Start.Position.Column-1, outer) - n.Start.Position.IndentNum
	f.keyProps, f.keyLead = keyScalar(n, node), nil
	text := withoutAnchorName(f.formatFlow(node), node)
	if scalar != "" {
		text = scalar
	}
	if tag != "" {
		text = tag + " " + text
	}
	lead := append(anchorLead(node), f.keyLead...)
	f.flowIndent, f.keyProps, f.keyLead = outer, outerProps, outerLead
	if strings.ContainsAny(text, "\r\n") {
		text = f.addIndentSpace(n.Start.Position.IndentNum, text, true)
	}
	if len(lead) == 0 || f.implicitKey > 0 {
		if blanks == "" && strings.HasPrefix(text, "#") {
			blanks = " "
		}
		return blanks + text
	}
	if trimmed := strings.TrimRight(blanks, " \t"); !endsWithLineBreak(trimmed) && !f.afterCommentLine(n.Start) {
		blanks = trimmed + " "
	}
	indent := strings.Repeat(" ", max(n.Start.Position.Column-1, outer))
	for i, cm := range lead {
		f.write(cm.Token)
		if i > 0 {
			blanks += indent
		}
		blanks += strings.TrimSpace(cm.Token.Origin) + f.lineBreakAfter(cm.Token, cm.Token.Origin)
	}
	return blanks + indent + text
}

// keyScalar reports whether n, an alias, stands under the `?` of an
// explicit key, and node, the anchor of n, holds a scalar under its props.
// A comment line between the `?` and n does not count.
func keyScalar(n *ast.AliasNode, node ast.Node) bool {
	prev := n.Start.Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}
	return prev != nil && prev.Type == token.MappingKeyType && isScalar(node)
}

// isScalar reports whether node, under the anchors and the tags that it
// holds, is a scalar.
func isScalar(node ast.Node) bool {
	for {
		switch nn := node.(type) {
		case *ast.AnchorNode:
			node = nn.Value
		case *ast.TagNode:
			node = nn.Value
		case *ast.MappingNode, *ast.SequenceNode:
			return false
		default:
			return true
		}
	}
}

// afterCommentLine reports whether tk starts its line after a comment
// that the formatter has written. The comment holds the line break before
// tk, so the blanks before tk are the indent of its line.
func (f *Formatter) afterCommentLine(tk *token.Token) bool {
	prev := tk.Prev
	return prev != nil && prev.Type == token.CommentType &&
		prev.Position.Line < tk.Position.Line && f.written[prev]
}

// formatFlowKey writes the key n of a flow mapping as [Formatter.formatFlow]
// does, with an anchor of the key before its tag, as formatFlow writes it.
// So "{!!seq &a [1]: 1}" gives "{&a !!seq [1]: 1}". While formatFlowKey
// writes the key, mergeKey holds the plain "<<" that mergeKeyNode finds, or
// a longer key such as "b<<". So formatFlowString quotes it, as
// formatKeyText describes.
//
// An implicit key sits on one line. An explicit key keeps the comments
// after the name of the anchor of an alias and the line comments of its
// props, which end their lines. The text of such a key then starts with a
// `?`, so the parser reads its lines as one key. The parser reads a
// scalar under the `?` only on the line of its props, so the line
// comments of those props end the line of the `?` there, as in
// "{? # c\n    &y text: 1}".
func (f *Formatter) formatFlowKey(n ast.Node) string {
	explicit := isExplicitKey(n)
	if !explicit {
		f.implicitKey++
		defer func() { f.implicitKey-- }()
	}
	if s := f.mergeKeyNode(n); s != nil {
		prev := f.mergeKey
		f.mergeKey = s
		defer func() { f.mergeKey = prev }()
	}
	if key, ok := n.(*ast.MappingKeyNode); ok {
		n = key.Value
	}
	outerProps, outerLead := f.keyProps, f.keyLead
	f.keyProps, f.keyLead = explicit && isScalar(n), nil
	var text string
	anchor, isAnchor := n.(*ast.AnchorNode)
	switch {
	case isAnchor && tagOverNull(anchor):
		// niceyaml: the anchor holds a tag without content, which the
		// case of an anchor in formatFlow writes.
		text = f.formatFlow(anchor)
	case isAnchor:
		props := f.flowText(anchor.Start) + f.flowText(getFirstToken(anchor.Name))
		text = f.flowProps(props, f.flowComment(f.nameComment(anchor)), f.formatFlow(anchor.Value))
	default:
		text = f.formatFlow(n)
	}
	lead := f.keyLead
	f.keyProps, f.keyLead = outerProps, outerLead
	if len(lead) > 0 {
		// The comments end the line of the `?`, and the scalar shares the
		// line of its props after them, as flowLead writes them.
		indent := strings.Repeat(" ", f.flowIndent)
		var b strings.Builder
		for i, cm := range lead {
			f.write(cm.Token)
			if i > 0 {
				b.WriteString(indent)
			}
			b.WriteString(strings.TrimSpace(cm.Token.Origin) + f.lineBreakAfter(cm.Token, cm.Token.Origin))
		}
		text = " " + b.String() + indent + text
	}
	if explicit && strings.ContainsAny(text, "\r\n") {
		if !strings.HasPrefix(text, " ") {
			text = " " + text
		}
		text = "?" + text
	}
	return text
}

// formatFlow writes n in flow style, so the text reads as the value of n
// inside a flow collection. It writes each collection in flow style and
// leaves out the comments, so the text has one line. The comments after
// the name of the anchor of an alias, the line comment of the name of an
// anchor inside it, and the line comment of a tag are the exceptions.
// flowLead and flowProps write each of them at the end of a line, and the
// text then continues on the next line. formatFlow keeps the text of each
// scalar that reads as the same value inside a flow collection, and
// writes any other string as a double-quoted string.
func (f *Formatter) formatFlow(n ast.Node) string {
	switch nn := n.(type) {
	case *ast.NullNode:
		if text := f.flowText(nn.Token); text != "" {
			return text
		}
		return "null"
	case *ast.BoolNode:
		return f.flowText(nn.Token)
	case *ast.IntegerNode:
		return f.flowText(nn.Token)
	case *ast.FloatNode:
		return f.flowText(nn.Token)
	case *ast.InfinityNode:
		return f.flowText(nn.Token)
	case *ast.NanNode:
		return f.flowText(nn.Token)
	case *ast.StringNode:
		return f.formatFlowString(nn)
	case *ast.LiteralNode:
		if nn.Start == f.quoted {
			return f.quotedText
		}
		return strconv.Quote(nn.Value.Value)
	case *ast.MergeKeyNode:
		return f.flowText(nn.Token)
	case *ast.TagNode:
		defer f.quoteUnder(nn)()
		if nullBelowAnchors(nn.Value) || f.spelledStringDefault(nn) {
			// niceyaml: the document reads a tag without content as a
			// null. A flow collection refuses "!!map null" and
			// "!!set null", and it reads "!t null" as the string "null".
			// So the text writes "null" without the tag, or the text of
			// tagNullText under a string tag or a binary tag, as
			// formatFlowNull does. It keeps the anchor and the line comment
			// of the tag. The text writes `""` without a tag that
			// spelledStringDefault reports in the same way.
			g := f.lineComment(nn.Comment, nn.Start)
			var props string
			value := nn.Value
			if anchor, ok := value.(*ast.AnchorNode); ok {
				props = f.flowText(anchor.Start) + f.flowText(getFirstToken(anchor.Name))
				g = joinComments(g, f.nameComment(anchor))
				value = anchor.Value
			}
			return f.flowProps(props, f.flowComment(g), f.formatFlowNull(nn, value))
		}
		if f.mergeKeyBeforeContinuedValue(nn) {
			// niceyaml: an alias key writes the "<<" of its anchor, or a
			// longer key such as "b<<", without the str tag of the anchor
			// before a continued value, as formatTagBody writes the key.
			// The text keeps the line comment of the tag.
			return f.flowProps("", f.flowComment(f.lineComment(nn.Comment, nn.Start)), f.formatFlow(nn.Value))
		}
		if f.aliasThroughTag(nn) {
			// niceyaml: the text writes the alias without the tag, as
			// formatTag does. It keeps the line comment of the tag.
			return f.flowProps("", f.flowComment(f.lineComment(nn.Comment, nn.Start)), f.formatFlow(nn.Value))
		}
		if f.liftsAliasTag(nn) {
			// niceyaml: the alias writes the tag right before the scalar
			// of its anchor, as liftsAliasTag describes. The text keeps the
			// line comment of the tag.
			g := f.flowComment(f.lineComment(nn.Comment, nn.Start))
			f.aliasTag = nn
			text := f.formatFlow(nn.Value)
			f.aliasTag = nil
			return f.flowProps("", g, text)
		}
		if flowDropsTag(nn) {
			// niceyaml: the text writes the collection without the tag,
			// as flowDropsTag describes. It keeps the anchor and the line
			// comment of the tag.
			g := f.lineComment(nn.Comment, nn.Start)
			var props string
			value := nn.Value
			if anchor, ok := value.(*ast.AnchorNode); ok {
				props = f.flowText(anchor.Start) + f.flowText(getFirstToken(anchor.Name))
				g = joinComments(g, f.nameComment(anchor))
				value = anchor.Value
			}
			return f.flowProps(props, f.flowComment(g), f.formatFlow(value))
		}
		if anchor, ok := nn.Value.(*ast.AnchorNode); ok {
			// The anchor comes before the tag, as joinTagNode writes
			// them, and one comment ends the line of both props.
			props := f.flowText(anchor.Start) + f.flowText(getFirstToken(anchor.Name))
			g := f.flowComment(joinComments(f.lineComment(nn.Comment, nn.Start), f.nameComment(anchor)))
			return f.flowTagProps(nn, props, g, f.formatFlowTagged(anchor.Value))
		}
		g := f.flowComment(f.lineComment(nn.Comment, nn.Start))
		return f.flowTagProps(nn, "", g, f.formatFlowTagged(nn.Value))
	case *ast.AnchorNode:
		name := getFirstToken(nn.Name)
		anchor := f.flowText(nn.Start) + f.flowText(name)
		nameComment := f.nameComment(nn)
		if tag, ok := nn.Value.(*ast.TagNode); ok && (nullBelowAnchors(tag.Value) || f.spelledStringDefault(tag)) {
			tagComment := f.lineComment(tag.Comment, tag.Start)
			// niceyaml: the text writes "null" or `""` without the tag,
			// as the case of a tag does. One comment ends the line of
			// the anchor, and it keeps the comments in document order.
			g := joinComments(nameComment, tagComment)
			return f.flowProps(anchor, f.flowComment(g), f.formatFlowNull(tag, tag.Value))
		}
		if tag, ok := nn.Value.(*ast.TagNode); ok && flowDropsTag(tag) {
			// niceyaml: the text writes the collection without the tag,
			// as flowDropsTag describes. One comment ends the line of
			// the anchor, as it does above a null.
			defer f.quoteUnder(tag)()
			tagComment := f.lineComment(tag.Comment, tag.Start)
			g := joinComments(nameComment, tagComment)
			return f.flowProps(anchor, f.flowComment(g), f.formatFlow(tag.Value))
		}
		if tag, ok := nn.Value.(*ast.TagNode); ok && f.localScalar(tag) != nil && f.localScalar(tag) == tag.Value.GetToken() {
			// The text holds the tag right before its plain scalar, as
			// flowTagProps writes it, and one comment ends the line of
			// the anchor.
			g := f.flowComment(joinComments(nameComment, f.lineComment(tag.Comment, tag.Start)))
			return f.flowTagProps(tag, anchor, g, f.formatFlow(tag.Value))
		}
		return f.flowProps(anchor, f.flowComment(nameComment), f.formatFlow(nn.Value))
	case *ast.AliasNode:
		text := strings.Trim(f.formatAliasHead(nn, false), " \t\r\n")
		if strings.HasPrefix(text, "#") {
			// The text starts with the comments after the name of the
			// anchor, and a blank comes before the "#" of a comment.
			text = " " + text
		}
		return text
	case *ast.MappingKeyNode:
		return f.formatFlow(nn.Value)
	case *ast.MappingNode:
		if len(nn.Values) == 0 {
			defer f.enterLevel()()
		}
		entries := make([]string, 0, len(nn.Values))
		for _, value := range nn.Values {
			entries = append(entries, f.formatFlow(value))
		}
		return "{" + joinFlow(entries) + "}"
	case *ast.MappingValueNode:
		defer f.enterLevel()()
		defer f.enterPair(nn)()
		// niceyaml: go-yaml refuses a "!!" tag outside the secondary scalar
		// tags on a scalar key, as verbatimKeyTag describes.
		f.verbatimKeyTags = f.scalarKey(nn)
		// niceyaml: the document reads the plain "<<" of a key as a string
		// in "{<<}" and in "{<<\n  : 1}". This text writes the colon on
		// the line of the key, so it quotes the "<<", as in
		// "{\"<<\": null}".
		defer f.quoteMergeKey(mergeKeyScalar(nn.Key))()
		key := f.formatFlowKey(nn.Key)
		f.verbatimKeyTags = false
		value := f.formatFlow(nn.Value)
		if !strings.HasPrefix(value, " ") {
			value = " " + value
		}
		return key + ":" + value
	case *ast.SequenceNode:
		defer f.enterLevel()()
		entries := make([]string, 0, len(nn.Values))
		for _, value := range nn.Values {
			entries = append(entries, f.formatFlow(value))
		}
		return "[" + joinFlow(entries) + "]"
	case *ast.SequenceEntryNode:
		return f.formatFlow(nn.Value)
	}
	return ""
}

// flowDropsTag reports whether flow text leaves out n, the tag of a
// collection. It leaves out a "!!merge" tag. niceyaml: go-yaml and the decoder
// read a collection under such a tag only when the collection starts below
// the line of the tag, as in "!!merge\n  a: 1". They refuse the tag before
// a bracket on its line, as in "[!!merge {a: 1}]". The decoder reads the
// collection without the tag as it reads it with the tag. A second tag
// between the "!!merge" tag and the collection keeps its place. So the
// text of "!!merge\n  !!map a: 1" is "!!map {a: 1}".
func flowDropsTag(n *ast.TagNode) bool {
	return yamlscan.NodeTag(n) == token.MergeTag && collectionNode(nodeUnderProps(n))
}

// formatFlowTagged writes n, the node of a tag that the caller writes before
// it, as [Formatter.formatFlow] does. The node can hold a collection tag of
// its own, as in "!t\n  !!map a: 1". niceyaml: go-yaml and the decoder
// refuse two tags before the braces of a mapping, as in "!t !!map {a: 1}".
// So the text leaves out the tag of n, as in "!t {a: 1}". The decoder reads
// that mapping as it reads the mapping with both tags. tagAboveKey leaves
// out the same tag in block text.
func (f *Formatter) formatFlowTagged(n ast.Node) string {
	tag, ok := n.(*ast.TagNode)
	if !ok || !collectionNode(tag.Value) {
		return f.formatFlow(n)
	}
	defer f.quoteUnder(tag)()
	return f.formatFlow(tag.Value)
}

// emptyNullTag reports whether tag is a tag that the decoder reads without
// content as "", as stringTag and customStringTag report.
func emptyNullTag(tag *ast.TagNode) bool {
	return stringTag(tag) || customStringTag(tag)
}

// formatFlowNull writes n, the node of tag without its anchor, as
// [Formatter.formatFlow] does, for a caller that leaves out tag and writes
// the anchor. The node n can be a null that the document leaves out under
// a tag that typedNullTag reports. The text is then that of tagNullText in
// place of "null". The caller writes it after the anchor, as in "&x \"\""
// and "&x !!binary \"\"". The decoder reads such a null as "" or as empty
// bytes, but go-yaml reads "null" without the tag as a null, and a key of
// "null" as the string "null". The text of an alias inside a flow
// collection holds such a node when the anchor reads a block collection,
// as in "x: &r\n  ? !!str\n  : 1\na: [*r]\n".
func (f *Formatter) formatFlowNull(tag *ast.TagNode, n ast.Node) string {
	if !typedNullTag(tag) || !isImplicitNull(n) {
		return f.formatFlow(n)
	}
	return f.tagNullText(tag)
}

// flowComment returns g, the line comment of a tag or of the name of an
// anchor in flow text, when the flow text keeps it, and nil otherwise. An
// implicit key sits on one line, so flowComment drops g inside one. Under
// the `?` of an explicit key, a scalar shares the line of its props, so
// flowComment adds g to keyLead there and drops it from the props.
func (f *Formatter) flowComment(g *ast.CommentGroupNode) *ast.CommentGroupNode {
	if g == nil || f.implicitKey > 0 {
		return nil
	}
	if f.keyProps {
		f.keyLead = append(f.keyLead, g.Comments...)
		return nil
	}
	return g
}

// flowProps writes props, the flow text of a tag or of the name of an
// anchor, before text, the flow text of the node of props. A blank
// separates the two. The line comment g of props, which flowComment
// returns, ends their line. So flowProps writes it after props, with a
// blank before the "#". The text of the node then starts the next line at
// the column that flowIndent holds. Without props, the text of an alias can
// start with the comment after the name of its anchor, and flowProps keeps
// a blank before that "#" too.
func (f *Formatter) flowProps(props string, g *ast.CommentGroupNode, text string) string {
	if g == nil {
		text = strings.Trim(props+" "+text, " \t\r\n")
		if strings.HasPrefix(text, "#") {
			return " " + text
		}
		return text
	}
	props = strings.Trim(props, " \t\r\n")
	var lineBreak string
	for _, cm := range g.Comments {
		f.write(cm.Token)
		lineBreak = f.lineBreakAfter(cm.Token, cm.Token.Origin)
		props += " " + strings.TrimSpace(cm.Token.Origin)
	}
	return props + lineBreak + strings.Repeat(" ", f.flowIndent) + strings.TrimLeft(text, " \t\r\n")
}

// flowTagProps writes the tag n after anchor, the flow text of the anchor
// of n or "", before text, the flow text of the node of n, as flowProps
// writes props. The line comment g of the props can end their line above
// a plain scalar that localScalar returns. flowTagProps then writes the tag
// right before the scalar, as joinTagNode does, and the comment ends the
// line of the anchor, or a line of its own.
func (f *Formatter) flowTagProps(n *ast.TagNode, anchor string, g *ast.CommentGroupNode, text string) string {
	tag := f.flowText(n.Start)
	if g == nil || f.localScalar(n) == nil {
		return f.flowProps(strings.TrimSpace(anchor+" "+tag), g, text)
	}
	return f.flowProps(anchor, g, tag+" "+strings.TrimLeft(text, " \t\r\n"))
}

// nameComment returns the line comment of the name of n, an anchor, as
// nameGroup finds it, or nil when the name has none.
func (f *Formatter) nameComment(n *ast.AnchorNode) *ast.CommentGroupNode {
	return f.lineComment(nameGroup(n), getFirstToken(n.Name))
}

// nameGroup returns the comment group of the name of n, an anchor. That
// group holds the comment on the line of the anchor. The parser can move
// it to n, as for "a: &x # l\n  1". It does so when the node of n starts
// on a later line and go-yaml writes the text of that node on the line of
// the anchor. Then nameGroup returns the comments of n on the line of n or
// after it. The comment lines above n are the head comment of n, which
// headComment writes.
func nameGroup(n *ast.AnchorNode) *ast.CommentGroupNode {
	if g := n.Name.GetComment(); g != nil {
		return g
	}
	if n.Comment == nil || n.Start == nil || n.Start.Position == nil {
		return nil
	}
	var cms []*ast.CommentNode
	for _, cm := range n.Comment.Comments {
		if cm != nil && cm.Token != nil && cm.Token.Position.Line >= n.Start.Position.Line {
			cms = append(cms, cm)
		}
	}
	return commentGroup(cms)
}

// joinComments returns the comments of a and of b, without the comments
// that both hold, or nil when they hold none.
func joinComments(a, b *ast.CommentGroupNode) *ast.CommentGroupNode {
	var cms []*ast.CommentNode
	seen := make(map[*token.Token]bool)
	for _, g := range []*ast.CommentGroupNode{a, b} {
		if g == nil {
			continue
		}
		for _, cm := range g.Comments {
			if !seen[cm.Token] {
				seen[cm.Token] = true
				cms = append(cms, cm)
			}
		}
	}
	return commentGroup(cms)
}

// joinFlow joins entries, the texts of the entries of a flow collection,
// with a "," and a space. An entry that starts with a blank, such as an
// alias whose text starts with a comment, does not take a second space.
func joinFlow(entries []string) string {
	var b strings.Builder
	for i, entry := range entries {
		if i > 0 {
			b.WriteString(",")
			if !strings.HasPrefix(entry, " ") {
				b.WriteString(" ")
			}
		}
		b.WriteString(entry)
	}
	return b.String()
}

// flowText returns the text of tk without the spaces, the tabs, and the
// line breaks around it. It keeps any other white space, such as a
// no-break space, because a plain scalar keeps it in its value.
func (f *Formatter) flowText(tk *token.Token) string {
	return strings.Trim(f.origin(tk), " \t\r\n")
}

// formatFlowString writes n as text that reads as the same string inside a
// flow collection. A quoted string on one line keeps its text. So does a
// plain string on one line without a flow indicator, a colon, or a tab,
// unless mergeKey holds it or loneIndicator reports it. Go-yaml leaves a tab
// inside a plain scalar out of its value, as flowPlain describes. A plain
// string that starts with a document marker, with "...", or with a byte order
// mark takes double quotes too. The text of an alias key can stand at the
// start of a line, where such a string does not read as itself, as in
// "\"--- a\": 1" for "*x : 1".
func (f *Formatter) formatFlowString(n *ast.StringNode) string {
	text := f.flowText(n.Token)
	if strings.ContainsAny(text, "\r\n") {
		return strconv.Quote(n.Value)
	}
	switch n.Token.Type {
	case token.SingleQuoteType, token.DoubleQuoteType:
		return text
	}
	marker := bom.IsDocumentMarker(text) || strings.HasPrefix(text, "...") || strings.HasPrefix(text, bom.Mark)
	if text == "" || marker || n == f.mergeKey || loneIndicator(text) || strings.ContainsAny(text, ",[]{}:\t") {
		return strconv.Quote(n.Value)
	}
	return text
}

func (f *Formatter) formatNode(n ast.Node) string {
	switch nn := n.(type) {
	case *ast.DocumentNode:
		return f.formatDocument(nn)
	case *ast.NullNode:
		return f.formatNull(nn)
	case *ast.BoolNode:
		return f.formatBool(nn)
	case *ast.IntegerNode:
		return f.formatInteger(nn)
	case *ast.FloatNode:
		return f.formatFloat(nn)
	case *ast.StringNode:
		return f.formatString(nn)
	case *ast.InfinityNode:
		return f.formatInfinity(nn)
	case *ast.NanNode:
		return f.formatNan(nn)
	case *ast.LiteralNode:
		return f.formatLiteral(nn)
	case *ast.DirectiveNode:
		return f.formatDirective(nn)
	case *ast.TagNode:
		return f.formatTag(nn)
	case *ast.MappingNode:
		return f.formatMapping(nn)
	case *ast.MappingKeyNode:
		return f.formatMappingKey(nn)
	case *ast.MappingValueNode:
		return f.formatMappingValue(nn)
	case *ast.MergeKeyNode:
		return f.formatMergeKey(nn)
	case *ast.SequenceNode:
		return f.formatSequence(nn)
	case *ast.SequenceEntryNode:
		return f.formatSequenceEntry(nn)
	case *ast.AnchorNode:
		return f.formatAnchor(nn)
	case *ast.AliasNode:
		return f.formatAlias(nn)
	}
	return ""
}

func (f *Formatter) formatCommentGroup(g *ast.CommentGroupNode) string {
	if g == nil {
		return ""
	}
	var ret string
	for _, cm := range g.Comments {
		ret += f.formatComment(cm)
	}
	return ret
}

func (f *Formatter) formatComment(n *ast.CommentNode) string {
	if n == nil || f.moved[n.Token] || f.leadWritten[n.Token] {
		return ""
	}
	f.write(n.Token)
	return f.capCommentIndent(f.afterAlias(lineBlanks(n.Token)))
}

// capCommentIndent lowers each line of text, a comment after the text of
// an alias that ends its line, to commentIndent. It replaces the spaces and
// the tabs at the start of each line deeper than that indent with the
// spaces of the indent. The text of the alias can end in a block scalar,
// and a line at or past the indent of its content reads as content. After
// the alias in the document, the line reads as a comment.
func (f *Formatter) capCommentIndent(text string) string {
	if f.commentIndent < 0 {
		return text
	}
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		body := strings.TrimLeft(line, " \t")
		if strings.TrimSpace(body) == "" {
			continue
		}
		if len(line)-len(body) > f.commentIndent {
			lines[i] = strings.Repeat(" ", f.commentIndent) + body
		}
	}
	return strings.Join(lines, "")
}

// nolint: unused
func (f *Formatter) formatIndent(col int) string {
	if col <= 1 {
		return ""
	}
	return strings.Repeat(" ", col-1)
}

func (f *Formatter) trimNewLineCharPrefix(v string) string {
	return strings.TrimLeftFunc(v, func(r rune) bool {
		return r == '\n' || r == '\r'
	})
}

func (f *Formatter) trimSpacePrefix(v string) string {
	return strings.TrimLeftFunc(v, func(r rune) bool {
		return r == ' '
	})
}

func (f *Formatter) trimIndentSpace(trimIndentNum int, v string) string {
	if trimIndentNum == 0 {
		return v
	}
	lines, breaks := splitLines(v)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		var cnt int
		out = append(out, strings.TrimLeftFunc(line, func(r rune) bool {
			cnt++
			return r == ' ' && cnt <= trimIndentNum
		}))
	}
	return joinLines(out, breaks)
}

func (f *Formatter) addIndentSpace(indentNum int, v string, isIgnoredFirstLine bool) string {
	if indentNum == 0 {
		return v
	}
	indent := strings.Repeat(" ", indentNum)
	lines, breaks := splitLines(v)
	out := make([]string, 0, len(lines))
	for idx, line := range lines {
		if line == "" || (isIgnoredFirstLine && idx == 0) {
			out = append(out, line)
			continue
		}
		out = append(out, indent+line)
	}
	return joinLines(out, breaks)
}

// splitLines returns the lines of text without their line breaks, and the
// line break after each line. Each "\r\n", each "\n", and each lone "\r" of
// text ends a line. The line break of a lone "\r" is "\n". The element after
// the last line is empty.
func splitLines(text string) (lines, breaks []string) {
	count := lineBreaks(text) + 1
	lines, breaks = make([]string, count), make([]string, count)
	for i := range count - 1 {
		end := strings.IndexAny(text, "\r\n")
		lines[i], breaks[i] = text[:end], lineBreakIn(text[end:min(end+2, len(text))])
		text = text[end+len(breaks[i]):]
	}
	lines[count-1] = text
	return lines, breaks
}

// joinLines returns the text of lines with the line break from breaks after
// each of them, as splitLines returns the two.
func joinLines(lines, breaks []string) string {
	var b strings.Builder
	for i, line := range lines {
		b.WriteString(line)
		b.WriteString(breaks[i])
	}
	return b.String()
}

// normalizeNewLineChars normalize CRLF and CR to LF.
func normalizeNewLineChars(v string) string {
	return strings.ReplaceAll(strings.ReplaceAll(v, "\r\n", "\n"), "\r", "\n")
}
