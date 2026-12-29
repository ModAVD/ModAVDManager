//go:build !windows

package hostlaunch

import "modavd/internal/host"

type PresentPipePair struct{}

func NewPresentPipePair(string, string) *PresentPipePair { return nil }
func (*PresentPipePair) Engine(*host.StartOptions)       {}
func (*PresentPipePair) Window(*host.StartOptions)       {}
func (*PresentPipePair) CloseEngine()                    {}
func (*PresentPipePair) Close()                          {}
