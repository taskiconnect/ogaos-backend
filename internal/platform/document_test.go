package platform

import (
	"strings"
	"testing"
)

func TestMessageEscaping(t *testing.T) {
	v, err := Render(Document{{Kind: "paragraph", Runs: []Run{{Text: "<script>alert('x')</script>", Bold: true}}}})
	if err != nil || strings.Contains(v, "<script>") || !strings.Contains(v, "<strong>") {
		t.Fatalf("Unsafe message: %s %v", v, err)
	}
}
func TestMessageRejectsUnsafeLinks(t *testing.T) {
	for _, link := range []string{"javascript:alert(1)", "http://example.com", "https://user:pass@example.com"} {
		if _, err := Render(Document{{Kind: "paragraph", Runs: []Run{{Text: "link", Link: link}}}}); err == nil {
			t.Fatalf("Accepted unsafe link %s", link)
		}
	}
}
