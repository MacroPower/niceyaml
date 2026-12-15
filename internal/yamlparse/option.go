package yamlparse

// Option represents parser's option.
type Option func(p *parser)

// AllowDuplicateMapKey allow the use of keys with the same name in the same map,
// but by default, this is not permitted.
func AllowDuplicateMapKey() Option {
	return func(p *parser) {
		p.allowDuplicateMapKey = true
	}
}

// AnyTagHandle makes the parser read a tag with a named handle, such as
// "!e!" in "!e!int", that no %TAG directive of its document declares. The
// parser reads such a tag as a local tag, as go-yaml does. By default it
// refuses the tag, as YAML does.
func AnyTagHandle() Option {
	return func(p *parser) {
		p.anyTagHandle = true
	}
}
