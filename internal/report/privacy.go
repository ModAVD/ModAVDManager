package report

import (
	"regexp"
	"strings"
)

// reportSecrets: words that mark a line or an argument as carrying an account or credential. privacy_darwin.go
// drops whole lines that match it; maskCommandLine hides the value after them.
var reportSecrets = regexp.MustCompile(`(?i)token|password|passwd|secret|credential|authorization|cookie|api.?key|adbkey|private.?key|cdk|account|username|email|login|access.?key|(?:^|\W)(?:key|user|uid|serial|device.?id)\s*[:=]|账号|账户|密码|口令|兑换码|密钥|用户名|手机号`)

var (
	// a password inside a URL: scheme://user:password@
	cmdURLPassword = regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://[^/\s:@]+):[^@\s/]+@`)
	// user:password@ without a scheme
	cmdUserPassword = regexp.MustCompile(`(^|[\s=])([^\s:@/]+):[^@\s/]+@`)
	// a value-taking flag that names a credential (-password, --token, ...); -grpc-use-token is not one
	cmdSecretFlag = regexp.MustCompile(`(?i)^-{1,2}(password|passwd|pwd|token|secret|credential|authorization|auth|cookie|api-?key|apikey|adbkey|private-?key|cdk|account|username|user|email|login|access-?key)$`)
)

// maskCommandLine hides the credential values of an emulator command line, following the report's privacy rule
// (reportSecrets): the password in a URL's user info, the value after a credential-named flag, and key=value pairs
// whose key names one. The rest of the line stays readable, and the spacing is kept as it was.
func maskCommandLine(cmd string) string {
	cmd = cmdURLPassword.ReplaceAllString(cmd, "$1:***@")
	cmd = cmdUserPassword.ReplaceAllString(cmd, "$1$2:***@")
	fields := strings.Split(cmd, " ")
	for i, f := range fields {
		if k, _, ok := strings.Cut(f, "="); ok && reportSecrets.MatchString(k) {
			fields[i] = k + "=***"
			continue
		}
		if i+1 < len(fields) && cmdSecretFlag.MatchString(f) {
			fields[i+1] = "***"
		}
	}
	return strings.Join(fields, " ")
}
