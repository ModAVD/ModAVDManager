package installerx

import (
	_ "embed"
	"fmt"
	"strings"

	"modavd/internal/emu/contract"
	"modavd/internal/emu/ksu"
	"modavd/internal/errs"
	"modavd/internal/guestpatch"
)

// The new engine's guest side: a KernelSU module of its own. The Google image
// is never changed, and the module does nothing on a boot that does not name it.

const (
	nextModuleID = ksu.NextModuleID + "_installer"
	nextLive     = "/data/adb/modules/" + nextModuleID
	nextPending  = "/data/adb/modules_update/" + nextModuleID

	nextStarting = ".installer-starting"
	nextResult   = ".installer-result"
	nextNotified = "/data/adb/modavd-state/installer-notified"
	nextAPK      = "InstallerXRevived.apk"
	nextXML      = "privapp-permissions-" + Package + ".xml"
)

//go:embed next_postfs.sh
var nextPostFS string

//go:embed next_completed.sh
var nextCompleted string

// NextModule is the verified package's InstallerX with this version's scripts.
type NextModule struct {
	nextInstalled
	files []ksu.ModuleFile
}

// nextScripts are the module's text files for the InstallerX with this SHA-256. They hold the hashes of the APK and the
// allowlist, so the ID made from them names the whole module.
func nextScripts(apkSHA string) (id, prop, post, completed string) {
	render := func(script, id string) string {
		return strings.NewReplacer("@ID@", id, "@BOOTARG@", contract.NextInstallerBootArg, "@PACKAGE@", Package,
			"@STARTING@", nextStarting, "@RESULT@", nextResult, "@NOTIFIED@", nextNotified,
			"@APK_SHA@", apkSHA, "@XML_SHA@", XMLSHA()).Replace(script)
	}
	prop = "id=" + nextModuleID + "\nname=ModAVD InstallerX\nversion=" + PinnedVersion +
		"\nversionCode=1\nauthor=ModAVD\ndescription=InstallerX-Revived as the system package installer\n"
	completed = render(nextCompleted, "")
	id = guestpatch.SHA256Hex([]byte(prop + render(nextPostFS, "") + completed))
	return id, prop, render(nextPostFS, id), completed
}

// packagedID is the ID of the module NextModule would build, without reading the package.
func (s Service) packagedID() string {
	id, _, _, _ := nextScripts(s.fallbackSHA256())
	return id
}

// NextModule builds the module from the package. errNoPayload: the package has no InstallerX.
func (s Service) NextModule() (*NextModule, error) {
	info, data, err := s.loadPayload()
	if err != nil {
		return nil, err
	}
	id, prop, post, completed := nextScripts(info.APKSHA)
	return &NextModule{nextInstalled{ID: id, APK: info.APKSHA, Version: PinnedVersion}, []ksu.ModuleFile{
		{Name: "module.prop", Data: []byte(prop)},
		{Name: "post-fs-data.sh", Data: []byte(post)},
		{Name: "boot-completed.sh", Data: []byte(completed)},
		{Name: nextAPK, Data: data},
		{Name: nextXML, Data: []byte(PermissionsXML)},
	}}, nil
}

// nextProbe is one round trip. The boot ID keeps the result of an earlier boot from being read as this one's.
const nextProbe = `su 0 sh -c '
test -x /data/adb/ksud || { echo missing; exit 0; }
echo installed
for dir in ` + nextLive + ` ` + nextPending + `; do
  test -d "$dir" || continue
  id=$(sed -n "s/^id=//p" "$dir/post-fs-data.sh" | head -n 1)
  echo "$dir=$id"
  test "$dir" = ` + nextLive + ` || continue
  test ! -e "$dir/disable" -a ! -e "$dir/remove" || echo disabled
  case " $(cat /proc/cmdline) " in *" ` + contract.NextInstallerBootArg + `$id "*) echo requested ;; esac
done
echo "boot=$(cat /proc/sys/kernel/random/boot_id)"
echo "result=$(cat ` + nextLive + `/` + nextResult + ` 2>/dev/null)"
test ! -e ` + nextLive + `/` + nextStarting + ` || echo starting
test ! -f ` + ApkTarget + ` || echo mounted
app=$(pm path ` + Package + ` 2>/dev/null | head -n 1)
echo "app=$app"
case "$app" in package:/data/*) dumpsys package ` + Package + ` | sed -n "s/^ *versionName=/version=/p" | head -n 1 ;; esac
echo end'`

