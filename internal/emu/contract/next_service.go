package contract

// NextServiceBootArg is the launch receipt ID argument, shared with the guest receipt checker.
const NextServiceBootArg = "modavd.services="

// NextMinitouchBootArg opts this Next Play boot into relabeling the primary
// touchscreen device so adb shell (minitouch) can write to it under enforcing SELinux.
const NextMinitouchBootArg = "modavd.minitouch=1"

const NextDigitalisBootArg = "modavd.digitalis="
