// SPDX-License-Identifier: AGPL-3.0-or-later
package org.modavd.icons;

import android.content.Context;
import android.content.Intent;
import android.content.pm.ActivityInfo;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageItemInfo;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.content.res.Configuration;
import android.content.res.Resources;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.drawable.AdaptiveIconDrawable;
import android.graphics.drawable.Drawable;
import android.os.Looper;
import android.util.Base64;

import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;

// Invoked as the adb shell user, not as an installed app: the apps of user 0 that have a desktop entry, third-party
// and system ones, with their name and icon. Nothing is installed and no activity is started. One line per app:
//   modavd-app <tab> package <tab> 1 for a system app, else 0 <tab> base64(name) <tab> base64(PNG)
// name and PNG may be empty. The last line, modavd-apps-end, says the list is whole.
public final class AppIcons {
    static final int EDGE = 144;
    static final int MAX_PNG = 256 * 1024;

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
        System.out.println("modavd-apps-end");
        System.out.flush();
        System.exit(0);
    }

    static void read(Context shell, Configuration config) {
        PackageManager pm = shell.getPackageManager();
        Intent launcher = new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER);
        Map<String,ActivityInfo> entries = new HashMap<>();
        for (ResolveInfo entry : pm.queryIntentActivities(launcher, 0)) {
            ActivityInfo activity = entry.activityInfo;
            if (activity == null || activity.applicationInfo == null) continue;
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
        for (ActivityInfo activity : entries.values()) {
            ApplicationInfo app = activity.applicationInfo;
            String system = (app.flags & ApplicationInfo.FLAG_SYSTEM) != 0 ? "1" : "0";
            System.out.println("modavd-app\t" + activity.packageName + "\t" + system + "\t" +
                base64(name(shell, config, activity).getBytes(StandardCharsets.UTF_8)) + "\t" + base64(icon(pm, activity)));
        }
    }

    private static String name(Context shell, Configuration config, ActivityInfo activity) {
        try {
            // Load split resources on the source, in its current global
            // configuration (a standalone app_process may start in English).
            Resources res = shell.createPackageContext(activity.packageName,0)
                    .createConfigurationContext(config).getResources();
            String label = label(activity,res);
            if (label == null) label = label(activity.applicationInfo,res);
            return label == null ? "" : label;
        } catch (PackageManager.NameNotFoundException | RuntimeException ignored) {
            // A disappearing package or broken resource must not hide other apps.
            return "";
        }
    }

    private static String label(PackageItemInfo info, Resources res) {
        CharSequence value = info.nonLocalizedLabel;
        if ((value == null || value.toString().trim().isEmpty()) && info.labelRes != 0) {
            try { value = res.getText(info.labelRes); }
            catch (Resources.NotFoundException ignored) { return null; }
        }
        if (value == null) return null;
        String text = value.toString().trim();
        return text.isEmpty() ? null : text;
    }

    // icon is the app's icon as an EDGE x EDGE PNG, empty when it cannot be drawn or is too large.
    private static byte[] icon(PackageManager pm, ActivityInfo activity) {
        try {
            Drawable drawable = activity.loadIcon(pm);
            Bitmap bitmap = Bitmap.createBitmap(EDGE, EDGE, Bitmap.Config.ARGB_8888);
            Canvas canvas = new Canvas(bitmap);
            if (drawable instanceof AdaptiveIconDrawable) {
                // The visible middle of the 108dp layers, a full square: the page rounds the corners itself.
                AdaptiveIconDrawable adaptive = (AdaptiveIconDrawable) drawable;
                layer(canvas, adaptive.getBackground());
                layer(canvas, adaptive.getForeground());
            } else {
                drawable.setBounds(0, 0, EDGE, EDGE);
                drawable.draw(canvas);
            }
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            bitmap.compress(Bitmap.CompressFormat.PNG, 100, out);
            bitmap.recycle();
            return out.size() > MAX_PNG ? new byte[0] : out.toByteArray();
        } catch (Throwable ignored) {
            // This app keeps its name; the others are not affected.
            return new byte[0];
        }
    }

    private static void layer(Canvas canvas, Drawable layer) {
        if (layer == null) return;
        int over = EDGE / 4;
        layer.setBounds(-over, -over, EDGE + over, EDGE + over);
        layer.draw(canvas);
    }

    private static String base64(byte[] bytes) {
        return Base64.encodeToString(bytes, Base64.NO_WRAP);
    }
}
