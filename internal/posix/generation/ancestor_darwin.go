package generation

import "strings"

// macOS exposes its temporary directories via these system aliases.
// Walk the fixed physical paths, never a caller-supplied link target.
func physicalAncestor(path string) string {
	root, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if root == "var" || root == "tmp" {
		return "/private" + path
	}
	return path
}
