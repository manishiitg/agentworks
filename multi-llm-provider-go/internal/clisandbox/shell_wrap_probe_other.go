//go:build !linux

package clisandbox

func shellWrapAvailable(string) (bool, string) {
	return false, "unsupported_os"
}
