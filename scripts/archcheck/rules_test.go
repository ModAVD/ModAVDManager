package archcheck

import (
	"maps"
	"slices"
	"strings"
)

const (
	emu      = internal + "emu"
	contract = emu + "/contract"
)

func frontend(path string) bool {
	return under(path, internal+"cli") || under(path, internal+"ui") || under(path, internal+"mcp")
}

func forbiddenImport(src, dst string) bool {
	switch {
	case under(src, internal+"root"):
		return under(dst, internal+"engine")
	case under(src, internal+"engine"):
		return under(dst, emu)
	case under(src, contract):
		return under(dst, emu) && !under(dst, contract) || frontend(dst) ||
			under(dst, internal+"adb") || under(dst, internal+"components") || under(dst, internal+"update")
	case strings.HasPrefix(src, emu+"/"):
		return dst == emu
	case frontend(src):
		return under(dst, emu) && !under(dst, contract) ||
			under(dst, internal+"posix/generation") || under(dst, internal+"windowrec")
	}
	return false
}

// A mixed package (e.g. host) exports data as well as operations. Follow any
// route from a frontend which does not enter emu so a helper package cannot
// hide an operation. The typed check distinguishes calls from data.
func (g graph) bypasses() map[string]string {
	routes := map[string]string{}
	for _, src := range slices.Sorted(maps.Keys(g)) {
		if !frontend(src) || !g[src].local() {
			continue
		}
		routes[src] = src
		g.walk(src, func(_, to string, chain []string) bool {
			if to == emu || !g[to].local() {
				return false
			}
			if _, seen := routes[to]; !seen {
				routes[to] = strings.Join(chain, " -> ")
			}
			return true
		})
	}
	return routes
}

func checkImports(g graph, imports map[edge][]finding) []finding {
	var out []finding
	seen := map[edge]bool{}
	for _, src := range slices.Sorted(maps.Keys(g)) {
		pkg := g[src]
		if !pkg.local() {
			continue
		}
		entry := pkg.Name == "main"
		if !entry && !frontend(src) && !under(src, internal+"root") && !under(src, internal+"engine") && !strings.HasPrefix(src, emu+"/") {
			continue
		}
		g.walk(src, func(from, to string, chain []string) bool {
			if frontend(src) && to == emu {
				return false // Calls through the application facade are expected.
			}
			if !(entry && forbiddenRPC(to)) && !forbiddenImport(src, to) {
				return true
			}
			e := edge{from, to}
			if seen[e] {
				return false
			}
			seen[e] = true
			// External dependencies have no local AST. Report the import
			// that crossed the module boundary, retaining the full path.
			for i := len(chain) - 2; i >= 0; i-- {
				if g[chain[i]].local() {
					e = edge{chain[i], chain[i+1]}
					break
				}
			}
			sites := imports[e]
			if len(sites) == 0 {
				sites = []finding{{site: site{e.from, "import", e.to}}}
			}
			for _, hit := range sites {
				hit.rule = strings.Join(chain, " -> ")
				out = append(out, hit)
			}
			return false
		})
	}
	return out
}
