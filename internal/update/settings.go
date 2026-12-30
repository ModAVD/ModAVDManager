package update

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"modavd/internal/errs"
	"modavd/internal/host"
	"modavd/internal/root"
)

// Sources of a ModAVD update.
const (
	SourceGitHub      = "github"
	SourceMirrorChyan = "mirrorchyan"
)

// Settings are the user's update source and credentials, shared by the manager and `modavd update`.
// The per-user file encrypts credentials with Windows DPAPI or a macOS Keychain wrapping key.
type Settings struct {
	Source       string // SourceGitHub or SourceMirrorChyan
	proxy        string
	githubMirror string
	cdk          string
	githubToken  string
}

// HasProxy reports a manual update proxy without disclosing its address.
func (s Settings) HasProxy() bool { return s.proxy != "" }

// GitHubMirrorMode describes the selected route without disclosing a custom URL.
func (s Settings) GitHubMirrorMode() string {
	switch s.githubMirror {
	case "":
		return "auto"
	case "off":
		return "off"
	default:
		return "custom"
	}
}

// CDK is the MirrorChyan CDK ("" when none).
func (s Settings) CDK() string { return s.cdk }

// HasCDK: a CDK is set.
func (s Settings) HasCDK() bool { return s.cdk != "" }

// Tails are the last four characters of the saved credentials, by which the user tells them apart ("" when there is
// none, or when it is so short that four characters would give much of it away).
func (s Settings) Tails() (cdk, githubToken string) { return tail(s.cdk), tail(s.githubToken) }

func tail(secret string) string {
	r := []rune(secret)
	if len(r) < 12 {
		return ""
	}
	return string(r[len(r)-4:])
}

type settingsFile struct {
	Source       string `json:"source"`
	Proxy        string `json:"proxy,omitempty"`
	GitHubMirror string `json:"github_mirror,omitempty"`
	CDK          string `json:"cdk,omitempty"` // base64 of the platform-protected blob
	GitHubToken  string `json:"github_token,omitempty"`
}

// cdkEntropy binds the protected blob to this use. It is DPAPI's optional
// entropy on Windows and the Keychain key purpose / authenticated data on macOS.
var cdkEntropy = []byte("ModAVD update: MirrorChyan CDK")
var githubTokenEntropy = []byte("ModAVD update: GitHub token")

// supported: this build can update the package here, and so save what an update needs. A variable for
// the tests, which check both answers on every computer.
var supported = func() bool { return root.CurrentPlatform().Capabilities().Update }

// protectedStorage: this computer can keep a CDK and a token. A variable for the tests, which run on every computer.
var protectedStorage = func() bool { return root.CurrentPlatform().Capabilities().UpdateCredentials }

func githubOnly() error {
	return errs.New(errs.Unsupported, "当前平台不能安全保存 CDK 和 GitHub 访问令牌，更新只能从 GitHub 下载")
}

// settingsPath is per user, independent of the installation; a variable for tests.
var settingsPath = func() string {
	if !supported() {
		return ""
	}
	base := host.UserSettingsDir()
	if base == "" {
		return ""
	}
	return filepath.Join(base, "update-settings.json")
}

// LoadSettings reads the settings; missing or unreadable means GitHub without CDK. A CDK that does not decrypt
// (another user's file, a copied profile) counts as none.
func LoadSettings() Settings {
	s := Settings{Source: SourceGitHub}
	path := settingsPath()
	if path == "" {
		return s
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var f settingsFile
	if json.Unmarshal(b, &f) != nil {
		return s
	}
	return f.settings()
}

func (f settingsFile) settings() Settings {
	s := Settings{Source: SourceGitHub}
	if f.Source == SourceMirrorChyan {
		s.Source = SourceMirrorChyan
	}
	s.proxy, s.githubMirror = f.Proxy, f.GitHubMirror
	s.cdk = unprotectSetting(f.CDK, cdkEntropy)
	s.githubToken = unprotectSetting(f.GitHubToken, githubTokenEntropy)
	return s
}

func unprotectSetting(value string, entropy []byte) string {
	if blob, err := base64.StdEncoding.DecodeString(value); err == nil && len(blob) > 0 {
		if plain, err := host.Unprotect(blob, entropy); err == nil {
			defer clear(plain)
			return strings.TrimSpace(string(plain))
		}
	}
	return ""
}

// checkCDK is cdk trimmed, or invalid_argument when it cannot be a MirrorChyan CDK. The error never quotes it.
func checkCDK(cdk string) (string, error) {
	v := strings.TrimSpace(cdk)
	if len(v) > 256 || strings.ContainsAny(v, "\r\n\t &?#=") {
		return "", errs.New(errs.InvalidArgument, "兑换码格式不正确")
	}
	return v, nil
}

// CheckSource is source when it is SourceGitHub or SourceMirrorChyan, else invalid_argument. MirrorChyan delivers nothing
// without a CDK, so it is unsupported where none can be saved.
func CheckSource(source string) (string, error) {
	switch source {
	case SourceMirrorChyan:
		if !protectedStorage() {
			return "", githubOnly()
		}
		return source, nil
	case SourceGitHub:
		return source, nil
	}
	return "", errs.Newf(errs.InvalidArgument, "更新源只能是 %s 或 %s，收到「%s」", SourceGitHub, SourceMirrorChyan, source)
}

// CallerCDK is the MirrorChyan CDK a caller passed for one run (`modavd update --cdk-dpapi`): b64 is the base64 of
// a Windows DPAPI blob of the UTF-8 CDK, protected by the caller without entropy (CryptProtectData; user or machine
// scope, the blob says which). "" (or only blanks) is no CDK. A blob that is not base64, does not decrypt or is not a CDK is
// invalid_argument; other platforms are unsupported. Neither the blob nor the CDK ever goes into an error.
func CallerCDK(b64 string) (string, error) {
	if !root.CurrentPlatform().Windows() {
		return "", errs.New(errs.Unsupported, "--cdk-dpapi 只在 Windows 上可用")
	}
	b64 = strings.TrimSpace(b64)
	if b64 == "" {
		return "", nil
	}
	blob, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(blob) == 0 {
		return "", errs.New(errs.InvalidArgument, "--cdk-dpapi 不是 base64")
	}
	plain, err := host.Unprotect(blob, nil)
	if err != nil {
		return "", errs.New(errs.InvalidArgument, "--cdk-dpapi 解不开（要用当前用户或本机的 DPAPI 加密，不带 entropy）")
	}
	v, err := checkCDK(string(plain))
	clear(plain)
	if err != nil {
		return "", errs.New(errs.InvalidArgument, "--cdk-dpapi 解出来的 CDK 格式不对")
	}
	return v, nil
}

// Read the protected values under the save lock. LoadSettings deliberately
// treats unreadable credentials as unset, so it cannot be the basis of a write.
// Refuse to overwrite a file this version cannot fully round-trip.
func settingsForSave(path string) (settingsFile, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return settingsFile{}, nil
	}
	if err != nil {
		return settingsFile{}, errs.Wrap(errs.Internal, err, "无法读取现有更新设置，已保留原文件")
	}
	var f *settingsFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || f == nil || dec.Decode(new(any)) != io.EOF {
		return settingsFile{}, errs.New(errs.Internal, "无法读取现有更新设置，已保留原文件")
	}
	return *f, nil
}

