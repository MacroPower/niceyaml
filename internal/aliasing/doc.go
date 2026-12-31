// Package aliasing holds the checks that apply the alias limit of the
// aliaslimit package to a document before the go-yaml decoder reads it. It
// also holds the [Budget] of the source of the document, which the decoder
// and the layer merge apply as they write text.
//
// Where the decoder writes an alias out as text, such as in a key, it
// writes the whole content of the alias. It also reads the mapping of a
// merge key again at every merge. A document of a few hundred bytes can
// therefore take minutes to decode.
//
// [CheckDecode] counts what a decode of the whole document reads. For a
// document past the limit, it returns a [*RatioError] before a decode
// reads a node that holds an alias. The error matches
// [aliaslimit.ErrExcessiveAliasing] and holds the alias that repeats the
// most nodes. Where the decoder writes a node out as text, each alias to a
// scalar copies the text of the scalar. The count therefore weighs such a
// copy by its length in bytes.
//
// Every decode of a niceyaml Node runs [CheckDecode], including the decode
// that the schema validator runs and the decodes of the content and text
// matchers. A registry that routes a document by its content thus refuses
// the same documents that its schemas refuse. A decode by a Node into a
// type that [DecodesTextWith] reports for the unmarshalers of the decode
// runs [CheckDecodeText] as well.
//
// The text that the decoder writes out must also fit the [Budget] of the
// document. The niceyaml package takes the Budget from the document byte
// limit and the depth limit of the source. Those limits bound the text
// that the parser reads. The aliases of a document within those limits can
// still write out far more text, or nest it far deeper.
//
// The readers that write such text count it as they write it. So the
// Budget bounds the text that a read writes and not every alias of the
// document. The decoder counts the text that it hands to the values that
// read text. It fails at the outermost alias whose text passes a bound. A
// niceyaml merge of layers counts the text that it writes for the aliases
// of each layer in the same way. Either failure is an [*ExpansionError].
//
// [CheckDecode] and [CheckDecodeText] read through an alias that only a
// reference document of the decode resolves, such as one of
// niceyaml.WithReferences. The alias counts what the anchor of its name
// holds in the reference documents, and [ReferenceWeights] keeps that
// weight for every document that reads them. For the alias limit, a
// document thus gets the verdict that it gets with the reference anchors
// that it reaches defined inside it. A document that reaches a loop of
// names among the reference anchors is past the limit instead. An alias of
// a name that several reference anchors share weighs the anchor that a
// decode reads for it. ReferenceWeights describes what a loop and a shared
// name weigh.
//
// The text of an alias that reads a reference anchor counts against the
// Budget where a reader writes it, with the text of each alias inside the
// anchor.
//
// The source of a document can turn the limit and the Budget off for all
// of these readers with niceyaml.WithAliasLimit. Both checks then pass
// every node of the document.
//
// Every Node of a document shares one [State], so a check of each item of
// a list counts the document once. [StateOf] returns that State. The State
// also holds the [Facts] of the document, which one walk finds about its
// anchors and aliases. Other readers of the document, such as the decode
// tree and the layer merge, take the Facts from the State too.
package aliasing
