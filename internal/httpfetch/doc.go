// Package httpfetch reads the body of an HTTP resource with a size limit.
//
// A schema registry calls [Get] for each URL that it fetches with its
// client, such as the URL of a schema or of the SchemaStore catalog. Get
// refuses any status other than 200 OK, and any body of more than the
// limit that its caller gives. A limit of [math.MaxInt] reads a body of
// any size. The errors of Get name the URL as [Redacted] spells it, so a
// password that Redacted finds does not reach a message.
package httpfetch
