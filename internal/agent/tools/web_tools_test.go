package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestWebLive(t *testing.T) {
	if os.Getenv("DODO_TEST_LIVE_WEB") != "1" {
		t.Skip("opt in with DODO_TEST_LIVE_WEB=1")
	}
	for _, tc := range []struct {
		tool Tool
		args string
	}{
		{WebSearchTool{}, `{"query":"golang documentation","limit":3}`},
		{WebSearchTool{}, `{"query":"Go 语言 官方文档","limit":3}`},
		{WebFetchTool{}, `{"url":"https://go.dev/doc/"}`},
		{WebFetchTool{}, `{"url":"https://skills.sh/api/search?q=testing&limit=3"}`},
	} {
		t.Run(tc.args, func(t *testing.T) {
			t.Parallel()
			out := tc.tool.Execute(t.Context(), &ExecContext{}, json.RawMessage(tc.args))
			t.Logf("%.350s", out.Text)
			if out.IsError || !strings.Contains(out.Text, "https://") {
				t.Fatal("no live result")
			}
		})
	}
}

func TestWebDestinations(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1", "http://[::ffff:192.168.1.1]", "http://[::1]", "https://169.254.169.254", "https://100.64.1.1", "http://[fc00::1]", "http://[64:ff9b::7f00:1]", "https://a:b@example.org", "http://localhost", "file:///test", "https://example.org:8080"} {
		u, err := url.Parse(raw)
		if err == nil && checkWebURL(u) == nil {
			t.Errorf("allowed %s", raw)
		}
	}
	if checkWebDial(context.Background(), "tcp", "10.0.0.1:443", nil) == nil || checkWebDial(context.Background(), "tcp", "1.1.1.1:443", nil) != nil {
		t.Error("dial filtering failed")
	}
	origin, _ := http.NewRequest("GET", "https://example.org", nil)
	for _, target := range []string{"https://127.0.0.1", "http://example.org"} {
		req, _ := http.NewRequest("GET", target, nil)
		if webClient.CheckRedirect(req, []*http.Request{origin}) == nil {
			t.Errorf("allowed redirect to %s", target)
		}
	}
}

func TestWebParsing(t *testing.T) {
	link := "https://go.dev/doc/"
	item := `<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?u=a1` + base64.RawURLEncoding.EncodeToString([]byte(link)) + `">Go &amp; docs</a></h2><p>Go <b>标准库</b></p></li>`
	got := bingResults("<ol>"+item+item+`<li class="b_algo"><h2><a href="javascript:bad()">bad</a></h2></li></ol>`, 5)
	if got != "1. Go & docs\nhttps://go.dev/doc/\nGo 标准库\n" {
		t.Fatal(got)
	}
	page := pageText("<title>文档</title><nav>menu</nav><main><h1>Intro</h1><p>hello <b>world</b></p><script>bad()</script></main><footer>copyright</footer>")
	if page != "文档\nIntro\nhello world" {
		t.Fatal(page)
	}
}

func TestWebPermission(t *testing.T) {
	reg := DefaultRegistry()
	for name, args := range map[string]string{"web_search": `{"query":"test"}`, "web_fetch": `{"url":"https://example.org/"}`} {
		tool, ok := reg.Get(name)
		if !ok || !tool.ReadOnly() || !json.Valid(tool.Schema()) {
			t.Fatal(name)
		}
		out := tool.Execute(t.Context(), &ExecContext{RequireCommandPermission: true}, json.RawMessage(args))
		if !out.IsError || !strings.Contains(out.Text, "denied") {
			t.Fatal(out)
		}
	}
}

func TestWebBounds(t *testing.T) {
	content := strings.Repeat("文", 12000) + "末尾"
	first := webPageOutput("example.org", "https://example.org", content, 0)
	second := webPageOutput("example.org", "https://example.org", content, 12000)
	if !strings.Contains(first.Text, "offset=12000") || strings.Contains(first.Text, "末尾") || !strings.HasSuffix(second.Text, "\n末尾") {
		t.Fatal("incorrect character offset")
	}
	for _, tc := range []struct {
		mime         string
		status, size int
	}{
		{"application/octet-stream", 200, 1}, {"text/plain", 429, 0}, {"text/html", 200, maxWebBytes + 1},
	} {
		client := &http.Client{Transport: handlerRoundTripper{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.mime)
			w.WriteHeader(tc.status)
			w.Write([]byte(strings.Repeat("x", tc.size)))
		})}}
		if _, _, _, err := getWeb(t.Context(), client, "https://example.org"); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
