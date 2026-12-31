// Package layermerge merges the layers of a niceyaml Source that
// NewSourceFromLayers builds.
//
// A [Reader] reads the document of each layer into a [Value], the way the
// go-yaml decoder reads it, with every alias and `<<` merge key resolved.
// [Value.Merge] puts the value of a higher layer over a lower one. A
// mapping merges key by key, and two keys are one key when the decoder
// reads them as one. A sequence or a scalar replaces what lies below it. A
// sequence that an [Appends] names adds its elements to the sequence below
// it instead.
//
// In a layer above the lowest one that holds a value, a written null keeps
// its key out of the merged value. Such a null does not have a tag, or it
// has one that keeps it a null, as in "!!null ~". An anchor can come before
// or after that tag. A tag on an alias of a null is not a tag of the null
// itself.
//
// The entry of a null that keeps its key out remains in the value as a
// removed one, so an error about its key finds that null. Every other null
// keeps the value below it. A sequence keeps each null inside it, also
// under the keys of its elements.
//
// [Value.Layer] is the index of the layer that a value comes from.
// [Value.ErrorLayer] returns the index of the layer that an error at the
// value binds in. It prefers a layer whose errors report positions.
//
// [Value.Find] finds the value at a path. A layer can hold a value at
// another path than the merged document does. A sequence that several
// layers append to holds an element at another index than the layer of the
// element does. A layer can also name a key otherwise than the merged
// document does. [Value.LayerPath] gives a path as one layer holds it. For
// a path at or below an element of a sequence that an Appends names,
// [Value.Element] finds that element.
//
// The keys 0x50 and "0x50" share the text that a path selects them by.
// [Value.Separate] writes the first one as 80, so that each key has a text
// of its own. [Text] writes the merged value as YAML.
package layermerge
