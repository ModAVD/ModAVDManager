package ksu

import "modavd/internal/emu/contract"

// The API 37 Play image's virt_wifi.ko reports a fixed 1 Mbps link (txrate.legacy = 10, in units of 100 kbps, in
// virt_wifi_get_station and virt_wifi_dump_station). The number is only shown, it limits nothing. NextWiFi loads a
// copy with both constants set to 3250, 325 Mbps. The offsets belong to exactly this file.
const (
	nextVirtWiFiSHA     = "d835f7b33b8cc8bbc52a28814d9f55b8f427cd983c193658d2e4a4956b650476"
	nextVirtWiFiRateSHA = "8cf52e5bbb36d4ab9bac081cc6424ddeeef612ce804a740ee2e4413f03ec713b"
)

// NextWiFi makes wlan0 out of the NIC hostlaunch puts in contract.NextWiFiSlot (ModAVD/ModAVD#834), with the image's
// own virt_wifi module, before Android's Wi-Fi starts. That module wraps an Ethernet device as a connected-looking
// Wi-Fi one and emulates no 802.11 frames, so it is as fast as the NIC. A boot without that NIC changes nothing, and
// when any step fails the guest stays on eth0, which Android shows as mobile data.
const NextWiFi = `
set_wifi_rate() {
  ko=/vendor/lib/modules/virt_wifi.ko
  [ "$(sha256sum "$ko" | cut -d' ' -f1)" = "` + nextVirtWiFiSHA + `" ] || return 1
  tmp=$(mktemp "$MODDIR/.virt_wifi.XXXXXX") || return 1
  if cp "$ko" "$tmp" &&
      printf '\262\014' | dd of="$tmp" bs=1 seek=4383 conv=notrunc 2>/dev/null &&
      printf '\262\014' | dd of="$tmp" bs=1 seek=4625 conv=notrunc 2>/dev/null &&
      [ "$(sha256sum "$tmp" | cut -d' ' -f1)" = "` + nextVirtWiFiRateSHA + `" ] && rmmod virt_wifi; then
    insmod "$tmp" || { insmod "$ko"; false; }
  else
    false
  fi
  ok=$?
  # The loaded module does not need its file.
  rm -f "$tmp"
  return $ok
}
setup_wifi() {
  set -- /sys/bus/pci/devices/0000:00:` + contract.NextWiFiSlot + `.0/virtio*/net/*
  [ $# -eq 1 ] && [ -d "$1" ] || return 0
  nic=${1##*/}
  if [ -e /sys/class/net/wlan0 ]; then
    echo "<4>modavd: wlan0 already exists, Wi-Fi NIC $nic left alone" > /dev/kmsg
    return 0
  fi
  set_wifi_rate || echo "<4>modavd: virt_wifi link speed left as it is" > /dev/kmsg
  if ip link set "$nic" up && ip link add link "$nic" name wlan0 type virt_wifi; then
    echo "<6>modavd: wlan0 on $nic" > /dev/kmsg
  else
    echo "<3>modavd: virt_wifi setup failed, staying on mobile data" > /dev/kmsg
  fi
}
setup_wifi
`
