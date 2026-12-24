// SPDX-License-Identifier: AGPL-3.0-or-later
package org.modavd.net;

// Stand-ins for the framework types used through reflection. Only DataAlerts
// itself is compiled into the DEX.
public final class DataAlertsTest {
    public static final class Template {
        public static final int MATCH_MOBILE = 1, MATCH_CARRIER = 10;
        private final int rule;
        Template(int rule) { this.rule = rule; }
        public int getMatchRule() { return rule; }
    }

    public static final class Policy {
        public final Template template;
        public boolean inferred;
        public long warningBytes = 200, limitBytes = 300;
        Policy(int rule, boolean inferred) {
            this.template = new Template(rule);
            this.inferred = inferred;
        }
    }

    private Policy[] policies;
    private int reads, writes, changeAt;

    public Policy[] getNetworkPolicies(String ignored) {
        if (++reads == changeAt) return new Policy[]{new Policy(10, false)};
        return policies;
    }

    public void setNetworkPolicies(Policy[] value) {
        writes++;
        policies = value;
    }

    private void checkFailure(int changeAt, int expectedWrites, Policy... value) throws Exception {
        policies = value;
        reads = writes = 0;
        this.changeAt = changeAt;
        try {
            DataAlerts.apply(this, DataAlertsTest.class);
            throw new AssertionError("unexpected success");
        } catch (IllegalStateException expected) {
            assert writes == expectedWrites;
        }
    }

    public static void main(String[] args) throws Exception {
        DataAlertsTest service = new DataAlertsTest();
        Policy carrier = new Policy(10, true), mobile = new Policy(1, true);
        Policy wifi = new Policy(4, true), custom = new Policy(10, false);
        Policy disabled = new Policy(10, true);
        disabled.warningBytes = disabled.limitBytes = -1;
        service.policies = new Policy[]{carrier, mobile, wifi, custom, disabled};
        DataAlerts.apply(service, DataAlertsTest.class);
        assert service.writes == 1 && service.policies.length == 5;
        assert !disabled.inferred && disabled.warningBytes == -1 && disabled.limitBytes == -1;
        assert !carrier.inferred && carrier.warningBytes == -1 && carrier.limitBytes == -1;
        assert !mobile.inferred && mobile.warningBytes == -1 && mobile.limitBytes == -1;
        assert wifi.inferred && wifi.warningBytes == 200 && wifi.limitBytes == 300;
        assert !custom.inferred && custom.warningBytes == 200 && custom.limitBytes == 300;
        DataAlerts.apply(service, DataAlertsTest.class);
        assert service.writes == 1;

        service.checkFailure(0, 0);
        service.checkFailure(0, 0, wifi);
        service.checkFailure(2, 0, new Policy(10, true));
        service.checkFailure(3, 1, new Policy(10, true));
    }
}
