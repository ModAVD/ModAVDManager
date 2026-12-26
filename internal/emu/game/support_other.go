//go:build !(linux && amd64) && !(darwin && arm64 && cgo)

package game

func Supported(bool) bool { return false }
