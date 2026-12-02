package host

import (
	"crypto/sha256"
	"encoding/hex"
)

// ManagerRootKey identifies a manager's local state and browser profile for a ModAVD root.
func ManagerRootKey(path string) string {
	sum := sha256.Sum256([]byte(managerRootIdentity(path)))
	return hex.EncodeToString(sum[:8])
}
