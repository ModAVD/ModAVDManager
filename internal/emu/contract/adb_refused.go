package contract

import "errors"

// ErrADBRefused is the cause of a start's error when Android is up but adb kept answering "unauthorized": its
// authorization expired, or it knows another key. The instance is still running, and HOME, sync and the shutdown
// command would all be refused as well, so a caller that booted it must leave it running instead of ending it: that
// would cut the power under a running Android (ModAVD/ModAVD#990).
var ErrADBRefused = errors.New("adb refused by Android")
