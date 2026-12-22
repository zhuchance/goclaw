package tool

import (
	"net"
	"net/url"
	"testing"
)

func TestValidateFetchURL(t *testing.T) {
	cases := []struct {
		raw     string
		wantErr bool
	}{
		{"https://example.com/page", false},
		{"http://example.com", false},
		{"file:///etc/passwd", true},
		{"ftp://example.com", true},
		{"http://", true},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", tc.raw, err)
		}
		err = validateFetchURL(u)
		if (err != nil) != tc.wantErr {
			t.Errorf("validateFetchURL(%q) err = %v, wantErr %v", tc.raw, err, tc.wantErr)
		}
	}
}

func TestIsBlockedIP(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"10.0.0.1", true},
		{"192.168.1.1", true},
		{"172.16.0.1", true},
		{"169.254.169.254", true},
		{"0.0.0.0", true},
		{"93.184.216.34", false},
	}
	for _, tc := range cases {
		ip := net.ParseIP(tc.ip)
		if got := isBlockedIP(ip); got != tc.blocked {
			t.Errorf("isBlockedIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
		}
	}
}

func TestExtractPlainText(t *testing.T) {
	raw := `<html><head><style>body{color:red}</style></head><body><script>alert(1)</script><h1>Hello</h1><p>World</p></body></html>`
	got, err := extractPlainText(raw)
	if err != nil {
		t.Fatalf("extractPlainText error: %v", err)
	}
	if got != "Hello World" {
		t.Errorf("extractPlainText = %q, want %q", got, "Hello World")
	}
}
