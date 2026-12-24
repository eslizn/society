package connectrpc

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	stderrors "errors"
	"slices"
	"strings"
	"time"

	argoserr "github.com/argos-io/argos/core/errors"
	"github.com/argos-io/argos/core/message"
	"github.com/argos-io/argos/core/pipeline"
	argossec "github.com/argos-io/argos/core/security"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/storage"
)

// StaticAPIKey configures an in-memory API key accepted by the auth interceptor.
type StaticAPIKey struct {
	KeyID  string
	Name   string
	Token  string
	Scopes []string
}

// AuthConfig configures optional API key authentication for ConnectRPC endpoints.
// When RequireAuth is false and no static or stored active API keys exist, the
// interceptor operates in open mode and injects an anonymous identity.
type AuthConfig struct {
	Store       storage.APIKeyStore
	StaticKeys  []StaticAPIKey
	RequireAuth bool
	Now         func() time.Time
	SkipMethods map[string]bool
}

// HashAPIKey computes the lowercase SHA-256 hex digest of rawToken matching
// storage.APIKeyRecord.KeyHash.
func HashAPIKey(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

type hashedStaticKey struct {
	keyID   string
	name    string
	hashHex string
	scopes  []string
}

type apiKeyAuthenticator struct {
	store       storage.APIKeyStore
	staticKeys  []hashedStaticKey
	requireAuth bool
	now         func() time.Time
	skipMethods map[string]bool
}

func newAPIKeyAuthenticator(cfg AuthConfig) *apiKeyAuthenticator {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	static := make([]hashedStaticKey, 0, len(cfg.StaticKeys))
	for _, k := range cfg.StaticKeys {
		tok := strings.TrimSpace(k.Token)
		if tok == "" {
			continue
		}
		id := k.KeyID
		if id == "" {
			id = k.Name
		}
		if id == "" {
			id = "static"
		}
		static = append(static, hashedStaticKey{
			keyID:   id,
			name:    k.Name,
			hashHex: HashAPIKey(tok),
			scopes:  slices.Clone(k.Scopes),
		})
	}
	skip := make(map[string]bool, len(cfg.SkipMethods))
	for m, v := range cfg.SkipMethods {
		if v {
			skip[strings.TrimPrefix(m, "/")] = true
		}
	}
	return &apiKeyAuthenticator{
		store:       cfg.Store,
		staticKeys:  static,
		requireAuth: cfg.RequireAuth,
		now:         nowFn,
		skipMethods: skip,
	}
}

// NewAuthInterceptor constructs an Argos pipeline.Interceptor authenticating
// Unary and Streaming RPCs with API keys from Authorization / X-API-Key headers
// and injecting *argossec.Identity into the handler context.
func NewAuthInterceptor(cfg AuthConfig) pipeline.Interceptor {
	auth := newAPIKeyAuthenticator(cfg)
	return pipeline.FuncInterceptor{
		Unary: func(next pipeline.Handler) pipeline.Handler {
			return func(ctx context.Context, req *message.Envelope) (*message.Envelope, error) {
				if req != nil && auth.shouldSkip(req.FullMethod()) {
					return next(ctx, req)
				}
				var meta message.Metadata
				if req != nil {
					meta = req.Meta
				}
				id, err := auth.authenticate(ctx, meta)
				if err != nil {
					return nil, err
				}
				return next(argossec.WithIdentity(ctx, id), req)
			}
		},
		Stream: func(next pipeline.StreamHandler) pipeline.StreamHandler {
			return func(ctx context.Context, s pipeline.Stream) error {
				if ci, ok := pipeline.CallInfoFromContext(ctx); ok {
					if auth.shouldSkip(ci.Service + "/" + ci.Method) {
						return next(ctx, s)
					}
				}
				var meta message.Metadata
				if s != nil {
					meta = s.Meta()
				}
				id, err := auth.authenticate(ctx, meta)
				if err != nil {
					return err
				}
				ctx = argossec.WithIdentity(ctx, id)
				if s != nil {
					s = pipeline.WithStreamContext(s, ctx)
				}
				return next(ctx, s)
			}
		},
	}
}

// AuthFilterSpec returns an Argos pipeline.FilterSpec for API key authentication.
func AuthFilterSpec(cfg AuthConfig) pipeline.FilterSpec {
	return pipeline.FilterSpec{
		Name:        "society-api-key-auth",
		Plugin:      "society/rpc/connect",
		Priority:    pipeline.PriorityAuthN,
		Stages:      []pipeline.Stage{pipeline.StageServer},
		Interceptor: NewAuthInterceptor(cfg),
	}
}

func (a *apiKeyAuthenticator) shouldSkip(fullMethod string) bool {
	if len(a.skipMethods) == 0 {
		return false
	}
	return a.skipMethods[strings.TrimPrefix(fullMethod, "/")]
}

func (a *apiKeyAuthenticator) authenticate(ctx context.Context, meta message.Metadata) (*argossec.Identity, error) {
	token := extractAPIKey(meta)
	if token == "" {
		open, err := a.isOpenMode(ctx)
		if err != nil {
			return nil, argoserr.Wrap(argoserr.CodeInternal, "failed to verify API key configuration", err)
		}
		if open {
			return &argossec.Identity{
				Subject: "anonymous",
				Type:    argossec.PrincipalAnonymous,
			}, nil
		}
		rem := "Provide a valid API key via Authorization: Bearer <key> or X-API-Key header"
		return nil, argoserr.New(argoserr.CodeUnauthenticated, "missing API key").
			WithDomain(argoserr.DomainFramework).
			WithRemediation(rem).
			WithDetails(buildErrorInfoDetail("ErrPermissionDenied", rem, false, 0, nil))
	}

	digest := HashAPIKey(token)
	digestBytes := []byte(digest)

	// Constant-time scan across all static keys without early-return timing leak.
	matchedIdx := -1
	for i := range a.staticKeys {
		if subtle.ConstantTimeCompare(digestBytes, []byte(a.staticKeys[i].hashHex)) == 1 {
			matchedIdx = i
		}
	}
	if matchedIdx >= 0 {
		sk := a.staticKeys[matchedIdx]
		return &argossec.Identity{
			Subject: sk.keyID,
			Type:    argossec.PrincipalService,
			Scopes:  slices.Clone(sk.scopes),
			Claims: map[string]any{
				"auth_source": "static_api_key",
				"name":        sk.name,
			},
		}, nil
	}

	if a.store != nil {
		rec, err := a.store.GetAPIKeyByHash(ctx, digest)
		if err == nil {
			if subtle.ConstantTimeCompare(digestBytes, []byte(strings.ToLower(rec.KeyHash))) != 1 {
				return nil, invalidAPIKeyError()
			}
			now := a.now()
			if rec.Revoked || (!rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt)) {
				return nil, invalidAPIKeyError()
			}
			return &argossec.Identity{
				Subject: rec.KeyID,
				Type:    argossec.PrincipalService,
				Scopes:  slices.Clone(rec.Scopes),
				Claims: map[string]any{
					"auth_source": "store_api_key",
					"name":        rec.Name,
				},
			}, nil
		}
		if !stderrors.Is(err, domain.ErrNotFound) {
			return nil, argoserr.Wrap(argoserr.CodeInternal, "API key lookup failed", err)
		}
	}

	return nil, invalidAPIKeyError()
}

