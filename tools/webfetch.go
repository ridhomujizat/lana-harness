package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/ridhomujizat/lana-harness/core"
	"golang.org/x/net/html"
)

const webFetchLimit = 5 << 20

var webFetchTimeout = 30 * time.Second

var webFetchSpec = json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","format":"uri","pattern":"^https?://","description":"HTTP or HTTPS URL to fetch."}},"required":["url"],"additionalProperties":false}`)

// webFetchDescription explains what web_fetch returns and its main limits.
const webFetchDescription = "Fetches an HTTP or HTTPS URL and returns its content as text: HTML is converted to Markdown, and text/plain or application/json is returned raw. " +
	"Times out after 30 seconds, rejects responses over 5 MiB and non-text content types, and follows at most 5 redirects."

// alibabaMetadataIP is the Alibaba Cloud instance metadata endpoint.
var alibabaMetadataIP = net.IPv4(100, 100, 100, 200)

// webFetchTransport clones the default transport (proxy from the environment,
// timeouts) and dials through a guard that refuses cloud metadata and
// link-local or multicast targets. The check lives in the dialer, so it also
// covers a redirect and a DNS rebind.
var webFetchTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   blockDialAddress,
	}).DialContext
	return transport
}()

// blockDialAddress refuses a dial to a blocked address. net calls it with the
// resolved address, so a hostname that resolves to one is refused too.
func blockDialAddress(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	if ip := net.ParseIP(host); ip != nil {
		return blockedAddress(ip)
	}
	return nil
}

// blockedAddress returns an error for an address web_fetch must not reach:
// cloud metadata endpoints, the unspecified address, and link-local or
// multicast ranges (IsMulticast also covers link-local multicast). Loopback
// and private ranges stay allowed on purpose: the owner fetches local dev
// servers, and a network fetch needs approval under the ask policy.
func blockedAddress(ip net.IP) error {
	switch {
	case ip.IsUnspecified(), ip.IsMulticast(), ip.IsLinkLocalUnicast(), ip.Equal(alibabaMetadataIP):
		return fmt.Errorf("blocked address: %s", ip)
	}
	return nil
}

type webFetchTool struct{ guard *Guard }

// NewWebFetch creates the web_fetch tool.
func NewWebFetch(guard *Guard) core.Tool { return &webFetchTool{guard: guard} }

func (t *webFetchTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: "web_fetch", Description: webFetchDescription, InputSchema: webFetchSpec}
}
func (t *webFetchTool) Risk(json.RawMessage) core.Risk { return core.RiskNetwork }

func (t *webFetchTool) Call(ctx context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	var in struct {
		URL string `json:"url"`
	}
	if err := decodeInput(raw, &in); err != nil {
		return inputErrorOutput(err)
	}
	_, text, saved, err := fetchMarkdownWithStats(ctx, in.URL)
	if err != nil {
		return errorOutput(err.Error())
	}
	out, err := successOutput(text)
	if err != nil {
		return out, err
	}
	out.SavedChars = saved
	return out, nil
}

// FetchMarkdown fetches an HTTP or HTTPS URL and returns the page title (when
// the response is HTML) and the content converted to Markdown. It is the shared
// fetch-and-convert code of web_fetch and knowledge_ingest (REQ-KNW-020). The
// error texts are the ones web_fetch has always returned.
func FetchMarkdown(ctx context.Context, rawURL string) (title, markdown string, err error) {
	title, markdown, _, err = fetchMarkdownWithStats(ctx, rawURL)
	return title, markdown, err
}

// ClipArticle is the dashboard's public web reader. Unlike web_fetch it has
// no approval step for private development servers. Validate each resolved
// destination at dial time, including redirects, without a proxy.
func ClipArticle(ctx context.Context, rawURL string) (string, string, error) {
	transport := webFetchTransport.Clone()
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{Timeout: webFetchTimeout, Control: publicArticleAddress}).DialContext
	defer transport.CloseIdleConnections()
	title, md, _, err := fetchWithTransport(ctx, rawURL, transport, true)
	if err != nil {
		return "", "", err
	}
	if title == "" {
		u, _ := url.Parse(rawURL)
		title = u.Hostname()
	}
	return title, sourceURLFrontmatter(rawURL) + md, nil
}