// nextGuest is what one probe saw on the running guest.
type nextGuest struct {
	Root      bool   // KernelSU answers
	Live      string // ID of the module this boot could use
	Pending   string // ID of the one the next cold boot gets
	Disabled  bool   // the user turned the live module off or removed it
	Requested bool   // this boot named the live module
	Starting  bool   // the marker of an unfinished boot is there
	Mounted   bool   // Android runs with InstallerX in the system image's place
	UserApp   bool   // InstallerX is there as an ordinary app or was updated from one
	Version   string // of that app
	Result    string // the hook's words for this boot, "" when it left none
}

// version of the InstallerX that runs. packed: the one in the module.
func (g nextGuest) version(packed string) string {
	if g.UserApp {
		return nextWord(g.Version)
	}
	return packed
}

// probeNext: an error means an incomplete reply, never that something is missing.
func probeNext(g ksu.GuestIO) (nextGuest, error) {
	var s nextGuest
	res := g.Shell(nextProbe, 0)
	if res.Code == 127 || res.Code == 0 && strings.TrimSpace(res.Out) == "missing" {
		return s, nil // before the KernelSU bootstrap
	}
	var boot, result string
	ended := false
	for _, line := range contract.OutputLines(res.Out) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "installed":
			s.Root = true
		case nextLive:
			s.Live = value
		case nextPending:
			s.Pending = value
		case "disabled":
			s.Disabled = true
		case "requested":
			s.Requested = true
		case "starting":
			s.Starting = true
		case "mounted":
			s.Mounted = true
		case "boot":
			boot = value
		case "result":
			result = value
		case "app":
			s.UserApp = strings.HasPrefix(value, "package:/data/")
		case "version":
			s.Version = value
		case "end":
			ended = true
		}
	}
	if res.Code != 0 || !s.Root || !ended || boot == "" {
		return s, errs.New(errs.Internal, "无法确认应用安装器是否已启用").WithOutput(fmt.Sprintf("exit %d\n%s", res.Code, res.Out))
	}
	if id, words, ok := strings.Cut(result, " "); ok && id == boot {
		s.Result = words
	}
	return s, nil
}

// clearNextStarting drops the marker of an unfinished boot. Call it only when this boot has worked, or after the failure
// is on the host's disk: until then the marker is what keeps the next cold boot on the stock installer.
func clearNextStarting(g ksu.GuestIO) {
	g.Shell(`su 0 rm -rf `+nextLive+`/`+nextStarting, 0)
}

// enableNext undoes what the user did to the module in KernelSU's own app, for the next cold boot.
func enableNext(g ksu.GuestIO) bool {
	const done = "MODAVD_INSTALLER_ENABLED"
	res := g.Shell(`su 0 sh -c 'rm -f `+nextLive+`/disable `+nextLive+`/remove && echo `+done+`'`, 0)
	return res.Code == 0 && strings.HasSuffix(strings.TrimSpace(res.Out), done)
}

// removeNext takes the module out of a guest that runs the stock installer, with InstallerX's own update of itself.
// keepApp: the user had it as an ordinary app before.
func removeNext(g ksu.GuestIO, keepApp bool) bool {
	const done = "MODAVD_INSTALLER_REMOVED"
	app := `case "$(pm path ` + Package + ` 2>/dev/null)" in package:/data/*) pm uninstall ` + Package + ` >/dev/null || exit 1 ;; esac; `
	if keepApp {
		app = ""
	}
	res := g.Shell(`su 0 sh -c 'test ! -f `+ApkTarget+` || exit 1; `+app+`rm -rf `+nextLive+` `+nextPending+` `+nextNotified+` && echo `+done+`'`, 0)
	return res.Code == 0 && strings.HasSuffix(strings.TrimSpace(res.Out), done)
}
