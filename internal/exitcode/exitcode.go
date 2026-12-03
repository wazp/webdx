// Package exitcode defines the process exit codes shared by every webdx command.
package exitcode

const (
	// OK means the command completed. Any HTTP status, including 4xx and 5xx, is a valid result.
	OK = 0
	// CheckFailed means the command completed but an explicit check failed
	// (expectation mismatch, certificate verification, redirect loop, ...).
	CheckFailed = 1
	// Usage means the invocation was invalid (bad flags, URL or input file).
	Usage = 2
	// Transport means at least one request failed before an HTTP response was received.
	Transport = 3
	// Internal means an unexpected internal error.
	Internal = 4
)

var rank = map[int]int{OK: 0, CheckFailed: 1, Transport: 2, Internal: 3, Usage: 4}

// Worst returns the code with the highest precedence (2 > 4 > 3 > 1 > 0).
func Worst(codes ...int) int {
	out := OK
	for _, c := range codes {
		if rank[c] > rank[out] {
			out = c
		}
	}
	return out
}
