//go:build !unix && !windows

package inbox

func acquireFileLock(string) (func(), error) {
	return func() {}, nil
}
