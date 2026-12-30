package input

// metLink returns false, because Plan 9 does not have symbolic links.
func metLink(error) bool {
	return false
}
