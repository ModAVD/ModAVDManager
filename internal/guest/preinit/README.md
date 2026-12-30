`build.ps1` puts `modavd-preinit` here (gitignored): `cmd/modavd-preinit` built for linux/amd64. `internal/guest`
embeds this directory, and `internal/kernelsu` puts the program in front of `ksuinit` in the patched Android 17 ramdisk
(`internal/preinit` says why). The same program is the guest side of the shutdown channel that does not need adb
(`internal/guestctl`). A build without `build.ps1` has none: the ramdisk is then made without it, and a boot
takes about two seconds longer.
