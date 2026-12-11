package management

import (
	"os"
	"strings"
	"sync"
)

// HostnameHeader carries the short name of the machine the proxy runs on, so
// a control panel can say which one it is looking at.
const HostnameHeader = "X-CPA-HOSTNAME"

// machineName returns the machine's host name without its domain, read once.
// It is empty when the system will not say.
var machineName = sync.OnceValue(func() string {
	name, errHostname := os.Hostname()
	if errHostname != nil {
		return ""
	}
	return shortHostname(name)
})

// shortHostname cuts a host name at its first dot and drops anything that
// does not belong in a header.
func shortHostname(name string) string {
	name, _, _ = strings.Cut(strings.TrimSpace(name), ".")
	for _, r := range name {
		if r <= ' ' || r > '~' {
			return ""
		}
	}
	return name
}
