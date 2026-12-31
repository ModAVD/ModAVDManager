// SPDX-License-Identifier: AGPL-3.0-or-later
//go:build !windows

package gamesource

// locate rejects vendor emulators outside Windows. Only fixtures get here.
func lockPlayer(Source) (func(), error) { return nil, nil }