func publicArticleAddress(network, addr string, conn syscall.RawConn) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	v4 := ip.To4()
	shared := v4 != nil && v4[0] == 100 && v4[1]&0xc0 == 64 // carrier-grade NAT, 100.64.0.0/10
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || shared {
		return errors.New("expected a public website")
	}
	return blockDialAddress(network, addr, conn)
}

func validArticleURL(u *url.URL) bool {
	return (u.Scheme == "https" || u.Scheme == "http") && u.User == nil && u.Hostname() != "" &&
		(u.Port() == "" || u.Port() == "80" || u.Port() == "443")
}

func fetchMarkdownWithStats(ctx context.Context, rawURL string) (title, markdown string, savedChars int, err error) {
	return fetchWithTransport(ctx, rawURL, webFetchTransport, false)
}

func fetchWithTransport(ctx context.Context, rawURL string, transport *http.Transport, publicOnly bool) (title, markdown string, savedChars int, err error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || publicOnly && !validArticleURL(parsed) {
		return "", "", 0, errors.New("url must be http or https")
	}
	client := &http.Client{
		Timeout:   webFetchTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if publicOnly && !validArticleURL(req.URL) {
				return errors.New("expected a public website")
			}
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return "", "", 0, errors.New("timed out after 30 seconds")
		}
		return "", "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return "", "", 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, webFetchLimit+1))
	if err != nil {
		return "", "", 0, err
	}
	if len(body) > webFetchLimit {
		return "", "", 0, errors.New("response too large")
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		mediaType = resp.Header.Get("Content-Type")
	}
	var text string
	switch mediaType {
	case "text/html":
		title, text, savedChars, err = htmlToCleanMarkdown(body)
		if err != nil {
			return "", "", 0, err
		}
	case "text/plain", "application/json":
		text = string(body)
	default:
		return "", "", 0, errors.New("unsupported content type: " + mediaType)
	}
	trimmed := strings.TrimSpace(text)
	truncated := truncateText(trimmed, maxToolOutput)
	if diff := len([]rune(trimmed)) - len([]rune(truncated)); diff > 0 {
		savedChars += diff
	}
	return title, truncated, savedChars, nil
}

// htmlToCleanMarkdown extracts the title, strips boilerplate chrome (nav,
// footer, aside, header outside main content, script/style/svg/iframe),
// converts the remaining HTML to Markdown, and collapses excess blank lines
// and repeated navigation lines.
func htmlToCleanMarkdown(body []byte) (title, markdown string, savedChars int, err error) {
	cleaned, removedChars, err := stripHTMLWithStats(body)
	if err != nil {
		return "", "", 0, err
	}
	title = htmlTitle(string(body))
	if title == "" {
		title = htmlTitle(cleaned)
	}
	md, err := htmltomarkdown.ConvertString(cleaned)
	if err != nil {
		return "", "", 0, err
	}
	compact := normalizeMarkdown(md)
	saved := removedChars
	if diff := len([]rune(md)) - len([]rune(compact)); diff > 0 {
		saved += diff
	}
	return title, compact, saved, nil
}

// htmlTitle returns the trimmed text of the first <title> element of a document.
func htmlTitle(doc string) string {
	node, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		return ""
	}
	var title string
	var find func(*html.Node) bool
	find = func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "title" {
			title = strings.TrimSpace(textContent(n))
			return true
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			if find(child) {
				return true
			}
		}
		return false
	}
	find(node)
	return title
}

// textContent concatenates the text nodes under n.
func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return b.String()
}

func stripHTML(body []byte) (string, error) {
	cleaned, _, err := stripHTMLWithStats(body)
	return cleaned, err
}

