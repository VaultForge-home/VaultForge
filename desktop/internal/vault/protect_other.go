//go:build !windows

package vault

// On Linux/macOS (development builds) values are stored as-is; the vault
// file itself is created with mode 0600.
func protect(plain []byte) ([]byte, error) { return append([]byte(nil), plain...), nil }

func unprotect(enc []byte) ([]byte, error) { return append([]byte(nil), enc...), nil }
