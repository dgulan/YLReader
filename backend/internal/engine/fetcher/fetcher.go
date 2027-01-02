// Package fetcher 提供带 SSRF 防护、编码自动转换与幂等重试的 HTTP 抓取客户端，
// 是书源引擎唯一的出网通道。
package fetcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"golang.org/x/net/html/charset"
)

// 哨兵错误。
var (
	// ErrSSRFBlocked 表示目标地址命中内网/保留网段，已按 SSRF 策略阻断。
	ErrSSRFBlocked = errors.New("fetcher: request blocked by SSRF policy")
	// ErrBodyTooLarge 表示响应体超过 MaxBodyBytes 上限。
	ErrBodyTooLarge = errors.New("fetcher: response body exceeds limit")
	// ErrRedirectTooMany 表示重定向超过 MaxRedirects 跳数。
	ErrRedirectTooMany = errors.New("fetcher: too many redirects")
)

// 默认超时与上限。
const (
	DefaultConnectTimeout        = 5 * time.Second
	DefaultTLSHandshakeTimeout   = 5 * time.Second
	DefaultResponseHeaderTimeout = 8 * time.Second
	DefaultMaxBodyBytes          = 16 << 20 // 16 MiB
	DefaultMaxRedirects          = 5
	DefaultRetries               = 2
)

const (
	nat64WellKnown = "64:ff9b::/96"
	nat64LocalUse  = "64:ff9b:1::/48"
)

var nat64Prefixes = mustPrefixes(nat64WellKnown, nat64LocalUse)

// blockedCIDRs 是 netip 内置判定之外仍需显式阻断的保留/特殊网段。
var blockedCIDRs = mustPrefixes(
	"0.0.0.0/8",      // this network
	"100.64.0.0/10",  // CGNAT
	"198.18.0.0/15",   // benchmark
	"192.0.2.0/24",    // documentation (TEST-NET-1, RFC 5737)
	"198.51.100.0/24", // documentation (TEST-NET-2, RFC 5737)
	"203.0.113.0/24",  // documentation (TEST-NET-3, RFC 5737)
	"169.254.0.0/16",  // link-local IPv4（冗余但显式）
	"240.0.0.0/4",    // reserved / class E
	"::/96",          // deprecated IPv4-compatible addresses
	"fec0::/10",      // deprecated IPv6 site-local
	nat64WellKnown,
	nat64LocalUse,
	"2002::/16",     // 6to4
	"2001::/32",     // Teredo
	"2001:db8::/32", // documentation
)

// Config 定义抓取客户端参数。零值字段取默认值。
type Config struct {
	// DomainLimiter is shared across all outbound attempts, including redirects.
	// Production always supplies one; nil is allowed for isolated engine tests.
	DomainLimiter *DomainLimiter
	// OnBlockedRequest observes a request denied by the IP policy. The callback
	// must be safe to call concurrently.
	OnBlockedRequest      func(reason string)
	ConnectTimeout        time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	MaxBodyBytes          int64
	MaxRedirects          int
	Retries               int

	// 以下为测试钩子（同包测试可注入，外部包不可见）。
	resolveFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)
	dialFunc    func(ctx context.Context, network, addr string) (net.Conn, error)
	backoff     func(attempt int) time.Duration
}

// Response 是解码为 UTF-8 并限制大小后的响应。
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	// FinalURL 是实际完成请求的 URL（重定向后）。供上层做相对链接绝对化；
	// 无法从响应中取到时安全回退为本次 Fetch 的原始入参。
	FinalURL string
}

// Fetcher 是 SSRF 安全的 HTTP 客户端。
type Fetcher struct {
	cfg    Config
	client *http.Client
}

