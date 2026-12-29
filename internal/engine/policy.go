package engine

import (
	"strings"

	"modavd/internal/root"
)

// Policy is a snapshot for a selection request. Support comes from the same
// registry as Runtime. A retired creation path can still run old instances.
type Policy struct {
	classic, next option
	preview       bool
	retireClassic bool
}

type option struct {
	spec      Spec
	supported bool
}

// PolicyFor takes host facts explicitly. It does not probe a root, read the
// environment or infer support from the contents of an installed package.
func PolicyFor(platform root.Platform, preview bool) Policy {
	var p Policy
	p.classic.spec, p.classic.supported = ForPlatform(platform, Classic)
	p.next.spec, p.next.supported = ForPlatform(platform, Next)
	p.retireClassic = platform.Windows()
	p.preview = preview
	return p
}

// Default is for omitted creation requests only. Preview is an explicit
// opt-in per request. Missing components must be repaired for the chosen
// engine, never used to silently select a different one.
func (p Policy) Default() Kind {
	if p.next.supported && !p.next.spec.Features.PreviewOnly {
		return Next
	}
	return Classic
}

// Refusal keeps user-facing messages and error codes in the caller.
type Refusal uint8

const (
	Allowed Refusal = iota
	UnknownEngine
	CreationRetired
	PreviewDisabled
	UnsupportedHost
)

// Select applies the creation policy. A component fetch can select an engine
// before its files are present. Creation checks readiness after selection.
func (p Policy) Select(request Kind) (Spec, Refusal) {
	if strings.TrimSpace(string(request)) == "" {
		request = p.Default()
	}
	kind, known := Parse(string(request))
	if !known {
		return Spec{}, UnknownEngine
	}
	if kind == Classic && p.retireClassic {
		return Spec{}, CreationRetired
	}
	return p.check(kind)
}

// Check validates an explicit operation such as setup, without adopting a
// creation default or retiring a legacy instance. List, diagnostics and stop
// interpret stored metadata with Of and never depend on this gate.
func (p Policy) Check(request Kind) (Spec, Refusal) {
	kind, known := Parse(string(request))
	if !known {
		return Spec{}, UnknownEngine
	}
	return p.check(kind)
}

func (p Policy) check(kind Kind) (Spec, Refusal) {
	o := p.classic
	if kind == Next {
		o = p.next
	}
	if !offered(o.spec, p.preview) {
		return o.spec, PreviewDisabled
	}
	if !o.supported {
		return o.spec, UnsupportedHost
	}
	return o.spec, Allowed
}

func offered(spec Spec, preview bool) bool {
	return !spec.Features.PreviewOnly || preview
}
