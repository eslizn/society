package gojascript

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/dop251/goja"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/script"
)

const (
	defaultHTTPTimeout      = 10 * time.Second
	defaultMaxHTTPBodyBytes = 2 << 20 // 2 MiB
	maxHTTPRedirects        = 5
)

// safeDialerControl enforces SSRF IP blocking on the actual resolved socket IP
// immediately prior to connect(2), preventing direct private IP access and DNS
// rebinding attacks.
func safeDialerControl(_ string, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return domain.WrapError(domain.ErrSSRFBlocked, fmt.Sprintf("invalid dial address %q", address))
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return domain.WrapError(domain.ErrSSRFBlocked, fmt.Sprintf("invalid resolved IP %q", host))
	}
	if script.IsBlockedSSRFIP(ip) {
		return domain.WrapError(
			domain.ErrSSRFBlocked,
			fmt.Sprintf("resolved IP %s is blocked by SSRF policy", ip),
			domain.WithDetail("ip", ip.String()),
		)
	}
	return nil
}

// newSafeHTTPTransport builds an http.Transport with Proxy explicitly disabled
// (zero environment variable reads) and SSRF IP blocking on resolved DNS IPs.
func newSafeHTTPTransport(timeout time.Duration) *http.Transport {
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
		Control:   safeDialerControl,
	}
	return &http.Transport{
		Proxy:                 nil, // Explicitly disable http.ProxyFromEnvironment (Iron Rule 2).
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   min(timeout, 10*time.Second),
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

type httpFetchOptions struct {
	Method    string
	Headers   map[string]string
	Body      []byte
	TimeoutMS int64
}

type httpFetchResponse struct {
	Status     int
	StatusText string
	OK         bool
	Headers    map[string]string
	Body       string
}

// validateHTTPURL enforces http/https scheme, allowed_hosts allowlist, and
// literal IP SSRF checks before issuing a request (and on every redirect).
func validateHTTPURL(rawURL string, allowedHosts []string, allowPrivateIP bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid HTTP URL %q", rawURL))
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, domain.WrapError(
			domain.ErrSSRFBlocked,
			fmt.Sprintf("disallowed URL scheme %q; only http and https are permitted", u.Scheme),
		)
	}
	if u.Host == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("invalid HTTP URL %q: missing host", rawURL))
	}
	hostname := u.Hostname()
	if !script.MatchAllowedHost(hostname, allowedHosts) {
		return nil, domain.WrapError(
			domain.ErrSSRFBlocked,
			fmt.Sprintf("host %q is not in plugin allowed_hosts allowlist", hostname),
			domain.WithDetail("host", hostname),
		)
	}
	if !allowPrivateIP {
		if ip, parseErr := netip.ParseAddr(hostname); parseErr == nil && script.IsBlockedSSRFIP(ip) {
			return nil, domain.WrapError(
				domain.ErrSSRFBlocked,
				fmt.Sprintf("host IP %s is blocked by SSRF policy", ip),
				domain.WithDetail("ip", ip.String()),
			)
		}
	}
	return u, nil
}

// executeSafeHTTP performs a bounded, allowlisted, SSRF-protected HTTP request.
func (r *Runtime) executeSafeHTTP(
	ctx context.Context,
	rawURL string,
	opts httpFetchOptions,
	allowedHosts []string,
) (httpFetchResponse, error) {
	u, err := validateHTTPURL(rawURL, allowedHosts, r.allowPrivateHTTP)
	if err != nil {
		return httpFetchResponse{}, err
	}

	timeout := r.httpTimeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	if opts.TimeoutMS > 0 {
		reqTimeout := time.Duration(opts.TimeoutMS) * time.Millisecond
		if reqTimeout < timeout {
			timeout = reqTimeout
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = http.MethodGet
	}

	var bodyReader io.Reader
	if len(opts.Body) > 0 {
		bodyReader = bytes.NewReader(opts.Body)
	}

	req, err := http.NewRequestWithContext(reqCtx, method, u.String(), bodyReader)
	if err != nil {
		return httpFetchResponse{}, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("build HTTP request: %v", err))
	}
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}

	transport := r.httpTransport
	if transport == nil {
		transport = r.defaultTransport
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if len(via) >= maxHTTPRedirects {
				return domain.WrapError(domain.ErrSSRFBlocked, "too many HTTP redirects")
			}
			if _, verr := validateHTTPURL(nextReq.URL.String(), allowedHosts, r.allowPrivateHTTP); verr != nil {
				return verr
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, domain.ErrSSRFBlocked) {
			return httpFetchResponse{}, err
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return httpFetchResponse{}, err
		}
		return httpFetchResponse{}, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("http.fetch failed: %v", err))
	}
	defer resp.Body.Close()

	maxBody := r.maxHTTPBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxHTTPBodyBytes
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return httpFetchResponse{}, domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("read HTTP response: %v", err))
	}
	if int64(len(bodyBytes)) > maxBody {
		return httpFetchResponse{}, domain.WrapError(
			domain.ErrPayloadTooLarge,
			fmt.Sprintf("HTTP response body exceeded max limit of %d bytes", maxBody),
			domain.WithDetail("max_bytes", maxBody),
		)
	}

	headers := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headers[strings.ToLower(k)] = strings.Join(vals, ", ")
		}
	}

	return httpFetchResponse{
		Status:     resp.StatusCode,
		StatusText: resp.Status,
		OK:         resp.StatusCode >= 200 && resp.StatusCode < 300,
		Headers:    headers,
		Body:       string(bodyBytes),
	}, nil
}

