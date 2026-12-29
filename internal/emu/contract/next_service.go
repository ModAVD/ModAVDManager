package contract

// NextServiceBootArg is the launch receipt ID argument, shared with the guest receipt checker.
const NextServiceBootArg = "modavd.services="

// NextMinitouchBootArg opts this Next Play boot into relabeling the primary
// touchscreen device so adb shell (minitouch) can write to it under enforcing SELinux.
const NextMinitouchBootArg = "modavd.minitouch=1"

// NextWiFiSlot is the PCI slot (hexadecimal, bus 0) of the NIC a Next Play boot turns into Wi-Fi. The guest finds the
// NIC by it. The slot has to be free, or the engine stops at the start and may hang: it and the guest's other devices
// use 00 to 19 and 1e. It also has to come after eth0 (0c), the NIC of the mobile data, which the kernel names first.
const NextWiFiSlot = "1d"

const NextDigitalisBootArg = "modavd.digitalis="

// NextInstallerBootArg names a module that may put InstallerX in the place of the system package installer.
const NextInstallerBootArg = "modavd.installer="

// A previously installed linker hook stays inert on profile-only boots.
const NextLinkerBootArg = "modavd.linker_alias=1"
