// SPDX-License-Identifier: AGPL-3.0-or-later
package org.modavd.net;

import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

// Run once as root on a Next Play image. Like Android Settings' NetworkPolicyEditor,
// use the policy service so that Android withdraws an existing warning and persists
// the change. The framework classes below are not part of the public SDK.
public final class DataAlerts {
    public static void main(String[] args) {
        try {
            run();
        } catch (Exception e) {
            // Binder errors can include subscription details. Never print the policies.
            System.out.println("netpolicy: " + e.getClass().getSimpleName());
            System.exit(1);
        }
    }

    private static void run() throws Exception {
        Object binder = Class.forName("android.os.ServiceManager")
                .getMethod("getService", String.class).invoke(null, "netpolicy");
        Object manager = Class.forName("android.net.INetworkPolicyManager$Stub")
                .getMethod("asInterface", Class.forName("android.os.IBinder")).invoke(null, binder);
        apply(manager, Class.forName("android.net.INetworkPolicyManager"));
        System.out.println("part data: ok");
        System.out.println("result: ok");
    }

    static void apply(Object manager, Class<?> service) throws Exception {
        Method get = service.getMethod("getNetworkPolicies", String.class);
        Object[] policies = (Object[]) get.invoke(manager, (Object) null);
        Class<?> policy = policies.getClass().getComponentType();
        Field network = policy.getField("template");
        Class<?> template = network.getType();
        Method matchRule = template.getMethod("getMatchRule");
        int carrier = template.getField("MATCH_CARRIER").getInt(null);
        int mobile = template.getField("MATCH_MOBILE").getInt(null);
        Field inferred = policy.getField("inferred");
        Field warning = policy.getField("warningBytes");
        Field limit = policy.getField("limitBytes");

        boolean found = false;
        List<Object> defaults = new ArrayList<>();
        for (Object p : policies) {
            int rule = (int) matchRule.invoke(network.get(p));
            if (rule != carrier && rule != mobile) continue;
            found = true;
            if (inferred.getBoolean(p)) defaults.add(p);
        }
        if (!found) throw new IllegalStateException("no mobile policy yet");
        if (defaults.isEmpty()) return;

        // The setter replaces the entire array. Do not write back a stale snapshot
        // or reconstruct other policies from a subset of their fields.
        if (!Arrays.equals(policies, (Object[]) get.invoke(manager, (Object) null))) {
            throw new IllegalStateException("network policies changed");
        }
        for (Object p : defaults) {
            warning.setLong(p, -1);
            limit.setLong(p, -1);
            // Even a currently disabled default can be reset by a carrier refresh.
            inferred.setBoolean(p, false);
        }
        service.getMethod("setNetworkPolicies", policies.getClass()).invoke(manager, (Object) policies);
        if (!Arrays.equals(policies, (Object[]) get.invoke(manager, (Object) null))) {
            throw new IllegalStateException("network policy read-back failed");
        }
    }
}
