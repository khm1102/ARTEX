//go:build unix

package server

import "os"

// claudeCLIEnv is the environment the claude CLI runs with: the executor
// allow-list, ALWAYS (even when the uid drop is off), so the server's API keys,
// DSN and ARTEX_* secrets never reach a process that talks to a third party.
func claudeCLIEnv() []string {
	// DISABLE_AUTOUPDATER: the image pins the CLI version; a self-update would
	// download an unpinned binary into the executor home.
	return append(executorEnv(os.Environ(), nil), "DISABLE_AUTOUPDATER=1")
}