// New 构建 Fetcher，用默认值填充零值配置。
func New(cfg Config) *Fetcher {
	cfg = normalize(cfg)
	f := &Fetcher{cfg: cfg}
	f.client = &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialContext(ctx, network, addr, &f.cfg)
			},
			TLSHandshakeTimeout:   cfg.TLSHandshakeTimeout,
			ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
			// 响应头上限：恶意书源可发送超大 header 迫使客户端分配无界内存。
			// 控制消息限制为 64 KiB。
			MaxResponseHeaderBytes: 64 << 10,
			MaxIdleConns:           100,
			IdleConnTimeout:        90 * time.Second,
			// 不使用代理，确保 DialContext 的 SSRF 判定始终作用于目标地址。
			Proxy: nil,
		},
		CheckRedirect: f.checkRedirect,
	}
	if cfg.DomainLimiter != nil {
		f.client.Transport = &limitedTransport{base: f.client.Transport, limiter: cfg.DomainLimiter}
	}
	return f
}

func normalize(c Config) Config {
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = DefaultConnectTimeout
	}
	if c.TLSHandshakeTimeout <= 0 {
		c.TLSHandshakeTimeout = DefaultTLSHandshakeTimeout
	}
	if c.ResponseHeaderTimeout <= 0 {
		c.ResponseHeaderTimeout = DefaultResponseHeaderTimeout
	}
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if c.MaxRedirects <= 0 {
		c.MaxRedirects = DefaultMaxRedirects
	}
	if c.Retries <= 0 {
		c.Retries = DefaultRetries
	}
	if c.backoff == nil {
		c.backoff = defaultBackoff
	}
	return c
}

// IsBlockedIP rejects prohibited address classes and scoped destinations.
func IsBlockedIP(addr netip.Addr) bool {
	scoped := addr.Zone() != ""
	a := addr.WithZone("").Unmap()
	if !a.IsValid() {
		return true
	}
	if !a.IsGlobalUnicast() ||
		a.IsLoopback() ||
		a.IsPrivate() ||
		a.IsLinkLocalUnicast() ||
		a.IsLinkLocalMulticast() ||
		a.IsMulticast() ||
		a.IsUnspecified() {
		return true
	}
	for _, p := range blockedCIDRs {
		if p.Contains(a) {
			return true
		}
	}
	return scoped
}

// Get 发起一次 GET 请求并返回 UTF-8 解码后的响应。
func (f *Fetcher) Get(ctx context.Context, rawURL string, header http.Header) (*Response, error) {
	return f.Fetch(ctx, http.MethodGet, rawURL, header, nil)
}

