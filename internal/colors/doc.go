// Package colors combines layered styles and the colors that they set.
//
// A printer can apply several style layers to one region of text. For
// example, a YAML key can carry syntax highlighting and an error highlight
// at once. This package combines those overlapping styles into a single
// [lipgloss.Style].
//
// # Combination Strategies
//
// The package combines a base style with an overlay by blending or by
// overriding.
//
// Blending mixes colors in the CIELAB (LAB) color space, which is close to
// perceptually uniform. For example, a red syntax color and a yellow error
// highlight blend into an orange. Blending also composes the transforms, so
// both apply:
//
//	result := BlendStyles(baseStyle, overlayStyle)
//	// The foreground of result is an even LAB blend of both foregrounds.
//	// The transform of result applies that of the base, then that of the overlay.
//
// Overriding replaces the colors and the transform of the base with those
// that the overlay sets. Use it when the overlay should replace the base
// rather than mix with it:
//
//	result := OverrideStyles(baseStyle, overlayStyle)
//	// The foreground of result is that of the overlay when it sets one.
//	// The transform of result is that of the overlay when it sets one.
//
// Both strategies keep the text attributes of the base, such as bold, and
// add those of the overlay. When one of two colors is nil, invisible, or
// [lipgloss.NoColor], both strategies use the other color.
package colors
