package contract

// IsBootID checks whether s has 8-4-4-4-12 hex digit format.
func IsBootID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for k, r := range s {
		switch k {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f' || 'A' <= r && r <= 'F') {
				return false
			}
		}
	}
	return true
}