// Fetch 发起请求，执行 SSRF 校验、重定向策略、幂等重试与编码转换。
func (f *Fetcher) Fetch(ctx context.Context, method, rawURL string, header http.Header, body io.Reader) (*Response, error) {
	reportAttempt, _ := ctx.Value(searchPolicyKey{}).(searchReporter)
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: parse url: %v", ErrUnsafeURL, err)
	}
	if err := validateTarget(u); err != nil {
		return nil, err
	}
	prototype, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid request", ErrUnsafeURL)
	}

	attempts := f.cfg.Retries + 1
	if !isIdempotent(method) || (body != nil && prototype.GetBody == nil) {
		attempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		var measured *attemptTiming
		if reportAttempt != nil {
			measured = &attemptTiming{data: SearchFetchAttempt{Number: attempt + 1}, start: time.Now()}
		}
		report := func(result error) {
			if measured != nil {
				reportAttempt(measured.finish(result))
			}
		}
		if attempt > 0 {
			delay := f.cfg.backoff(attempt)
			wait := time.Now()
			err := sleepBackoff(ctx, delay)
			if measured != nil {
				measured.data.BackoffUS = time.Since(wait).Microseconds()
			}
			if err != nil {
				report(err)
				return nil, err
			}
		}
		attemptBody := prototype.Body
		if attempt > 0 && prototype.GetBody != nil {
			replayed, err := prototype.GetBody()
			if err != nil {
				return nil, fmt.Errorf("%w: request body unavailable", ErrUpstreamError)
			}
			attemptBody = replayed
		}
		httpCtx := ctx
		if measured != nil {
			httpCtx = measured.attach(ctx)
			measured.data.Started = true
		}
		req := prototype.Clone(httpCtx)
		req.Body = attemptBody
		resp, err := f.do(req, header)
		if err != nil {
			report(err)
			lastErr = err
			if !isRetryableErr(err) {
				if observe := f.cfg.OnBlockedRequest; observe != nil {
					var blocked *blockedRequestError
					if errors.As(err, &blocked) {
						observe(blocked.reason)
					}
				}
				return nil, err
			}
			continue
		}
		if measured != nil {
			measured.data.Status = resp.StatusCode
		}
		if resp.StatusCode < 500 {
			if challengeHeader(resp.Header) {
				resp.Body.Close()
				report(ErrChallengeRequired)
				return nil, ErrChallengeRequired
			}
			decoded, err := f.decodeWithContext(httpCtx, resp, rawURL)
			if err == nil && challengeResponse(decoded.StatusCode, decoded.Header, decoded.Body) {
				report(ErrChallengeRequired)
				return nil, ErrChallengeRequired
			}
			report(err)
			return decoded, err
		}
		// 5xx：幂等请求重试。
		lastErr = &HTTPStatusError{StatusCode: resp.StatusCode}
		if challengeHeader(resp.Header) {
			resp.Body.Close()
			report(ErrChallengeRequired)
			return nil, ErrChallengeRequired
		}
		limit := min(f.cfg.MaxBodyBytes, challengeInspectionLimit)
		mode, _ := ctx.Value(responseModeKey{}).(responseMode)
		if mode.binaryLimit > 0 {
			limit = min(limit, mode.binaryLimit)
		}
		prefix, readErr := readSearchResponse(httpCtx, resp.Body, limit, false)
		resp.Body.Close()
		if errors.Is(readErr, ErrResponseBudget) {
			report(readErr)
			return nil, readErr
		}
		if challengeResponse(resp.StatusCode, resp.Header, prefix) {
			report(ErrChallengeRequired)
			return nil, ErrChallengeRequired
		}
		report(lastErr)
	}
	// 两个重试耗尽出口（5xx 与网络/TLS）统一包装 ErrUpstreamError，
	// 供上层 errors.Is 精确映射为 502 source_request_failed。
	return nil, fmt.Errorf("%w: %w", ErrUpstreamError, lastErr)
}

func (f *Fetcher) do(req *http.Request, header http.Header) (*http.Response, error) {
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := f.client.Do(req)
	if err == nil || errors.Is(req.Context().Err(), context.Canceled) ||
		errors.Is(err, ErrSSRFBlocked) || errors.Is(err, ErrUnsafeURL) || errors.Is(err, ErrRedirectTooMany) ||
		errors.Is(err, ErrBodyTooLarge) || errors.Is(err, ErrResponseBudget) || errors.Is(err, ErrChallengeRequired) ||
		errors.Is(err, ErrRateLimit) || errors.Is(err, ErrUpstreamError) {
		return resp, err
	}
	return resp, fmt.Errorf("%w: %w", ErrUpstreamError, err)
}

// validateTarget 校验目标 URL 的形态安全：scheme 仅 http/https、禁止
// userinfo（user:pass@）、端口必须在 1..65535。非法时返回包装后的 ErrUnsafeURL。
func validateTarget(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: unsupported scheme %q", ErrUnsafeURL, u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo is not allowed", ErrUnsafeURL)
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%w: invalid port %q", ErrUnsafeURL, p)
		}
	}
	return validateTargetScope(u)
}

func validateTargetScope(u *url.URL) error {
	ip, err := netip.ParseAddr(u.Hostname())
	if err == nil && ip.Zone() != "" {
		return fmt.Errorf("%w: scoped address is not allowed", ErrUnsafeURL)
	}
	return nil
}

