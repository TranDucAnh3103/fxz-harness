//go:build windows

package vault

func (v *Vault) acquireFileLock() (func(), error) {
	return func() {}, nil
}
