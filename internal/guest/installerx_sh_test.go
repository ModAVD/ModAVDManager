package guest

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"modavd/internal/testutil"
)

type ixGuest struct {
	t        *testing.T
	sh, root string
	dir      string
	env      []string
}

func newIXGuest(t *testing.T) *ixGuest {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, tool := range []string{"sha256sum", "cut"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	base := testutil.TempDir(t)
	if strings.ContainsAny(base, " \t") {
		t.Skip("the temporary directory has a space in its path")
	}
	g := &ixGuest{
		t:    t,
		sh:   sh,
		root: filepath.ToSlash(filepath.Join(base, "root")),
		dir:  filepath.ToSlash(filepath.Join(base, "push")),
	}
	bin := filepath.Join(base, "bin")
	for _, d := range []string{
		g.dir, bin,
		g.root + "/system/priv-app/GooglePackageInstaller",
		g.root + "/system/etc/permissions",
	} {
		if err := os.MkdirAll(filepath.FromSlash(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	g.write(g.root+"/system/priv-app/GooglePackageInstaller/GooglePackageInstaller.apk", "stock")
	g.write(g.root+"/system/priv-app/GooglePackageInstaller/oat/x86_64/GooglePackageInstaller.odex", "stock-odex")
	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("pm", `echo "$*" >> "$MODAVD_IX_ROOT/pm.log"
case "$1" in
disable)
      if [ -f "$MODAVD_IX_ROOT/pm.disable.fail" ]; then
        echo "Error: java.lang.IllegalArgumentException: Unknown component: $4"; exit 255
      fi
      echo "Component {$4} new state: disabled" ;;
path) if [ -f "$MODAVD_IX_ROOT/pm.path" ]; then
        cat "$MODAVD_IX_ROOT/pm.path"
      elif [ -f "$MODAVD_IX_ROOT/system/priv-app/InstallerXRevived/InstallerXRevived.apk" ]; then
        echo package:/system/priv-app/InstallerXRevived/InstallerXRevived.apk
      fi ;;
esac`)
	stub("cmd", `echo "$*" >> "$MODAVD_IX_ROOT/cmd.log"
if [ "$1" = overlay ] && [ "$2" = lookup ]; then
  if [ -f "$MODAVD_IX_ROOT/overlay.val" ]; then
    cat "$MODAVD_IX_ROOT/overlay.val"
  else
    echo com.android.packageinstaller
  fi
elif [ "$1" = overlay ] && [ "$2" = enable ]; then
  echo com.rosan.installer.x.revived > "$MODAVD_IX_ROOT/overlay.val"
fi`)
	stub("chcon", `shift
f=$(cat "$MODAVD_IX_ROOT/chcon.fail" 2>/dev/null)
if [ -n "$f" ]; then case "$1" in *"$f"*) exit 1 ;; esac; fi
exit 0`)
	stub("cp", `real_cp=/bin/cp
[ -x "$real_cp" ] || real_cp=/usr/bin/cp
if [ -f "$MODAVD_IX_ROOT/cp.fail" ]; then
  while IFS= read -r pat || [ -n "$pat" ]; do
    [ -n "$pat" ] || continue
    for a in "$@"; do
      case "$a" in *"$pat"*) exit 1 ;; esac
    done
  done < "$MODAVD_IX_ROOT/cp.fail"
fi
exec "$real_cp" "$@"`)
	stub("rm", `real_rm=/bin/rm
[ -x "$real_rm" ] || real_rm=/usr/bin/rm
fp=$(cat "$MODAVD_IX_ROOT/rm.partial" 2>/dev/null)
if [ -n "$fp" ]; then
  for a in "$@"; do
    case "$a" in *"$fp"*)
      # Simulate partial deletion: remove the stock APK and oat/ inside the directory, leave the directory behind, then fail.
      if [ -d "$a" ]; then
        "$real_rm" -rf "$a"/*.apk "$a"/oat "$a"/a_dir 2>/dev/null
      fi
      exit 1
    ;; esac
  done
fi
if [ -f "$MODAVD_IX_ROOT/rm.fail" ]; then
  while IFS= read -r pat || [ -n "$pat" ]; do
    [ -n "$pat" ] || continue
    for a in "$@"; do
      case "$a" in *"$pat"*) exit 1 ;; esac
    done
  done < "$MODAVD_IX_ROOT/rm.fail"
fi
exec "$real_rm" "$@"`)
	for _, name := range []string{"remount", "chown", "sync"} {
		stub(name, "exit 0")
	}
	g.env = append(os.Environ(), "MODAVD_IX_ROOT="+g.root, "MODAVD_PS_STUBS="+filepath.ToSlash(bin))
	return g
}

func (g *ixGuest) write(path, content string) string {
	g.t.Helper()
	p := filepath.FromSlash(path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		g.t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func (g *ixGuest) stage(apk, xml string) (string, string) {
	apkSum := g.write(g.dir+"/InstallerXRevived.apk", apk)
	xmlSum := g.write(g.dir+"/privapp-permissions.xml", xml)
	g.write(g.dir+"/want.txt", apkSum+" "+xmlSum+"\n")
	return apkSum, xmlSum
}

func (g *ixGuest) run(action string) (string, int) {
	g.t.Helper()
	scriptPath, err := LocalFile(filepath.FromSlash(g.dir+"/script"), InstallerX)
	if err != nil {
		g.t.Fatal(err)
	}
	cmd := exec.Command(g.sh, "-c", stubbedSh, "sh", filepath.ToSlash(scriptPath), action, g.dir)
	cmd.Env = g.env
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			g.t.Fatal(err)
		}
	}
	return string(out), code
}

func TestInstallerXScriptInstallAndIdempotent(t *testing.T) {
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")

	out, code := g.run("status")
	if code != 0 || !strings.Contains(out, "RESULT absent") {
		t.Fatalf("status before install: code=%d out=%q", code, out)
	}

	out, code = g.run("install")
	if code != 0 || !strings.Contains(out, "RESULT installed") {
		t.Fatalf("install: code=%d out=%q", code, out)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/priv-app/GooglePackageInstaller")); !os.IsNotExist(err) {
		t.Fatalf("stock GooglePackageInstaller should be removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/priv-app/InstallerXRevived/InstallerXRevived.apk")); err != nil {
		t.Fatalf("installed apk missing: %v", err)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/etc/permissions/privapp-permissions-com.rosan.installer.x.revived.xml")); err != nil {
		t.Fatalf("installed xml missing: %v", err)
	}

	out, code = g.run("status")
	if code != 0 || !strings.Contains(out, "RESULT installed") {
		t.Fatalf("status after install: code=%d out=%q", code, out)
	}
	out, code = g.run("install")
	if code != 0 || !strings.Contains(out, "RESULT unchanged") {
		t.Fatalf("second install should be unchanged: code=%d out=%q", code, out)
	}

	// Update APK: status becomes outdated, install replaces cleanly.
	g.stage("apk-v2", "<permissions/>")
	out, code = g.run("status")
	if code != 0 || !strings.Contains(out, "RESULT outdated") {
		t.Fatalf("status after update: code=%d out=%q", code, out)
	}
	out, code = g.run("install")
	if code != 0 || !strings.Contains(out, "RESULT installed") {
		t.Fatalf("upgrade install: code=%d out=%q", code, out)
	}
	got, err := os.ReadFile(filepath.FromSlash(g.root + "/system/priv-app/InstallerXRevived/InstallerXRevived.apk"))
	if err != nil || string(got) != "apk-v2" {
		t.Fatalf("upgraded apk content=%q err=%v", string(got), err)
	}

	// Postboot applies Settings Disable-button overlay, hides the launcher icon (ModAVD/ModAVD#331: the launcher alias
	// only, never the package) and grants notification permission once.
	out, code = g.run("postboot")
	if code != 0 || !strings.Contains(out, "RESULT ok") {
		t.Fatalf("postboot: code=%d out=%q", code, out)
	}
	pmLog, err := os.ReadFile(filepath.FromSlash(g.root + "/pm.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(pmLog), "grant com.rosan.installer.x.revived android.permission.POST_NOTIFICATIONS") != 1 {
		t.Fatalf("pm.log should have 1 notification grant: %s", pmLog)
	}
	if strings.Count(string(pmLog), ixHideLauncher) != 1 || !strings.Contains(out, "LAUNCHER hidden") {
		t.Fatalf("postboot should disable the launcher alias once: %s / %q", pmLog, out)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(pmLog)), "\n") {
		// the package itself (disable-user / disable <pkg>) and every other component stay enabled
		if strings.HasPrefix(line, "disable") && line != ixHideLauncher {
			t.Fatalf("postboot disabled something else: %q", line)
		}
	}
	cmdLog, err := os.ReadFile(filepath.FromSlash(g.root + "/cmd.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cmdLog), "overlay fabricate --target com.android.settings --name ModAVDInstallerX com.android.settings:string/config_package_installer_package_name string com.rosan.installer.x.revived") ||
		!strings.Contains(string(cmdLog), "overlay enable com.android.shell:ModAVDInstallerX") {
		t.Fatalf("cmd.log missing Settings overlay protection: %s", cmdLog)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/data/local/tmp/modavd-installerx.notified")); err != nil {
		t.Fatalf("postboot marker missing: %v", err)
	}

	// Simulate reboot clearing shell-fabricated overlay: second postboot re-applies overlay, skips pm grant.
	_ = os.Remove(filepath.FromSlash(g.root + "/overlay.val"))
	out, code = g.run("postboot")
	if code != 0 || !strings.Contains(out, "RESULT marked") {
		t.Fatalf("second postboot should be marked: code=%d out=%q", code, out)
	}
	pmLog, err = os.ReadFile(filepath.FromSlash(g.root + "/pm.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(pmLog), "grant com.rosan.installer.x.revived android.permission.POST_NOTIFICATIONS") != 1 {
		t.Fatalf("second postboot must not re-grant: %s", pmLog)
	}
	cmdLog, err = os.ReadFile(filepath.FromSlash(g.root + "/cmd.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(cmdLog), "overlay enable com.android.shell:ModAVDInstallerX") != 2 {
		t.Fatalf("second postboot should re-apply Settings overlay after reboot: %s", cmdLog)
	}
	// the launcher alias is set again on every boot: InstallerX's own switch can turn the icon back on
	if strings.Count(string(pmLog), ixHideLauncher) != 2 || !strings.Contains(out, "LAUNCHER hidden") {
		t.Fatalf("second postboot should hide the launcher icon again: %s / %q", pmLog, out)
	}
}

// ixHideLauncher is the pm command line that hides InstallerX's desktop icon (ModAVD/ModAVD#331).
const ixHideLauncher = "disable --user 0 com.rosan.installer.x.revived/com.rosan.installer.ui.activity.LauncherAlias"

// A failure to hide the icon is said and does not fail the boot's finishing step.
func TestInstallerXScriptPostBootLauncherFailureIsOnlyReported(t *testing.T) {
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	if out, code := g.run("install"); code != 0 || !strings.Contains(out, "RESULT installed") {
		t.Fatalf("install: code=%d out=%q", code, out)
	}
	g.write(g.root+"/pm.disable.fail", "1")
	out, code := g.run("postboot")
	if code != 0 || !strings.Contains(out, "RESULT ok") || !strings.Contains(out, "LAUNCHER failed Error: java.lang.IllegalArgumentException") {
		t.Fatalf("postboot with pm disable failing: code=%d out=%q", code, out)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/data/local/tmp/modavd-installerx.notified")); err != nil {
		t.Fatalf("the rest of postboot should still run: %v", err)
	}
}

func TestInstallerXScriptPostBootIgnoresUserInstalledCopy(t *testing.T) {
	g := newIXGuest(t)
	g.write(g.root+"/pm.path", "package:/data/app/~~abc/com.rosan.installer.x.revived/base.apk\n")

	out, code := g.run("postboot")
	if code != 0 || !strings.Contains(out, "RESULT absent") {
		t.Fatalf("user-installed copy must be ignored: code=%d out=%q", code, out)
	}
	pmLog, _ := os.ReadFile(filepath.FromSlash(g.root + "/pm.log"))
	if strings.Contains(string(pmLog), "grant ") {
		t.Fatalf("must not grant permission to user-installed /data/app copy: %s", pmLog)
	}
	cmdLog, _ := os.ReadFile(filepath.FromSlash(g.root + "/cmd.log"))
	if strings.Contains(string(cmdLog), "overlay fabricate") {
		t.Fatalf("must not fabricate overlay for user-installed /data/app copy: %s", cmdLog)
	}
	if strings.Contains(string(pmLog), "disable") || strings.Contains(out, "LAUNCHER") {
		t.Fatalf("must not touch the launcher icon of a user-installed /data/app copy: %s / %q", pmLog, out)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/data/local/tmp/modavd-installerx.notified")); !os.IsNotExist(err) {
		t.Fatalf("marker should not be created for user-installed copy, err=%v", err)
	}
}

func TestInstallerXScriptRollsBackWhenStockRemovalFails(t *testing.T) {
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	g.write(g.root+"/rm.fail", "GooglePackageInstaller")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT failed") {
		t.Fatalf("expected failure when removing stock installer fails: code=%d out=%q", code, out)
	}
	assertSingleSystemInstaller(t, g.root, "GooglePackageInstaller/GooglePackageInstaller.apk", "stock")
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/priv-app/InstallerXRevived")); !os.IsNotExist(err) {
		t.Fatalf("InstallerXRevived must be rolled back when stock removal fails, err=%v", err)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/etc/permissions/privapp-permissions-com.rosan.installer.x.revived.xml")); !os.IsNotExist(err) {
		t.Fatalf("privapp xml must be rolled back when stock removal fails, err=%v", err)
	}
}

func TestInstallerXScriptRestoresStockOnPartialStockDelete(t *testing.T) {
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	g.write(g.root+"/rm.partial", "GooglePackageInstaller")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT failed") {
		t.Fatalf("expected failure on partial stock delete: code=%d out=%q", code, out)
	}
	assertSingleSystemInstaller(t, g.root, "GooglePackageInstaller/GooglePackageInstaller.apk", "stock")
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/priv-app/InstallerXRevived")); !os.IsNotExist(err) {
		t.Fatalf("InstallerXRevived must be rolled back after stock is restored, err=%v", err)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/etc/permissions/privapp-permissions-com.rosan.installer.x.revived.xml")); !os.IsNotExist(err) {
		t.Fatalf("privapp xml must be rolled back after stock is restored, err=%v", err)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/data/local/tmp/modavd-installerx-backup")); !os.IsNotExist(err) {
		t.Fatalf("stock backup should be cleaned up, err=%v", err)
	}
	gotOdex, err := os.ReadFile(filepath.FromSlash(g.root + "/system/priv-app/GooglePackageInstaller/oat/x86_64/GooglePackageInstaller.odex"))
	if err != nil || string(gotOdex) != "stock-odex" {
		t.Fatalf("restored oat odex content=%q err=%v", string(gotOdex), err)
	}
}

func TestInstallerXScriptRollbackSkipsIntactStockWhenRestoreFails(t *testing.T) {
	// Stock was never deleted (rm failed immediately), and upper-layer writes during rollback fail (cp/chcon fail):
	// restore_dir must skip already-intact files, verify_stock_backup passes, InstallerX is removed -> 1 installer left.
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	g.write(g.root+"/rm.fail", "GooglePackageInstaller\n")
	g.write(g.root+"/cp.fail", ".restore\n")
	g.write(g.root+"/chcon.fail", "GooglePackageInstaller")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT failed") {
		t.Fatalf("expected RESULT failed: code=%d out=%q", code, out)
	}
	assertSingleSystemInstaller(t, g.root, "GooglePackageInstaller/GooglePackageInstaller.apk", "stock")
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/priv-app/InstallerXRevived")); !os.IsNotExist(err) {
		t.Fatalf("InstallerXRevived must be removed when stock is intact, err=%v", err)
	}
}

func TestInstallerXScriptRollbackKeepsOneWhenOatRestoreFails(t *testing.T) {
	// Partial delete removes both stock APK and oat/; restoring oat/ fails while APK succeeds -> InstallerX must still
	// be removed because stock APK is intact, leaving exactly 1 installer instead of 2.
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	g.write(g.root+"/rm.partial", "GooglePackageInstaller")
	g.write(g.root+"/cp.fail", "/oat/\n")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT failed") {
		t.Fatalf("expected RESULT failed when oat restore fails: code=%d out=%q", code, out)
	}
	assertSingleSystemInstaller(t, g.root, "GooglePackageInstaller/GooglePackageInstaller.apk", "stock")
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/priv-app/InstallerXRevived")); !os.IsNotExist(err) {
		t.Fatalf("InstallerXRevived must be removed once stock APK is verified, err=%v", err)
	}
}

