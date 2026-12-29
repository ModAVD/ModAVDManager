package ksu

import (
	"modavd/internal/avd"
	"modavd/internal/kernelsu"
)

// The module that selects the emulator's OpenGL ES translator. It is one of its own, like the CPU and GPU names, and
// acts only on a boot with the argument: a boot without it runs the image's own driver, with the module installed.
const openGLSuffix = "_gles"
const openGLVersion = "1"
const openGLScript = `#!/system/bin/sh
case " $(cat /proc/cmdline) " in
  *" ` + avd.OpenGLBootArg + ` "*) /data/adb/ksu/bin/resetprop -n ro.hardware.egl emulation ;;
esac
`

func openGLZip() ([]byte, error) {
	const props = "id=" + NextModuleID + openGLSuffix + "\nname=ModAVD GLES driver\nversion=" + openGLVersion + "\nversionCode=" + openGLVersion + "\nauthor=ModAVD\ndescription=Optional Android emulator OpenGL ES translator\n"
	return zipNextFiles([]ModuleFile{{"module.prop", []byte(props)}, {"post-fs-data.sh", []byte(openGLScript)}})
}

func EnsureOpenGL(g GuestIO, p kernelsu.Profile, dir string, trace Trace) (bool, error) {
	return ensureStockModule(g, p, dir, trace, stockModuleSpec{suffix: openGLSuffix, version: openGLVersion, archive: openGLZip})
}
