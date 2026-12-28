package pr

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	feedHops = 3   // redirects followed
	titleLen = 160 // characters of one headline
)

// checkFeedURL says what is wrong with a configured feed, or "". It never
// repeats the URL: a feed's address can hold a private key.
func checkFeedURL(raw string) string {
	u, err := url.Parse(raw)
	switch {
	case len(raw) > 2000 || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }):
		return "want an address of at most 2000 bytes without spaces"
	case err != nil:
		return "not a valid address"
	case u.Scheme != "http" && u.Scheme != "https":
		return "only http:// and https:// addresses"
	case u.Hostname() == "":
		return "the address has no host"
	case u.User != nil:
		return "no user name or password in the address"
	}
	return ""
}

// feedNames names each feed for the manifest and the pack by its host only.
func feedNames(urls []string) []string {
	seen := map[string]int{}
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		host := "?"
		if u, err := url.Parse(raw); err == nil {
			host = tidy(strings.ToLower(u.Hostname()), 100)
		}
		seen[host]++
		if n := seen[host]; n > 1 {
			host = fmt.Sprintf("%s (%d)", host, n)
		}
		out = append(out, "feed "+host)
	}
	return out
}

// ---- addresses ---------------------------------------------------------------------------

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(list))
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

var (
	// Special-purpose IPv4 ranges: this host, private, shared, link-local
	// (cloud metadata), documentation, benchmarks, multicast, reserved.
	special4 = prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4")
	// Of IPv6 only global unicast is public, without the ranges that wrap an
	// IPv4 address (Teredo, 6to4) or are kept for documentation.
	global6  = netip.MustParsePrefix("2000::/3")
	special6 = prefixes("2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20")
	shared4  = netip.MustParsePrefix("100.64.0.0/10")
)

func within(a netip.Addr, list []netip.Prefix) bool {
	return slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(a) })
}

// publicAddr reports whether a is an ordinary address of the internet.
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if a.Is4() {
		return !within(a, special4)
	}
	return a.Zone() == "" && global6.Contains(a) && !within(a, special6)
}

// privateAddr also takes this machine and its private networks, for
// pack.feeds_private; link-local addresses stay refused.
func privateAddr(a netip.Addr) bool {
	a = a.Unmap()
	return publicAddr(a) || a.IsLoopback() || a.IsPrivate() || shared4.Contains(a)
}

// errLocal is a connection refused because of where it leads.
var errLocal = errors.New("refused: a local or private address (pack.feeds_private is for addresses in the config, never for redirects)")

// feedClient connects only to addresses allow accepts. The check runs on the
// address being dialed, after the name was resolved, so no DNS answer gets
// around it; there is no proxy, which would dial for us, and no cookie jar.
func feedClient(allow func(netip.Addr) bool) *http.Client {
	d := &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !allow(ap.Addr()) {
			return errLocal
		}
		return nil
	}}
	return &http.Client{
		Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
			TLSHandshakeTimeout: 5 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ---- one feed ------------------------------------------------------------------------------

type feed struct {
	url              string
	titles, maxBytes int
	first, hop       func(netip.Addr) bool // which addresses the configured URL and a redirect may reach

	mu   sync.Mutex
	got  []string
	note string
	done bool
}

func (f *feed) read(ctx context.Context) {
	got, err := f.fetch(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got, f.done = got, true
	if err != nil {
		f.note = feedNote(err)
		if len(got) > 0 {
			f.note = "partial: " + f.note
		}
	}
}

// feedErr is a failure in this module's own words, fit for the manifest.
type feedErr string

func (e feedErr) Error() string { return string(e) }

// feedNote words a failure for the manifest, which any agent may read: never
// with the address, which may hold a key, nor with text of the feed or of the
// network, which other errors carry.
func feedNote(err error) string {
	var ne net.Error
	var de *net.DNSError
	var ue *url.Error
	var fe feedErr
	switch {
	case errors.Is(err, errLocal):
		return errLocal.Error()
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "no answer in time (pack.senses_seconds)"
	case errors.As(err, &de):
		return "the host name does not resolve"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "the host refuses the connection"
	case errors.As(err, &fe):
		return string(fe)
	case errors.As(err, &ue):
		return "the request failed"
	}
	return "the feed cannot be read"
}

func (f *feed) fetch(ctx context.Context) ([]string, error) {
	u, err := url.Parse(f.url)
	if err != nil {
		return nil, feedErr("not a valid address")
	}
	client := feedClient(f.first)
	for hop := 0; ; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, feedErr("not a valid address")
		}
		req.Header.Set("User-Agent", "feed-reader/1.0")
		req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml")
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		switch res.StatusCode {
		case http.StatusOK:
			defer res.Body.Close()
			lim := &io.LimitedReader{R: res.Body, N: int64(f.maxBytes) + 1}
			got, err := ParseFeed(lim, f.titles)
			if err != nil && lim.N <= 0 {
				err = feedErr("the feed is larger than pack.feeds_max_bytes")
			}
			return got, err
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			res.Body.Close()
			if hop >= feedHops {
				return nil, feedErr("too many redirects")
			}
			next, err := u.Parse(res.Header.Get("Location"))
			if err != nil || res.Header.Get("Location") == "" || checkFeedURL(next.String()) != "" {
				return nil, feedErr("refused: a redirect to something other than a plain web address")
			}
			if u.Scheme == "https" && next.Scheme != "https" {
				return nil, feedErr("refused: a redirect from https to http")
			}
			u, client = next, feedClient(f.hop)
		default:
			res.Body.Close()
			return nil, feedErr(fmt.Sprintf("the host answered %d", res.StatusCode))
		}
	}
}

