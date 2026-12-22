package avd

import "modavd/internal/engine"

func NextOnlyAdvice() string {
	if engine.Next.Runtime().Process == engine.DarwinNextProcess {
		return "macOS 仅支持 Android 17（API 37）Google Play arm64-v8a 无头实例"
	}
	return LinuxNextOnly
}
