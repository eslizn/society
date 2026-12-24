package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/argos-io/argos/core/client"
	"github.com/argos-io/argos/core/message"
	connectcodec "github.com/argos-io/argos/plugin/codec/connect"
	protocodec "github.com/argos-io/argos/plugin/codec/proto"
	httptransport "github.com/argos-io/argos/plugin/transport/http"
)

// CallOptions configures a dynamic ConnectRPC Unary invocation.
type CallOptions struct {
	Endpoint   string
	APIKey     string
	FullMethod string
	BodyJSON   string
	Timeout    time.Duration
}

// InvokeUnaryConnect dynamically invokes any ConnectRPC Unary method via Argos
// core/client + protocodec.NewConnectProtocol(json) + httptransport and returns
// the formatted JSON response payload.
func InvokeUnaryConnect(ctx context.Context, opts CallOptions) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	service, method, err := splitServiceMethod(opts.FullMethod)
	if err != nil {
		return nil, err
	}

	targetHost, scheme, err := parseCallEndpoint(opts.Endpoint)
	if err != nil {
		return nil, err
	}

	rawBody := strings.TrimSpace(opts.BodyJSON)
	if rawBody == "" {
		rawBody = "{}"
	}
	if !json.Valid([]byte(rawBody)) {
		return nil, fmt.Errorf("request body is not valid JSON")
	}

	var trOpts []httptransport.ClientOption
	if scheme == "https" {
		trOpts = append(trOpts, httptransport.WithClientTLS(&tls.Config{MinVersion: tls.VersionTLS12}))
	}
	tr := httptransport.NewClientTransport(trOpts...)

	cli := client.New(
		client.WithTarget(targetHost),
		client.WithTransport(tr),
		client.WithProtocol(protocodec.NewConnectProtocol(connectcodec.WithCodecName("json"))),
	)
	defer func() { _ = cli.Close(context.Background()) }()

	meta := make(message.Metadata)
	if key := strings.TrimSpace(opts.APIKey); key != "" {
		meta.Set("authorization", "Bearer "+key)
	}

	reqRaw := json.RawMessage(rawBody)
	respRaw, err := client.Call[json.RawMessage, json.RawMessage](
		callCtx,
		cli,
		service,
		method,
		&reqRaw,
		client.WithMeta(meta),
	)
	if err != nil {
		return nil, err
	}
	if respRaw == nil || len(*respRaw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, *respRaw, "", "  "); err != nil {
		return *respRaw, nil
	}
	return json.RawMessage(pretty.Bytes()), nil
}

func splitServiceMethod(raw string) (service, method string, err error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "/")
	service, method, ok := strings.Cut(trimmed, "/")
	service = strings.TrimSpace(service)
	method = strings.TrimSpace(method)
	if !ok || service == "" || method == "" || strings.Contains(method, "/") {
		return "", "", fmt.Errorf("invalid RPC method %q (expected Service/Method, e.g. society.v1.ProviderService/ListProviders)", raw)
	}
	return service, method, nil
}

func parseCallEndpoint(raw string) (host, scheme string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = "http://127.0.0.1:8080"
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", "", fmt.Errorf("invalid endpoint %q", raw)
	}
	scheme = strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", fmt.Errorf("unsupported endpoint scheme %q (expected http or https)", u.Scheme)
	}
	return u.Host, scheme, nil
}