func (a *apiKeyAuthenticator) isOpenMode(ctx context.Context) (bool, error) {
	if a.requireAuth || len(a.staticKeys) > 0 {
		return false, nil
	}
	if a.store == nil {
		return true, nil
	}
	keys, err := a.store.ListAPIKeys(ctx)
	if err != nil {
		return false, err
	}
	now := a.now()
	for _, k := range keys {
		if k.Revoked {
			continue
		}
		if !k.ExpiresAt.IsZero() && !now.Before(k.ExpiresAt) {
			continue
		}
		return false, nil
	}
	return true, nil
}

func extractAPIKey(meta message.Metadata) string {
	if len(meta) == 0 {
		return ""
	}
	if authz := strings.TrimSpace(meta.Get("authorization")); authz != "" {
		if lower := strings.ToLower(authz); strings.HasPrefix(lower, "bearer ") {
			return strings.TrimSpace(authz[len("bearer "):])
		} else if strings.HasPrefix(lower, "apikey ") {
			return strings.TrimSpace(authz[len("apikey "):])
		}
	}
	if key := strings.TrimSpace(meta.Get("x-api-key")); key != "" {
		return key
	}
	return ""
}

func invalidAPIKeyError() *argoserr.Error {
	rem := "Verify the API key or mint a new key in Society control plane"
	return argoserr.New(argoserr.CodeUnauthenticated, "invalid or expired API key").
		WithDomain(argoserr.DomainFramework).
		WithRemediation(rem).
		WithDetails(buildErrorInfoDetail("ErrPermissionDenied", rem, false, 0, nil))
}
