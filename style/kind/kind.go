// Package kind names the kinds of text that a rendering styles.
//
// A [Kind] is the name of one kind of text. It can name a kind of YAML
// token, such as a mapping key or a number, or a diff or error mark. It
// can also name a heading in a status bar, or a piece of the chrome that a
// renderer draws around content, such as a line number. The constants
// follow Pygments token naming conventions where they apply. A
// [go.jacobcolvin.com/niceyaml/style.Styles] value maps each Kind to the
// style it renders with, and a [go.jacobcolvin.com/niceyaml/line.Overlay]
// names the Kind of its highlight.
//
// The package holds only the names and not the styles. The packages that
// mark content, such as line and diff, can therefore import it without a
// dependency on a terminal library.
//
// # Hierarchy
//
// Kinds form a tree, and [Parent] returns the parent of each predefined
// Kind. When a theme sets a Kind, every Kind below it takes the same
// style, unless the theme sets that Kind or a nearer ancestor of it. For
// example, [LiteralNumberFloat] inherits from [LiteralNumber], which
// inherits from [Literal], which inherits from [Text], the root.
//
// This list names the main branches of the tree. It leaves out some of the
// leaves, such as LiteralNumberFloat:
//
//   - Base text: [TextOK], [TextWarn], and [TextError] under [Text].
//   - Comments and directives: [CommentPreproc] under [Comment].
//   - Values: [LiteralString], [LiteralNumber], [LiteralBoolean], and
//     [LiteralNull] under [Literal].
//   - Identifiers: [NameTag], [NameAnchor], [NameAlias], and
//     [NameDecorator] under [Name].
//   - Syntax: [PunctuationMapping], [PunctuationSequence],
//     [PunctuationBlock], [PunctuationCollectEntry], and
//     [PunctuationHeading] under [Punctuation].
//   - Diff markers: [GenericDeleted] and [GenericInserted] under
//     [Generic].
//   - Error and warning markers: [GenericError] under TextError, and
//     [GenericWarn] under TextWarn.
//   - Search and selection highlights: [GenericHighlight] under Generic,
//     and [GenericHighlightDim] under GenericHighlight.
//   - Headings: [GenericHeading] under Generic, and
//     [GenericHeadingAccent], [GenericHeadingSubtle], [GenericHeadingOK],
//     [GenericHeadingWarn], and [GenericHeadingError] under
//     GenericHeading.
//   - Emphasized text: [TextAccentDim] under [TextAccent].
//   - De-emphasized text: [TextSubtleDim] under [TextSubtle].
//   - The chrome that a renderer draws around content: [UI] under
//     Comment, [UILineNumber] and [UIAnnotation] under UI, and
//     [UIHunkHeader] and [UISeparator] under UIAnnotation.
//
// The highlight and heading kinds inherit from [Generic] rather than from
// [Text]. A theme that sets Generic but not these kinds therefore draws
// highlights and headings in its Generic style.
//
// The error and warning markers inherit from the text kind of their
// severity rather than from [Generic]. A theme that sets [TextError] and
// [TextWarn] but not the markers therefore draws the location of each
// error and warning in the style of its message.
//
// The UI kinds inherit from [Comment] rather than from [Text]. A theme
// that does not set any of them draws gutters, annotations, and hunk
// headers in its whole comment style. That style includes any italic,
// bold, or background of the comments along with their color. A theme
// whose comments have one of these attributes should set [UI] through
// [go.jacobcolvin.com/niceyaml/style.Set], as the built-in themes do, so
// that the gutters do not look like comments. A theme that sets UI
// restyles all the chrome at once and does not change the comments.
//
// # Custom Kinds
//
// A program can name a Kind of its own, such as one for search matches,
// below a predefined Kind. [Kind.Child] joins a name to its parent with a
// '.', and [Parent] returns the text before the last '.' of such a Kind.
// The Kind therefore carries its parent in its name, and every theme
// styles it as that parent unless the theme sets the Kind itself:
//
//	const match = kind.GenericHighlight + ".match"
//
//	// Or: var match = kind.GenericHighlight.Child("match")
//
// A custom Kind without a '.' in its name, such as kind.Kind("mine"), has
// [Text] as its parent, so a theme styles it as plain text.
//
// [IsPredefined] reports whether a Kind is predefined, and
// [IsBelowPredefined] reports whether a custom Kind sits below a
// predefined one. A program that reads kinds from a file, such as the keys
// of a theme file, can use both functions to reject a misspelled name.
package kind

import (
	"iter"
	"maps"
	"strings"
)