// buildHTTPObject constructs the JS ctx.http object enforcing permissions,
// TestScope / Waterfall restrictions, SSRF IP blocking, and allowed_hosts.
func (r *Runtime) buildHTTPObject(
	vm *goja.Runtime,
	perms []domain.PluginPermission,
	allowedHosts []string,
	getCtx func() context.Context,
	isBlockedMode func() error,
) *goja.Object {
	httpObj := vm.NewObject()
	_ = httpObj.Set("fetch", func(call goja.FunctionCall) goja.Value {
		if err := requirePerm(perms, domain.PluginPermissionHTTPOutbound); err != nil {
			throwGoError(vm, err)
		}
		if isBlockedMode != nil {
			if err := isBlockedMode(); err != nil {
				throwGoError(vm, err)
			}
		}
		if len(call.Arguments) < 1 || goja.IsUndefined(call.Argument(0)) || goja.IsNull(call.Argument(0)) {
			throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, "ctx.http.fetch(url, opts) requires a url argument"))
		}
		rawURL := call.Argument(0).String()

		var opts httpFetchOptions
		opts.Headers = make(map[string]string)
		if len(call.Arguments) >= 2 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
			if m, ok := call.Argument(1).Export().(map[string]any); ok {
				if method, ok := m["method"].(string); ok {
					opts.Method = method
				}
				if hdrs, ok := m["headers"].(map[string]any); ok {
					for k, v := range hdrs {
						opts.Headers[k] = fmt.Sprint(v)
					}
				}
				if bodyVal, exists := m["body"]; exists && bodyVal != nil {
					switch bv := bodyVal.(type) {
					case string:
						opts.Body = []byte(bv)
					default:
						raw, merr := json.Marshal(bv)
						if merr != nil {
							throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("encode http.fetch body: %v", merr)))
						}
						opts.Body = raw
						hasCT := false
						for k := range opts.Headers {
							if strings.EqualFold(k, "Content-Type") {
								hasCT = true
								break
							}
						}
						if !hasCT {
							opts.Headers["Content-Type"] = "application/json"
						}
					}
				}
				if tms, ok := toInt64(m["timeout_ms"]); ok && tms > 0 {
					opts.TimeoutMS = tms
				}
			}
		}

		ctx := context.Background()
		if getCtx != nil {
			if c := getCtx(); c != nil {
				ctx = c
			}
		}

		res, err := r.executeSafeHTTP(ctx, rawURL, opts, allowedHosts)
		if err != nil {
			throwGoError(vm, err)
		}

		respObj := vm.NewObject()
		_ = respObj.Set("status", res.Status)
		_ = respObj.Set("status_text", res.StatusText)
		_ = respObj.Set("ok", res.OK)
		_ = respObj.Set("headers", res.Headers)
		_ = respObj.Set("body", res.Body)
		_ = respObj.Set("text", res.Body)
		_ = respObj.Set("json", func(goja.FunctionCall) goja.Value {
			var parsed any
			if jerr := json.Unmarshal([]byte(res.Body), &parsed); jerr != nil {
				throwGoError(vm, domain.WrapError(domain.ErrInvalidArgument, fmt.Sprintf("decode response JSON: %v", jerr)))
			}
			return vm.ToValue(parsed)
		})
		return respObj
	})
	return httpObj
}
