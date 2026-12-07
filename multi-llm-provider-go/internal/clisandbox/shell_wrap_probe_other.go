//go:build !linux

package clisandbox

func shellWrapAvailable(string) bool {
	return false
}