// Kind names one kind of text that a rendering styles. To name a custom
// Kind, convert a string, as in kind.Kind("mine"), or call [Kind.Child] on
// the Kind that the custom one inherits from.
type Kind string

// Child returns the custom Kind below k that joins k and name with a '.'.
// For a name without a '.', [Parent] returns k for the result, so a theme
// that does not set the child styles it as k:
//
//	kind.GenericHighlight.Child("match") // "genericHighlight.match"
//
// A name with a '.' gives a Kind more than one level below k. [Parent]
// cuts at the last '.', so the parent of k.Child("a.b") is k.Child("a").
//
// Kind is a string type, so a constant can name the same Kind:
//
//	const match = kind.GenericHighlight + ".match"
func (k Kind) Child(name string) Kind {
	return k + "." + Kind(name)
}

// Kinds of YAML tokens and rendered text. Names follow Pygments token
// naming conventions where they apply.
const (
	// Text is the default kind and the root that every other kind inherits
	// from.
	Text Kind = "text"
	// TextAccent styles accented text.
	TextAccent Kind = "textAccent"
	// TextAccentDim styles dimmed accented text.
	TextAccentDim Kind = "textAccentDim"
	// TextSubtle styles de-emphasized text.
	TextSubtle Kind = "textSubtle"
	// TextSubtleDim styles dimmed de-emphasized text.
	TextSubtleDim Kind = "textSubtleDim"
	// TextOK styles success text.
	TextOK Kind = "textOK"
	// TextWarn styles warning text.
	TextWarn Kind = "textWarn"
	// TextError styles error text.
	TextError Kind = "textError"
	// Comment styles comments (#).
	Comment Kind = "comment"
	// CommentPreproc styles directives (%YAML, %TAG).
	CommentPreproc Kind = "commentPreproc"
	// Generic is the parent kind for diff markers, highlights, and
	// headings.
	Generic Kind = "generic"
	// GenericDeleted styles the deleted lines of a diff (-).
	GenericDeleted Kind = "genericDeleted"
	// GenericError styles the location of an error. It inherits from
	// [TextError], so a theme that does not set it draws the location in
	// the style of error text. The children of GenericError style invalid
	// and unknown tokens.
	GenericError Kind = "genericError"
	// GenericErrorInvalid styles invalid tokens.
	GenericErrorInvalid Kind = "genericErrorInvalid"
	// GenericErrorUnknown styles unknown tokens.
	GenericErrorUnknown Kind = "genericErrorUnknown"
	// GenericInserted styles the inserted lines of a diff (+).
	GenericInserted Kind = "genericInserted"
	// GenericWarn styles the location of a warning, as [GenericError]
	// styles the location of an error. It inherits from [TextWarn], so a
	// theme that does not set it draws the location in the style of
	// warning text.
	GenericWarn Kind = "genericWarn"
	// GenericHighlight styles highlights.
	GenericHighlight Kind = "genericHighlight"
	// GenericHighlightDim styles dimmed highlights.
	GenericHighlightDim Kind = "genericHighlightDim"
	// GenericHeading styles headings.
	GenericHeading Kind = "genericHeading"
	// GenericHeadingAccent styles accented headings.
	GenericHeadingAccent Kind = "genericHeadingAccent"
	// GenericHeadingSubtle styles de-emphasized headings.
	GenericHeadingSubtle Kind = "genericHeadingSubtle"
	// GenericHeadingOK styles success headings.
	GenericHeadingOK Kind = "genericHeadingOK"
	// GenericHeadingWarn styles warning headings.
	GenericHeadingWarn Kind = "genericHeadingWarn"
	// GenericHeadingError styles error headings.
	GenericHeadingError Kind = "genericHeadingError"
	// Literal is the parent kind for literal values.
	Literal Kind = "literal"
	// LiteralBoolean styles boolean values (true, false).
	LiteralBoolean Kind = "literalBoolean"
	// LiteralNull styles null values (~, null).
	LiteralNull Kind = "literalNull"
	// LiteralNullImplicit styles implicit nulls (empty values).
	LiteralNullImplicit Kind = "literalNullImplicit"
	// LiteralNumber is the parent kind for number values.
	LiteralNumber Kind = "literalNumber"
	// LiteralNumberBin styles binary integers (0b...).
	LiteralNumberBin Kind = "literalNumberBin"
	// LiteralNumberFloat styles float values (1.5, 2.0).
	LiteralNumberFloat Kind = "literalNumberFloat"
	// LiteralNumberHex styles hex integers (0x...).
	LiteralNumberHex Kind = "literalNumberHex"
	// LiteralNumberInfinity styles infinity (.inf).
	LiteralNumberInfinity Kind = "literalNumberInfinity"
	// LiteralNumberInteger styles integer values (1, 42).
	LiteralNumberInteger Kind = "literalNumberInteger"
	// LiteralNumberNaN styles NaN (.nan).
	LiteralNumberNaN Kind = "literalNumberNaN"
	// LiteralNumberOct styles octal integers (0o...).
	LiteralNumberOct Kind = "literalNumberOct"
	// LiteralString styles unquoted string values.
	LiteralString Kind = "literalString"
	// LiteralStringDouble styles double-quoted strings ("...").
	LiteralStringDouble Kind = "literalStringDouble"
	// LiteralStringSingle styles single-quoted strings ('...').
	LiteralStringSingle Kind = "literalStringSingle"
	// Name is the parent kind for names and references.
	Name Kind = "name"
	// NameAlias styles aliases (*).
	NameAlias Kind = "nameAlias"
	// NameAliasMerge styles merge keys (<<).
	NameAliasMerge Kind = "nameAliasMerge"
	// NameAnchor styles anchors (&).
	NameAnchor Kind = "nameAnchor"
	// NameDecorator styles tags (!tag).
	NameDecorator Kind = "nameDecorator"
	// NameTag styles mapping keys (key:).
	NameTag Kind = "nameTag"
	// Punctuation is the parent kind for punctuation.
	Punctuation Kind = "punctuation"
	// PunctuationBlock is the parent kind for block scalar punctuation.
	PunctuationBlock Kind = "punctuationBlock"
	// PunctuationBlockFolded styles folded block scalar indicators (>).
	PunctuationBlockFolded Kind = "punctuationBlockFolded"
	// PunctuationBlockLiteral styles literal block scalar indicators (|).
	PunctuationBlockLiteral Kind = "punctuationBlockLiteral"
	// PunctuationCollectEntry styles commas (,).
	PunctuationCollectEntry Kind = "punctuationCollectEntry"
	// PunctuationHeading styles document markers (---, ...).
	PunctuationHeading Kind = "punctuationHeading"
	// PunctuationMapping is the parent kind for mapping punctuation.
	PunctuationMapping Kind = "punctuationMapping"
	// PunctuationMappingEnd styles closing braces (}).
	PunctuationMappingEnd Kind = "punctuationMappingEnd"
	// PunctuationMappingStart styles opening braces ({).
	PunctuationMappingStart Kind = "punctuationMappingStart"
	// PunctuationMappingValue styles colons (:).
	PunctuationMappingValue Kind = "punctuationMappingValue"
	// PunctuationSequence is the parent kind for sequence punctuation.
	PunctuationSequence Kind = "punctuationSequence"
	// PunctuationSequenceEnd styles closing brackets (]).
	PunctuationSequenceEnd Kind = "punctuationSequenceEnd"
	// PunctuationSequenceEntry styles the dashes of sequence entries (-).
	PunctuationSequenceEntry Kind = "punctuationSequenceEntry"
	// PunctuationSequenceStart styles opening brackets ([).
	PunctuationSequenceStart Kind = "punctuationSequenceStart"
	// UI is the parent kind for the chrome that a renderer draws around
	// content: gutters, annotations, hunk headers, and separators. It
	// inherits the whole [Comment] style. A theme that does not set UI
	// therefore draws the chrome in the color of the comments and with any
	// italic, bold, or background of theirs. A theme whose comments have
	// one of these attributes should set UI to keep the chrome plain.
	UI Kind = "ui"
	// UILineNumber styles the line numbers of a gutter and the marker of a
	// soft-wrapped continuation row.
	UILineNumber Kind = "uiLineNumber"
	// UIAnnotation styles an annotation that does not name a kind of its
	// own.
	UIAnnotation Kind = "uiAnnotation"
	// UIHunkHeader styles the header above each hunk of a diff, such as
	// "@@ -1,3 +1,4 @@".
	UIHunkHeader Kind = "uiHunkHeader"
	// UISeparator styles the "..." between the hunks of an excerpt and the
	// "..." in place of the columns that a clipped line leaves out. It
	// also styles the divider between the panes of a side-by-side view.
	// When an error excerpt does not mark every problem on a line, the row
	// that counts the rest takes this style too.
	UISeparator Kind = "uiSeparator"
)