type responseModeKey struct{}
type responseMode struct {
	charset     string
	binaryLimit int64
}

func WithResponseCharset(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, responseModeKey{}, responseMode{charset: name})
}

func (f *Fetcher) GetImage(ctx context.Context, rawURL string, header http.Header, limit int64) (*Response, error) {
	if limit <= 0 {
		return nil, ErrBodyTooLarge
	}
	ctx = context.WithValue(ctx, responseModeKey{}, responseMode{binaryLimit: limit})
	return f.Get(ctx, rawURL, header)
}

func (f *Fetcher) decode(resp *http.Response, rawURL string) (*Response, error) {
	return f.decodeWithContext(context.Background(), resp, rawURL)
}

func (f *Fetcher) decodeWithContext(ctx context.Context, resp *http.Response, rawURL string) (*Response, error) {
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	mode, _ := ctx.Value(responseModeKey{}).(responseMode)
	limit := f.cfg.MaxBodyBytes
	if mode.binaryLimit > 0 {
		limit = min(limit, mode.binaryLimit)
	}
	raw, err := readSearchResponse(ctx, resp.Body, limit, true)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstreamError, err)
	}
	if int64(len(raw)) > limit {
		return nil, ErrBodyTooLarge
	}
	data := raw
	if mode.binaryLimit == 0 {
		detected, name, certain := charset.DetermineEncoding(raw, ct)
		if !certain && !htmlCharsetDeclared(raw, detected) {
			hint := strings.ToLower(strings.TrimSpace(mode.charset))
			switch hint {
			case "gb18030":
				detected = simplifiedchinese.GB18030
			case "gbk", "gb2312":
				detected = simplifiedchinese.GBK
			case "utf-8", "utf8":
				detected, _ = charset.Lookup("utf-8")
			default:
				var explicit encoding.Encoding
				if hint != "" {
					explicit, _ = charset.Lookup(hint)
				}
				if explicit != nil {
					detected = explicit
				} else if name == "windows-1252" {
					if utf8.Valid(raw) {
						detected = encoding.Nop
					} else {
						detected = simplifiedchinese.GB18030
					}
				}
			}
		}
		r := transform.NewReader(bytes.NewReader(raw), detected.NewDecoder())
		data, err = readBudgetedResponse(ctx, r, limit, true)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrUpstreamError, err)
		}
		if int64(len(data)) > limit {
			return nil, ErrBodyTooLarge
		}
	}
	// 防御性回填 FinalURL：优先取响应携带的请求 URL（重定向后的最终地址），
	// 任一环节为 nil 时安全回退为本次 Fetch 的原始入参，严禁裸调 panic。
	finalURL := rawURL
	if resp != nil && resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return &Response{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		Body:       data,
		FinalURL:   finalURL,
	}, nil
}

// htmlCharsetDeclared distinguishes an actual HTML meta declaration from the
// UTF-8 and Windows-1252 guesses made by charset.DetermineEncoding.
func htmlCharsetDeclared(raw []byte, detected encoding.Encoding) bool {
	if detected != encoding.Nop {
		// An explicit Windows-1252 meta uses the HTML decoder wrapper.
		return detected != charmap.Windows1252
	}
	// A UTF-16 meta is treated as UTF-8 by the HTML prescan and also returns
	// encoding.Nop. Suppress the UTF-8 guess while retaining ASCII markup,
	// encoding labels, and the original byte boundary of the prescan.
	const sniffLimit = 1024
	peek := raw[:min(len(raw), sniffLimit)]
	var ascii [sniffLimit]byte
	for i, b := range peek {
		if b >= utf8.RuneSelf {
			b = '?'
		}
		ascii[i] = b
	}
	meta, _, _ := charset.DetermineEncoding(ascii[:len(peek)], "")
	return meta != charmap.Windows1252
}

