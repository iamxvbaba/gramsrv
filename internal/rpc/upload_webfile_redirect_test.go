package rpc

import (
	"net/http"
	"net/url"
	"testing"
)

func TestInlineWebFileRedirectPolicyRejectsDowngradeAndExcessHops(t *testing.T) {
	httpsURL, _ := url.Parse("https://example.com/file.pdf")
	httpURL, _ := url.Parse("http://example.com/file.pdf")

	if err := inlineWebFileRedirectPolicy(&http.Request{URL: httpsURL}, []*http.Request{{}}); err != nil {
		t.Fatalf("https redirect rejected: %v", err)
	}
	if err := inlineWebFileRedirectPolicy(&http.Request{URL: httpURL}, []*http.Request{{}}); err == nil {
		t.Fatal("http downgrade redirect accepted")
	}
	via := make([]*http.Request, 5)
	if err := inlineWebFileRedirectPolicy(&http.Request{URL: httpsURL}, via); err == nil {
		t.Fatal("redirect chain longer than 4 hops accepted")
	}
}