// parent holds the inheritance hierarchy of the predefined kinds. Each
// kind maps to its parent. [Text] is the root, so it does not have an
// entry.
var parent = map[Kind]Kind{
	Comment:                  Text,
	CommentPreproc:           Comment,
	Generic:                  Text,
	GenericDeleted:           Generic,
	GenericError:             TextError,
	GenericErrorInvalid:      GenericError,
	GenericErrorUnknown:      GenericError,
	GenericHeading:           Generic,
	GenericHeadingAccent:     GenericHeading,
	GenericHeadingError:      GenericHeading,
	GenericHeadingOK:         GenericHeading,
	GenericHeadingSubtle:     GenericHeading,
	GenericHeadingWarn:       GenericHeading,
	GenericHighlight:         Generic,
	GenericHighlightDim:      GenericHighlight,
	GenericInserted:          Generic,
	GenericWarn:              TextWarn,
	Literal:                  Text,
	LiteralBoolean:           Literal,
	LiteralNull:              Literal,
	LiteralNullImplicit:      LiteralNull,
	LiteralNumber:            Literal,
	LiteralNumberBin:         LiteralNumber,
	LiteralNumberFloat:       LiteralNumber,
	LiteralNumberHex:         LiteralNumber,
	LiteralNumberInfinity:    LiteralNumber,
	LiteralNumberInteger:     LiteralNumber,
	LiteralNumberNaN:         LiteralNumber,
	LiteralNumberOct:         LiteralNumber,
	LiteralString:            Literal,
	LiteralStringDouble:      LiteralString,
	LiteralStringSingle:      LiteralString,
	Name:                     Text,
	NameAlias:                Name,
	NameAliasMerge:           NameAlias,
	NameAnchor:               Name,
	NameDecorator:            Name,
	NameTag:                  Name,
	Punctuation:              Text,
	PunctuationBlock:         Punctuation,
	PunctuationBlockFolded:   PunctuationBlock,
	PunctuationBlockLiteral:  PunctuationBlock,
	PunctuationCollectEntry:  Punctuation,
	PunctuationHeading:       Punctuation,
	PunctuationMapping:       Punctuation,
	PunctuationMappingEnd:    PunctuationMapping,
	PunctuationMappingStart:  PunctuationMapping,
	PunctuationMappingValue:  PunctuationMapping,
	PunctuationSequence:      Punctuation,
	PunctuationSequenceEnd:   PunctuationSequence,
	PunctuationSequenceEntry: PunctuationSequence,
	PunctuationSequenceStart: PunctuationSequence,
	TextAccent:               Text,
	TextAccentDim:            TextAccent,
	TextError:                Text,
	TextOK:                   Text,
	TextSubtle:               Text,
	TextSubtleDim:            TextSubtle,
	TextWarn:                 Text,
	UI:                       Comment,
	UIAnnotation:             UI,
	UIHunkHeader:             UIAnnotation,
	UILineNumber:             UI,
	UISeparator:              UIAnnotation,
}