// SettingsChange is one atomic edit. Omitted fields keep their previous values.
type SettingsChange struct {
	Source       *string `json:"source"`
	CDK          *string `json:"cdk"`
	GitHubToken  *string `json:"github_token"`
	Proxy        *string `json:"proxy"`
	GitHubMirror *string `json:"github_mirror"`
}

// SaveSettings changes the source and CDK, preserving all other settings.
func SaveSettings(source string, cdk *string) (Settings, error) {
	return SaveCredentials(SettingsChange{Source: &source, CDK: cdk})
}

// SaveCredentials clears an individual credential, proxy or mirror on an empty string.
func SaveCredentials(change SettingsChange) (Settings, error) {
	var s Settings
	if !supported() {
		return s, errs.New(errs.Unsupported, "当前平台暂不支持保存更新设置")
	}
	if (change.CDK != nil || change.GitHubToken != nil) && !protectedStorage() {
		return s, githubOnly()
	}
	path := settingsPath()
	if path == "" {
		return s, errs.New(errs.Internal, "找不到当前用户的配置目录，无法保存更新设置")
	}
	dirMode := os.FileMode(0o755)
	if runtime.GOOS == "darwin" {
		dirMode = 0o700
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return s, errs.Wrap(errs.Internal, err, "无法保存更新设置").WithOutput(err.Error())
	}
	lock, ok, err := host.TryLock(path + ".lock")
	if err != nil {
		return s, errs.Wrap(errs.Internal, err, "无法保存更新设置").WithOutput(err.Error())
	}
	if !ok {
		return s, errs.New(errs.Busy, "正在保存更新设置，请稍后再试")
	}
	defer lock.Unlock()
	f, err := settingsForSave(path)
	if err != nil {
		return s, err
	}
	s = f.settings()
	if change.Source != nil && *change.Source != "" {
		s.Source, err = CheckSource(*change.Source)
		if err != nil {
			return s, err
		}
	}
	cdk, token := change.CDK, change.GitHubToken
	if cdk != nil {
		v, err := checkCDK(*cdk)
		if err != nil {
			return s, err
		}
		s.cdk = v
		f.CDK = ""
	}
	if token != nil {
		v := strings.TrimSpace(*token)
		if len(v) > 256 || strings.ContainsFunc(v, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_')
		}) {
			return s, errs.New(errs.InvalidArgument, "GitHub 访问令牌格式不正确")
		}
		s.githubToken = v
		f.GitHubToken = ""
	}
	if proxy := change.Proxy; proxy != nil {
		s.proxy = strings.TrimSpace(*proxy)
		if s.proxy != "" {
			p, err := parseUpdateProxy(s.proxy)
			if err != nil {
				return s, err
			}
			s.proxy = p.Scheme + "://" + p.Host
		}
		f.Proxy = s.proxy
	}
	if change.GitHubMirror != nil {
		s.githubMirror, err = githubMirrorPrefix(*change.GitHubMirror)
		if err != nil {
			return s, err
		}
		f.GitHubMirror = s.githubMirror
	}
	f.Source = s.Source
	if cdk != nil && s.cdk != "" {
		blob, err := host.Protect([]byte(s.cdk), cdkEntropy)
		if err != nil {
			return s, errs.Wrap(errs.Internal, err, "无法安全保存兑换码")
		}
		f.CDK = base64.StdEncoding.EncodeToString(blob)
	}
	if token != nil && s.githubToken != "" {
		blob, err := host.Protect([]byte(s.githubToken), githubTokenEntropy)
		if err != nil {
			return s, errs.Wrap(errs.Internal, err, "无法安全保存 GitHub 访问令牌")
		}
		f.GitHubToken = base64.StdEncoding.EncodeToString(blob)
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return s, errs.Wrap(errs.Internal, err, "保存更新设置失败")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return s, errs.Wrap(errs.Internal, err, "无法保存更新设置").WithOutput(err.Error())
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return s, errs.Wrap(errs.Internal, err, "无法保存更新设置").WithOutput(err.Error())
	}
	return s, nil
}