func TestInstallerXScriptReportsUnsafeWhenBothInstallersRemain(t *testing.T) {
	// Both stock removal and rollback removal of InstallerX fail -> 2 installer APKs remain -> must emit RESULT unsafe.
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	g.write(g.root+"/rm.fail", "GooglePackageInstaller\nInstallerXRevived\n")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT unsafe") {
		t.Fatalf("expected RESULT unsafe when 2 installers remain: code=%d out=%q", code, out)
	}
}

func TestInstallerXScriptRestoreDirSubshellScoping(t *testing.T) {
	// Subdirectory a_dir sorts before sibling file z_after.apk: recursive restore_dir must run in a subshell so
	// parent src/dst variables are not clobbered and both files land in their original locations.
	g := newIXGuest(t)
	g.write(g.root+"/system/priv-app/GooglePackageInstaller/a_dir/sub.odex", "sub-data")
	g.write(g.root+"/system/priv-app/GooglePackageInstaller/z_after.apk", "extra-apk")
	g.stage("apk-v1", "<permissions/>")
	g.write(g.root+"/rm.partial", "GooglePackageInstaller")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT failed") && !strings.Contains(out, "RESULT unsafe") {
		t.Fatalf("expected failure: code=%d out=%q", code, out)
	}
	for rel, want := range map[string]string{
		"/system/priv-app/GooglePackageInstaller/GooglePackageInstaller.apk": "stock",
		"/system/priv-app/GooglePackageInstaller/a_dir/sub.odex":             "sub-data",
		"/system/priv-app/GooglePackageInstaller/z_after.apk":                "extra-apk",
	} {
		got, err := os.ReadFile(filepath.FromSlash(g.root + rel))
		if err != nil || string(got) != want {
			t.Fatalf("restored %s = %q err=%v, want %q", rel, string(got), err, want)
		}
	}
}