// Parent returns the parent of k in the hierarchy. The package
// documentation describes the hierarchy of the predefined kinds. For a
// custom [Kind] with a '.' in its name, such as one that [Kind.Child]
// returns, the parent is the text before the last '.'. [Text] is the root,
// and a custom Kind without a '.' does not name a parent, so Parent
// returns Text for both.
func Parent(k Kind) Kind {
	if p, ok := parent[k]; ok {
		return p
	}

	if i := strings.LastIndexByte(string(k), '.'); i >= 0 {
		return k[:i]
	}

	return Text
}

// IsPredefined reports whether k is one of the kinds that this package
// declares, [Text] included. It reports false for custom kinds, such as
// kind.Kind("mine") or kind.GenericHighlight.Child("match"), and for
// misspelled names, such as kind.Kind("literalStrin").
func IsPredefined(k Kind) bool {
	if k == Text {
		return true
	}

	_, ok := parent[k]

	return ok
}

// IsBelowPredefined reports whether k is a custom kind below a predefined
// one, such as one that [Kind.Child] returns for a predefined parent. The
// text of such a kind before its first '.' names the predefined kind.
//
// IsBelowPredefined reports false for predefined kinds and for custom
// kinds without a '.', such as kind.Kind("mine"). It also reports false
// for kinds below a misspelled name, such as
// kind.Kind("genericHighlite.match").
//
// A program that reads kinds from a file should accept a kind only when
// [IsPredefined] or IsBelowPredefined reports true for it.
func IsBelowPredefined(k Kind) bool {
	head, _, ok := strings.Cut(string(k), ".")

	return ok && IsPredefined(Kind(head))
}

// All returns an iterator over every predefined [Kind], [Text] included,
// in an unspecified order.
func All() iter.Seq[Kind] {
	return func(yield func(Kind) bool) {
		if !yield(Text) {
			return
		}

		for k := range maps.Keys(parent) {
			if !yield(k) {
				return
			}
		}
	}
}