// checkRedirect validates the destination and enforces the metadata origin on every hop.
func (f *Fetcher) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > f.cfg.MaxRedirects {
		return fmt.Errorf("%w: more than %d redirects", ErrRedirectTooMany, f.cfg.MaxRedirects)
	}
	if err := validateTarget(req.URL); err != nil {
		return err
	}
	if !redirectMetadataAllowed(req.URL, via) {
		RemoveUnscopedMetadata(req.Header)
	}
	return nil
}

// dialContext 解析目标全部 IP，过滤被阻断的地址，对剩余 IP 依次拨号，任一成功即返回。
// 若 host 已是 IP 字面量，则跳过 DNS 解析，直接校验并拨号（architecture.md §3.5.2 第 1 步）。
func dialContext(ctx context.Context, network, addr string, cfg *Config) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	dial := cfg.dialFunc
	if dial == nil {
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			d := net.Dialer{Timeout: cfg.ConnectTimeout}
			return d.DialContext(ctx, network, addr)
		}
	}

	// 第 1 步：host 已是 IP 字面量时，直接 IsBlockedIP 校验并拨号，无需 DNS 解析。
	if ip, perr := netip.ParseAddr(host); perr == nil {
		if IsBlockedIP(ip) {
			return nil, &blockedRequestError{
				error:  fmt.Errorf("%w: %s", ErrSSRFBlocked, ip),
				reason: ssrfBlockReason(ip),
			}
		}
		return measuredDial(ctx, dial, network, net.JoinHostPort(ip.Unmap().String(), port))
	}

	resolve := cfg.resolveFunc
	if resolve == nil {
		resolve = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, network, host)
		}
	}
	ips, err := measuredResolve(ctx, resolve, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("fetcher: no addresses resolved for %q", host)
	}

	var dialErrs []error
	attempted := 0
	blockReason := ""
	for _, ip := range ips {
		if IsBlockedIP(ip) {
			reason := ssrfBlockReason(ip)
			switch {
			case blockReason == "":
				blockReason = reason
			case blockReason != reason:
				blockReason = "other"
			}
			continue
		}
		attempted++
		target := ip.Unmap()
		conn, err := measuredDial(ctx, dial, network, net.JoinHostPort(target.String(), port))
		if err == nil {
			return conn, nil
		}
		dialErrs = append(dialErrs, err)
	}
	if attempted == 0 {
		return nil, &blockedRequestError{
			error:  fmt.Errorf("%w: all resolved addresses for %q are blocked", ErrSSRFBlocked, host),
			reason: blockReason,
		}
	}
	return nil, fmt.Errorf("fetcher: dial %q: %w", host, errors.Join(dialErrs...))
}

// ssrfBlockReason labels an already-denied address without changing the policy.
func ssrfBlockReason(ip netip.Addr) string {
	switch {
	case ip.Is4In6():
		return "mapped"
	case ip.IsLoopback():
		return "loopback"
	case ip.IsPrivate():
		return "private"
	case nat64Prefixes[0].Contains(ip) || nat64Prefixes[1].Contains(ip):
		return "nat64"
	default:
		return "other"
	}
}

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(ss))
	for _, s := range ss {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func isIdempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete, http.MethodTrace:
		return true
	}
	return false
}

func isRetryableErr(err error) bool {
	if errors.Is(err, ErrRateLimit) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrSSRFBlocked) ||
		errors.Is(err, ErrUnsafeURL) ||
		errors.Is(err, ErrRedirectTooMany) ||
		errors.Is(err, ErrBodyTooLarge) {
		return false
	}
	return true
}

func sleepBackoff(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// defaultBackoff：第 1 次重试 200ms、第 2 次 600ms，附带 ±10% 抖动。
func defaultBackoff(attempt int) time.Duration {
	var base time.Duration
	switch attempt {
	case 1:
		base = 200 * time.Millisecond
	default:
		base = 600 * time.Millisecond
	}
	jitter := time.Duration(rand.Int63n(int64(base / 10)))
	return base + jitter
}