func assertSingleSystemInstaller(t *testing.T, rootSlash, wantRel, wantContent string) {
	t.Helper()
	privApp := filepath.FromSlash(rootSlash + "/system/priv-app")
	var apks []string
	err := filepath.WalkDir(privApp, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".apk") {
			rel, rerr := filepath.Rel(privApp, path)
			if rerr != nil {
				return rerr
			}
			apks = append(apks, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk priv-app: %v", err)
	}
	if len(apks) != 1 || apks[0] != wantRel {
		t.Fatalf("expected exactly one usable system installer APK [%s], got %v", wantRel, apks)
	}
	got, err := os.ReadFile(filepath.Join(privApp, filepath.FromSlash(wantRel)))
	if err != nil || string(got) != wantContent {
		t.Fatalf("restored installer %s content=%q err=%v, want %q", wantRel, string(got), err, wantContent)
	}
}

func TestInstallerXScriptKeepsStockOnFailure(t *testing.T) {
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	g.write(g.root+"/chcon.fail", "privapp-permissions")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT failed") {
		t.Fatalf("expected failure when chcon fails: code=%d out=%q", code, out)
	}
	if _, err := os.Stat(filepath.FromSlash(g.root + "/system/priv-app/GooglePackageInstaller/GooglePackageInstaller.apk")); err != nil {
		t.Fatalf("stock installer must remain intact on failure: %v", err)
	}
}

func TestInstallerXScriptRejectsBadStagedFile(t *testing.T) {
	g := newIXGuest(t)
	g.stage("apk-v1", "<permissions/>")
	g.write(g.dir+"/InstallerXRevived.apk", "tampered")

	out, code := g.run("install")
	if code == 0 || !strings.Contains(out, "RESULT bad-file") {
		t.Fatalf("expected bad-file: code=%d out=%q", code, out)
	}
}
