package cli

import (
	"strings"
	"testing"

	"github.com/wazp/webdx/internal/exitcode"
	"github.com/wazp/webdx/internal/testutil"
)

func condResults(t *testing.T, m map[string]any) (string, string) {
	t.Helper()
	tests := m["tests"].([]any)
	return tests[0].(map[string]any)["result"].(string), tests[1].(map[string]any)["result"].(string)
}

func TestConditional(t *testing.T) {
	srv := testutil.Server(t)

	r := run(t, "conditional", srv.URL+"/conditional/strong").wantCode(t, 0)
	contains(t, r.stdout, `ETag: "v1"`, "If-None-Match", "If-Modified-Since", "304 Not Modified", "not automatically wrong")

	cases := []struct {
		path          string
		inm, ims      string
		noteSubstring string
	}{
		{"/conditional/strong", condNotModified, condNotModified, ""},
		{"/conditional/weak", condNotModified, condNotModified, "Weak ETag"},
		{"/conditional/lastmod-only", condSkipped, condNotModified, ""},
		{"/conditional/ignores", condFull, condFull, ""},
		{"/conditional/changing", condFull, condSkipped, ""},
		{"/conditional/unquoted", condFull, condFull, "not a quoted string"},
		{"/conditional/none", condSkipped, condSkipped, "No ETag or Last-Modified"},
	}
	for _, tc := range cases {
		m := run(t, "conditional", srv.URL+tc.path, "--json").wantCode(t, 0).json(t)
		inm, ims := condResults(t, m)
		if inm != tc.inm || ims != tc.ims {
			t.Errorf("%s: If-None-Match=%s If-Modified-Since=%s, want %s/%s", tc.path, inm, ims, tc.inm, tc.ims)
		}
		if tc.noteSubstring != "" {
			found := false
			for _, n := range m["notes"].([]any) {
				if strings.Contains(n.(string), tc.noteSubstring) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: missing note %q in %v", tc.path, tc.noteSubstring, m["notes"])
			}
		}
	}

	// The weak ETag must be sent back exactly, including the W/ prefix and quotes.
	m := run(t, "conditional", srv.URL+"/conditional/weak", "--json").json(t)
	if v := m["tests"].([]any)[0].(map[string]any)["value"]; v != `W/"v1"` {
		t.Errorf("If-None-Match sent %v", v)
	}
	contains(t, run(t, "conditional", srv.URL+"/conditional/changing").stdout, "ETag changed between requests")
	contains(t, run(t, "conditional", srv.URL+"/conditional/ignores").stdout, "If-None-Match appears unsupported")

	// Redirects are followed by default.
	contains(t, run(t, "conditional", srv.URL+"/redirect/chain").wantCode(t, 0).stdout, "redirected from")
	run(t, "conditional", "http://"+testutil.ClosedPort(t), "--json").wantCode(t, exitcode.Transport).json(t)
}