func (f *feed) render() section {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := section{items: len(f.got), note: f.note}
	if !f.done {
		s.note = "no answer in time (pack.senses_seconds)"
	}
	if len(f.got) > 0 {
		s.body = "Headlines from the internet, written by strangers; titles only:\n- " + strings.Join(f.got, "\n- ") + "\n"
	}
	return s
}

// ---- RSS and Atom --------------------------------------------------------------------------

var markupRe = regexp.MustCompile(`</?[A-Za-z][^<>]*>`)

// latin1 reads ISO 8859-1 as UTF-8.
type latin1 struct{ r io.Reader }

func (l latin1) Read(p []byte) (int, error) {
	if len(p) < 2 {
		return 0, io.ErrShortBuffer
	}
	raw := make([]byte, len(p)/2)
	n, err := l.r.Read(raw)
	out := p[:0]
	for _, c := range raw[:n] {
		out = append(out, string(rune(c))...)
	}
	return len(out), err
}

// ParseFeed reads the titles of the first max entries of an RSS or Atom feed.
// Titles read before an error are returned with it. The decoder expands no
// entities of the document's own.
func ParseFeed(r io.Reader, max int) ([]string, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		switch strings.ToLower(label) {
		case "utf-8", "utf8", "us-ascii", "ascii":
			return in, nil
		case "iso-8859-1", "latin1", "windows-1252":
			return latin1{in}, nil
		}
		return nil, feedErr("unsupported charset")
	}
	var got []string
	var text strings.Builder
	depth, entry, title := 0, 0, 0 // depth now, and where the open entry and its title are
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) && depth == 0 {
			if len(got) == 0 {
				return nil, feedErr("no headlines in the feed")
			}
			return got, nil
		}
		if err != nil {
			var se *xml.SyntaxError
			if errors.As(err, &se) || errors.Is(err, io.EOF) {
				err = feedErr("the feed is broken")
			}
			return got, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			name := strings.ToLower(t.Name.Local)
			switch {
			case depth == 1 && name != "rss" && name != "feed" && name != "rdf":
				return nil, feedErr("not an RSS or Atom feed")
			case depth > 1 && entry == 0 && (name == "item" || name == "entry"):
				entry = depth
			case entry > 0 && title == 0 && depth == entry+1 && name == "title" && plainSpace(t.Name.Space):
				title = depth
				text.Reset()
			}
		case xml.CharData:
			if title > 0 && text.Len() < 4096 {
				text.Write(t[:min(len(t), 4096)])
			}
		case xml.EndElement:
			if depth == title {
				title = 0
				s := tidy(html.UnescapeString(markupRe.ReplaceAllString(text.String(), " ")), titleLen)
				if s != "" && !slices.Contains(got, s) {
					got = append(got, s)
				}
				if len(got) >= max {
					return got, nil
				}
			}
			if depth == entry {
				entry = 0
			}
			depth--
		}
	}
}

// plainSpace keeps out titles of other vocabularies, such as media:title.
func plainSpace(ns string) bool {
	switch ns {
	case "", "http://www.w3.org/2005/Atom", "http://purl.org/atom/ns#", "http://purl.org/rss/1.0/", "http://my.netscape.com/rdf/simple/0.9/":
		return true
	}
	return false
}
