//go:build !windows

package root

func (r *Root) refreshRetainedIDs(string, retainedProof) {}

func (r *Root) ResetRetainedRefreshFailure() {}
