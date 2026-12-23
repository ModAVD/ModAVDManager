// SPDX-License-Identifier: AGPL-3.0-or-later
package org.modavd.home;

// Ask Android to persist the pending user-0 changes. The caller still verifies
// the file timestamp and waits for the scheduled write on unsupported images.
public final class FlushRestrictions {
    public static void main(String[] args) throws Exception {
        Object pm = Class.forName("android.app.ActivityThread").getMethod("getPackageManager").invoke(null);
        Class.forName("android.content.pm.IPackageManager")
                .getMethod("flushPackageRestrictionsAsUser", int.class).invoke(pm, 0);
    }
}
