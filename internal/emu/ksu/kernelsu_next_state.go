package ksu

import _ "embed"

// NextGuestState repairs Android's own state files that a bad write has made
// unreadable. It runs in post-fs-data, before the first zygote, and leaves one
// sleeping watcher. boot-completed.sh (NextBootCompleted) confirms the copy.
//
//go:embed kernelsu_next_state.sh
var NextGuestState string
