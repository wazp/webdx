package target

import (
	"net/url"
	"testing"
)

func TestNormalize(t *testing.T) {
	tests := []struct {
		in, want string
		wantErr  bool
	}{
		{"https://example.com", "https://example.com/", false},
		{"http://example.com/a?b=c&d=e%20f", "http://example.com/a?b=c&d=e%20f", false},
		{"example.com", "https://example.com/", false},
		{"Example.COM/Path", "https://example.com/Path", false},
		{"example.com:8443", "https://example.com:8443/", false},
		{"//cdn.example.com/x.js", "https://cdn.example.com/x.js", false},
		{"https://example.com/p?q=1#frag", "https://example.com/p?q=1", false},
		{"HTTPS://example.com/", "https://example.com/", false},
		{"[::1]:8080", "https://[::1]:8080/", false},
		{"localhost:3000/health", "https://localhost:3000/health", false},
		{"https://example.com/?", "https://example.com/?", false},
		{"https://example.com/?a=1&a=2&b", "https://example.com/?a=1&a=2&b", false},
		{"  https://example.com  ", "https://example.com/", false},
		{"", "", true},
		{"ftp://example.com", "", true},
		{"file:///etc/passwd", "", true},
		{"javascript://alert(1)", "", true},
		{"mailto:someone@example.com", "", true},
		{"javascript:alert(1)", "", true},
		{"data:text/html,hi", "", true},
		{"https://", "", true},
		{"example.com:99999", "", true},
		{"example.com:abc", "", true},
	}
	for _, tt := range tests {
		u, err := Normalize(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Errorf("Normalize(%q) = %v, want error", tt.in, u)
			}
			continue
		}
		if err != nil {
			t.Errorf("Normalize(%q) error: %v", tt.in, err)
			continue
		}
		if u.String() != tt.want {
			t.Errorf("Normalize(%q) = %q, want %q", tt.in, u.String(), tt.want)
		}
	}
}

func TestHostPort(t *testing.T) {
	tests := []struct{ in, host, port string }{
		{"example.com", "example.com", "443"},
		{"example.com:8443", "example.com", "8443"},
		{"https://example.com/path", "example.com", "443"},
		{"https://example.com:9443", "example.com", "9443"},
	}
	for _, tt := range tests {
		h, p, err := HostPort(tt.in)
		if err != nil || h != tt.host || p != tt.port {
			t.Errorf("HostPort(%q) = %q, %q, %v", tt.in, h, p, err)
		}
	}
	if _, _, err := HostPort("http://example.com"); err == nil {
		t.Error("HostPort(http://...) should fail")
	}
}

func TestResolve(t *testing.T) {
	base, _ := url.Parse("https://example.com/a/b/c?x=1")
	tests := []struct{ ref, want string }{
		{"/root", "https://example.com/root"},
		{"rel", "https://example.com/a/b/rel"},
		{"../up", "https://example.com/a/up"},
		{"//other.com/p", "https://other.com/p"},
		{"http://plain.com/", "http://plain.com/"},
		{"?q=2", "https://example.com/a/b/c?q=2"},
		{"/x?a=1&b=%2F#frag", "https://example.com/x?a=1&b=%2F"},
	}
	for _, tt := range tests {
		got, err := Resolve(base, tt.ref)
		if err != nil || got.String() != tt.want {
			t.Errorf("Resolve(%q) = %v, %v; want %q", tt.ref, got, err, tt.want)
		}
	}
}

func TestJoinPathAndRelative(t *testing.T) {
	base, _ := url.Parse("https://example.com/en/")
	tests := []struct{ p, want string }{
		{"/rss/", "https://example.com/rss/"},
		{"robots.txt", "https://example.com/robots.txt"},
		{"/search?q=a+b&x=%20", "https://example.com/search?q=a+b&x=%20"},
		{"https://old.example.org/legacy?id=7", "https://example.com/legacy?id=7"},
	}
	for _, tt := range tests {
		got, err := JoinPath(base, tt.p)
		if err != nil || got.String() != tt.want {
			t.Errorf("JoinPath(%q) = %v, %v; want %q", tt.p, got, err, tt.want)
		}
	}
	other, _ := url.Parse("https://cdn.example.com/x")
	same, _ := url.Parse("https://example.com:443/y?z=1")
	if r := Relative(base, same); r != "/y?z=1" {
		t.Errorf("Relative same origin = %q", r)
	}
	if r := Relative(base, other); r != "https://cdn.example.com/x" {
		t.Errorf("Relative cross origin = %q", r)
	}
	creds, _ := url.Parse("https://user:secret@example.com/")
	if d := Display(creds); d != "https://user:xxxxx@example.com/" {
		t.Errorf("Display did not redact: %q", d)
	}
}
