package snapdclient

import (
	"testing"
)

func TestParseAssertionStream(t *testing.T) {
	tests := []struct {
		name       string
		data       string
		wantCount  int
		checkKey   string
		checkValue string
	}{
		{"empty data", "", 0, "", ""},
		{"single assertion", "type: account\naccount-id: abc123\nusername: testuser\n",
			1, "account-id", "abc123"},
		{"two assertions", "type: account\naccount-id: first\n\ntype: account\naccount-id: second\n",
			2, "account-id", "first"},
		{"colon in value", "url: https://example.com/path\ntype: account\n",
			1, "url", "https://example.com/path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseAssertionStream([]byte(tt.data))
			if len(got) != tt.wantCount {
				t.Fatalf("got %d assertions, want %d", len(got), tt.wantCount)
			}
			if tt.checkKey != "" && got[0].Headers[tt.checkKey] != tt.checkValue {
				t.Fatalf("%s: got %q, want %q", tt.checkKey, got[0].Headers[tt.checkKey], tt.checkValue)
			}
		})
	}

	t.Run("body after blank line not in headers", func(t *testing.T) {
		data := []byte("type: account\naccount-id: abc\n\nsignature-block-follows")
		got := parseAssertionStream(data)
		for _, a := range got {
			if _, ok := a.Headers["signature-block-follows"]; ok {
				t.Fatal("body content should not be a header")
			}
		}
	})

	t.Run("non-header section skipped", func(t *testing.T) {
		data := []byte("not-a-header\n\ntype: account\naccount-id: valid\n")
		got := parseAssertionStream(data)
		found := false
		for _, a := range got {
			if a.Headers["account-id"] == "valid" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected assertion with account-id=valid")
		}
	})
}
