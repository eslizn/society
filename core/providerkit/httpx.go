package providerkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/society/core/domain"
)

// DefaultMaxErrorBodyBytes limits upstream error body reads.
const DefaultMaxErrorBodyBytes = 64 << 10

// NewHTTPClient returns a pure-Go *http.Client with Proxy: nil (zero ambient env reads).
func NewHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
	}
}

// NewSafeHTTPClient returns a Proxy: nil *http.Client whose DialContext blocks
// loopback, private, link-local, and multicast IP ranges to mitigate SSRF when
// fetching arbitrary remote media URLs.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return domain.WrapError(domain.ErrInvalidArgument, "too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return domain.WrapError(domain.ErrInvalidArgument, "unsupported redirect scheme")
			}
			return nil
		},
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
				for _, ip := range ips {
					if isDisallowedIP(ip) {
						return nil, domain.WrapError(domain.ErrPermissionDenied, "remote URL resolves to a blocked IP range")
					}
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
			},
			MaxIdleConns:        16,
			IdleConnTimeout:     60 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		},
	}
}

func isDisallowedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

// ReadBounded reads up to limit bytes from r, returning ErrPayloadTooLarge if exceeded.
func ReadBounded(r io.Reader, limit int64) ([]byte, error) {
	if r == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = DefaultMaxErrorBodyBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, MapTransportError(err)
	}
	if int64(len(data)) > limit {
		return nil, domain.WrapError(domain.ErrPayloadTooLarge, fmt.Sprintf("response body exceeds %d bytes", limit))
	}
	return data, nil
}

// FetchSafeURL downloads rawURL with bounded size and content metadata.
// If client is nil, NewSafeHTTPClient is used (blocking private/loopback IPs).
func FetchSafeURL(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, domain.BlobMeta, error) {
	data, meta, _, err := FetchSafeURLWithHeaders(ctx, client, rawURL, maxBytes, nil)
	return data, meta, err
}

// FetchSafeURLWithHeaders downloads rawURL with bounded size, content metadata,
// and final URL after redirects, forwarding non-credential headers (skipping
// Cookie, Authorization, and Proxy-Authorization). If client is nil,
// NewSafeHTTPClient is used (blocking private/loopback IPs).
func FetchSafeURLWithHeaders(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, headers http.Header) ([]byte, domain.BlobMeta, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, domain.BlobMeta{}, "", domain.WrapError(domain.ErrInvalidArgument, "remote_url must be an absolute http(s) URL")
	}
	if client == nil {
		client = NewSafeHTTPClient(30 * time.Second)
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, domain.BlobMeta{}, "", domain.WrapError(domain.ErrInvalidArgument, "invalid remote_url")
	}
	for k, vals := range headers {
		ck := http.CanonicalHeaderKey(k)
		if ck == "Cookie" || ck == "Authorization" || ck == "Proxy-Authorization" {
			continue
		}
		for _, v := range vals {
			req.Header.Add(ck, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, domain.BlobMeta{}, "", MapTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	finalURL := u.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, DefaultMaxErrorBodyBytes))
		return nil, domain.BlobMeta{}, finalURL, MapHTTPError(resp.StatusCode, resp.Header.Get("Retry-After"), body, nil)
	}
	data, err := ReadBounded(resp.Body, maxBytes)
	if err != nil {
		return nil, domain.BlobMeta{}, finalURL, err
	}
	meta := domain.BlobMeta{
		MimeType:  resp.Header.Get("Content-Type"),
		SizeBytes: int64(len(data)),
	}
	return data, meta, finalURL, nil
}

// ParseRetryAfter parses an integer seconds Retry-After header (clamped to >= 0).
func ParseRetryAfter(header string) time.Duration {
	s := strings.TrimSpace(header)
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(s); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// MapTransportError translates HTTP/network/context errors into domain sentinels,
// preserving context.Canceled and context.DeadlineExceeded accurately.
func MapTransportError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if _, ok := domain.AsDomainError(err); ok {
		return err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return domain.WrapError(domain.ErrUpstreamTemporary, "upstream request timed out", domain.WithRetryable(true, time.Second))
	}
	return domain.WrapError(domain.ErrUpstreamTemporary, "upstream transport error", domain.WithRetryable(true, time.Second))
}

// MapHTTPError maps HTTP status codes and optional platform-specific JSON error
// code decoders to core/domain sentinel errors without leaking raw HTML/secrets.
func MapHTTPError(status int, retryAfterHeader string, body []byte, codeMapper func([]byte) (error, string, bool)) error {
	if codeMapper != nil {
		if sentinel, msg, ok := codeMapper(body); ok && sentinel != nil {
			retryAfter := ParseRetryAfter(retryAfterHeader)
			retryable := sentinel == domain.ErrRateLimited || sentinel == domain.ErrUpstreamTemporary
			return domain.WrapError(sentinel, msg, domain.WithRetryable(retryable, retryAfter), domain.WithDetail("http_status", status))
		}
	}
	retryAfter := ParseRetryAfter(retryAfterHeader)
	switch {
	case status == http.StatusBadRequest, status == http.StatusUnprocessableEntity:
		return domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("upstream rejected request (HTTP %d)", status), domain.WithDetail("http_status", status))
	case status == http.StatusUnauthorized:
		return domain.WrapError(domain.ErrAuthRequired, fmt.Sprintf("upstream authentication required (HTTP %d)", status), domain.WithDetail("http_status", status))
	case status == http.StatusForbidden:
		return domain.WrapError(domain.ErrPermissionDenied, fmt.Sprintf("upstream permission denied (HTTP %d)", status), domain.WithDetail("http_status", status))
	case status == http.StatusNotFound:
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("upstream resource not found (HTTP %d)", status), domain.WithDetail("http_status", status))
	case status == http.StatusConflict:
		return domain.WrapError(domain.ErrAlreadyExists, fmt.Sprintf("upstream conflict (HTTP %d)", status), domain.WithDetail("http_status", status))
	case status == http.StatusRequestEntityTooLarge:
		return domain.WrapError(domain.ErrPayloadTooLarge, fmt.Sprintf("upstream payload too large (HTTP %d)", status), domain.WithDetail("http_status", status))
	case status == http.StatusTooManyRequests:
		if retryAfter == 0 {
			retryAfter = 5 * time.Second
		}
		return domain.WrapError(domain.ErrRateLimited, "upstream rate limited (HTTP 429)", domain.WithRetryable(true, retryAfter), domain.WithDetail("http_status", status))
	case status >= 500:
		if retryAfter == 0 {
			retryAfter = time.Second
		}
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("upstream server error (HTTP %d)", status), domain.WithRetryable(true, retryAfter), domain.WithDetail("http_status", status))
	default:
		return domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("unexpected upstream HTTP %d", status), domain.WithDetail("http_status", status))
	}
}
