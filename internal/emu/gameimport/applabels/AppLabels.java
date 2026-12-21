// SPDX-License-Identifier: AGPL-3.0-or-later
package org.modavd.importer;

import android.content.Context;
import android.content.Intent;
import android.content.pm.ActivityInfo;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageItemInfo;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.content.res.Configuration;
import android.content.res.Resources;
import android.os.Looper;
import android.util.Base64;

import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;

// Invoked as the adb shell user, not as an installed app. Only read metadata for
// user 0, the user the import dialog enumerates. No game or activity is started.
public final class AppLabels {
    public static void main(String[] args) throws Exception {
        Looper.prepareMainLooper();
        Class<?> thread = Class.forName("android.app.ActivityThread");
        Object current = thread.getMethod("systemMain").invoke(null);
        Context system = (Context) thread.getMethod("getSystemContext").invoke(current);
        Context shell = system.createPackageContext("com.android.shell", 0);
        Object am = Class.forName("android.app.ActivityManager").getMethod("getService").invoke(null);
        Configuration config = (Configuration) Class.forName("android.app.IActivityManager")
            .getMethod("getConfiguration").invoke(am);
        read(shell, config);
    }

    static void read(Context shell, Configuration config) {
        PackageManager pm = shell.getPackageManager();
        Intent launcher = new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER);
        Map<String,ActivityInfo> entries = new HashMap<>();
        for (ResolveInfo entry : pm.queryIntentActivities(launcher, 0)) {
            ActivityInfo activity = entry.activityInfo;
            if (activity == null || activity.applicationInfo == null ||
                (activity.applicationInfo.flags & ApplicationInfo.FLAG_SYSTEM) != 0) continue;
            ActivityInfo before = entries.get(activity.packageName);
            // More than one launcher shortcut is possible; prefer the primary
            // one, then a stable component name if the system offers a chooser.
            if (before == null) { entries.put(activity.packageName, activity); continue; }
            ResolveInfo best = pm.resolveActivity(new Intent(launcher).setPackage(activity.packageName), 0);
            if (best != null && best.activityInfo != null && activity.packageName.equals(best.activityInfo.packageName)) {
                entries.put(activity.packageName,best.activityInfo);
            } else if (activity.name.compareTo(before.name) < 0) {
                entries.put(activity.packageName,activity);
            }
        }
        for (ApplicationInfo app : pm.getInstalledApplications(0)) {
            if ((app.flags & ApplicationInfo.FLAG_SYSTEM) != 0) continue;
            try {
                // Load split resources on the source, in its current global
                // configuration (a standalone app_process may start in English).
                Resources res = shell.createPackageContext(app.packageName,0)
                        .createConfigurationContext(config).getResources();
                String label = label(entries.get(app.packageName),res);
                if (label == null) label = label(app,res);
                if (label == null || label.equals(app.packageName)) continue;
                String encoded = Base64.encodeToString(label.getBytes(StandardCharsets.UTF_8),Base64.NO_WRAP);
                System.out.println(app.packageName + "\t" + encoded);
            } catch (PackageManager.NameNotFoundException | RuntimeException ignored) {
                // A disappearing package or broken resource must not hide other apps.
            }
        }
    }

    private static String label(PackageItemInfo info, Resources res) {
        if (info == null) return null;
        CharSequence value = info.nonLocalizedLabel;
        if ((value == null || value.toString().trim().isEmpty()) && info.labelRes != 0) {
            try { value = res.getText(info.labelRes); }
            catch (Resources.NotFoundException ignored) { return null; }
        }
        if (value == null) return null;
        String text = value.toString().trim();
        return text.isEmpty() ? null : text;
    }
}