// stripHTMLWithStats removes scripts, styles, embedded non-text elements, and
// navigation/footer/aside boilerplate, preferring <main> or <article> when
// they carry substantial content. It returns the rendered cleaned HTML and the
// approximate number of visible text runes removed by boilerplate stripping.
func stripHTMLWithStats(body []byte) (string, int, error) {
	node, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	// First remove always-noise elements (script/style/noscript/svg/iframe/etc.)
	// so baseline text length excludes code/CSS.
	removeElements(node, func(n *html.Node, _ bool) bool {
		switch n.Data {
		case "script", "style", "noscript", "svg", "iframe", "template", "canvas":
			return true
		}
		return false
	}, false)
	beforeRunes := len([]rune(strings.TrimSpace(textContent(node))))

	// Remove chrome boilerplate (nav, footer, aside, top-level header, and
	// aria-hidden / boilerplate roles).
	removeElements(node, func(n *html.Node, insideMain bool) bool {
		if isHiddenElement(n) {
			return true
		}
		switch n.Data {
		case "nav", "footer", "aside":
			return true
		case "header":
			return !insideMain
		}
		switch htmlAttr(n, "role") {
		case "navigation", "banner", "contentinfo", "complementary":
			return true
		}
		return false
	}, false)

	target := node
	if mainNode := findMainContent(node); mainNode != nil {
		mainRunes := len([]rune(strings.TrimSpace(textContent(mainNode))))
		if mainRunes >= 200 {
			target = mainNode
		}
	}
	afterRunes := len([]rune(strings.TrimSpace(textContent(target))))
	saved := 0
	if beforeRunes > afterRunes {
		saved = beforeRunes - afterRunes
	}
	var buf bytes.Buffer
	if err := html.Render(&buf, target); err != nil {
		return "", 0, err
	}
	return buf.String(), saved, nil
}

func removeElements(n *html.Node, drop func(*html.Node, bool) bool, insideMain bool) {
	if n.Type == html.ElementNode {
		if drop(n, insideMain) {
			if n.Parent != nil {
				n.Parent.RemoveChild(n)
			}
			return
		}
		if n.Data == "main" || n.Data == "article" {
			insideMain = true
		}
	}
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		removeElements(child, drop, insideMain)
		child = next
	}
}

func isHiddenElement(n *html.Node) bool {
	if htmlAttr(n, "aria-hidden") == "true" {
		return true
	}
	for _, a := range n.Attr {
		if a.Key == "hidden" {
			return true
		}
	}
	return false
}

func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return strings.ToLower(strings.TrimSpace(a.Val))
		}
	}
	return ""
}

// findMainContent locates the primary content container: the first <main>
// element if present, or the single <article> element when a page has exactly
// one article and no <main>. Pages with multiple <article> elements keep the
// cleaned document so no article is dropped.
func findMainContent(root *html.Node) *html.Node {
	var mainNode, singleArticle *html.Node
	articleCount := 0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "main":
				if mainNode == nil {
					mainNode = n
				}
			case "article":
				articleCount++
				if articleCount == 1 {
					singleArticle = n
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if mainNode != nil {
		return mainNode
	}
	if articleCount == 1 {
		return singleArticle
	}
	return nil
}

// normalizeMarkdown trims trailing spaces and collapses runs of blank lines
// outside fenced code blocks. Code blocks and repeated content lines are
// preserved verbatim so code snippets, tables, and prose are never altered.
func normalizeMarkdown(md string) string {
	lines := strings.Split(md, "\n")
	out := make([]string, 0, len(lines))
	blankRun := 0
	var fenceChar byte
	var fenceLen int
	for _, line := range lines {
		trimmedRight := strings.TrimRight(line, " \t\r")
		if fenceChar != 0 {
			out = append(out, trimmedRight)
			if isClosingFence(trimmedRight, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
				blankRun = 0
			}
			continue
		}
		if ch, n := openingFence(trimmedRight); ch != 0 {
			fenceChar = ch
			fenceLen = n
			blankRun = 0
			out = append(out, trimmedRight)
			continue
		}
		if strings.TrimSpace(trimmedRight) == "" {
			blankRun++
			if blankRun <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, trimmedRight)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func openingFence(line string) (byte, int) {
	trimmed := strings.TrimLeft(line, " ")
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0
	}
	return ch, n
}

func isClosingFence(line string, ch byte, minLen int) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < minLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}
