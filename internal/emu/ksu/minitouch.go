package ksu

import (
	"modavd/internal/emu/contract"
	"modavd/internal/guestpatch"
)

const (
	// NextSEPolicyFile is the KernelSU module policy file loaded by ksud before post-fs-data.
	NextSEPolicyFile = "sepolicy.rule"

	// NextTouchDeviceType is the dedicated SELinux type assigned only to the primary
	// touchscreen character device so adb shell (minitouch) can write to display 0
	// without opening keyboards, power buttons, or inactive virtual display touch devices.
	NextTouchDeviceType = "modavd_touch_device"

	// NextPrimaryTouchName is the virtio-input device name associated with display 0
	// on Next images (virtio_input_multi_touch_2..11 belong to inactive virtual displays).
	NextPrimaryTouchName = "virtio_input_multi_touch_1"
)

// NextSEPolicyRule mirrors Android 17's direct input_device:chr_file rules onto
// modavd_touch_device (inheriting only dev_type) and adds only write for shell.
// Unprivileged apps remain blocked by both DAC (0660 root:input) and SELinux,
// and SELinux stays enforcing.
const NextSEPolicyRule = `type ` + NextTouchDeviceType + ` dev_type
allow system_server ` + NextTouchDeviceType + ` chr_file { append getattr ioctl lock map open read watch watch_reads write }
allow inputflinger ` + NextTouchDeviceType + ` chr_file { append getattr ioctl lock map open read watch watch_reads write }
allow init ` + NextTouchDeviceType + ` chr_file { append getattr ioctl lock map open read setattr watch watch_reads write }
allow vendor_init ` + NextTouchDeviceType + ` chr_file setattr
allow vendor_shell ` + NextTouchDeviceType + ` chr_file { append getattr ioctl lock map open read watch watch_reads write }
allow hal_sensors_default ` + NextTouchDeviceType + ` chr_file { getattr ioctl lock map open read watch watch_reads }
allow charger_type ` + NextTouchDeviceType + ` chr_file { getattr ioctl lock map open read watch watch_reads }
allow slideshow ` + NextTouchDeviceType + ` chr_file { getattr ioctl lock map open read watch watch_reads }
allow shell ` + NextTouchDeviceType + ` chr_file { getattr ioctl lock map open read watch watch_reads write }
`

// NextSEPolicySHA256 is the pinned SHA-256 digest of NextSEPolicyRule for module verification.
var NextSEPolicySHA256 = guestpatch.SHA256Hex([]byte(NextSEPolicyRule))

// NextPrimaryTouch relabels only the unique primary touchscreen node in post-fs-data
// (before InputReader starts) when the host explicitly passed NextMinitouchBootArg.
// Leaving secondary multi-display touch nodes (virtio_input_multi_touch_2..11) on
// input_device both keeps the relaxation minimal and ensures unmodified minitouch
// auto-selects display 0's touchscreen instead of an inactive virtual display.
const NextPrimaryTouch = `
label_primary_touch() {
  [ -d /dev/input ] && [ ! -L /dev/input ] || return 0
  found=""
  for d in /sys/class/input/event[0-9]*; do
    case "${d##*/}" in
      event*[!0-9]*) continue ;;
    esac
    [ -r "$d/device/name" ] || continue
    IFS= read -r name < "$d/device/name" || continue
    [ "$name" = "` + NextPrimaryTouchName + `" ] || continue
    if [ -n "$found" ]; then
      echo "<4>modavd: multiple primary touch devices, skipping relabel" > /dev/kmsg
      return 0
    fi
    found="/dev/input/${d##*/}"
  done
  if [ -z "$found" ]; then
    echo "<4>modavd: primary touch device not found, skipping relabel" > /dev/kmsg
    return 0
  fi
  if [ ! -c "$found" ] || [ -L "$found" ]; then
    echo "<4>modavd: primary touch $found invalid device node, skipping" > /dev/kmsg
    return 0
  fi
  label=$(/system/bin/ls -Zd "$found" | awk '{print $1}')
  if [ "$label" != "u:object_r:input_device:s0" ] && [ "$label" != "u:object_r:` + NextTouchDeviceType + `:s0" ]; then
    echo "<4>modavd: primary touch $found unexpected label $label, skipping" > /dev/kmsg
    return 0
  fi
  if chcon u:object_r:` + NextTouchDeviceType + `:s0 "$found" &&
      [ "$(/system/bin/ls -Zd "$found" | awk '{print $1}')" = "u:object_r:` + NextTouchDeviceType + `:s0" ]; then
    echo "<6>modavd: primary touch $found labeled for shell write" > /dev/kmsg
  else
    echo "<4>modavd: primary touch $found relabel failed" > /dev/kmsg
  fi
}
case " $(cat /proc/cmdline 2>/dev/null) " in
  *" ` + contract.NextMinitouchBootArg + ` "*)
    label_primary_touch || echo "<4>modavd: primary touch setup failed" > /dev/kmsg
    ;;
esac
`
