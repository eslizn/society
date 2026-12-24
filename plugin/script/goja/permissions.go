package gojascript

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dop251/goja"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/script"
)

// Permission shorthand aliases accepted in plugin manifests and records in
// addition to the canonical domain.PluginPermission values.
const (
	PermAliasEvents        domain.PluginPermission = "events"
	PermAliasAccountsWrite domain.PluginPermission = "accounts:write"
	PermAliasAccountsRead  domain.PluginPermission = "accounts:read"
	PermAliasKV            domain.PluginPermission = "kv"
	PermAliasHTTP          domain.PluginPermission = "http"
)

// normalizePermissions expands Goja manifest shorthand aliases ("events",
// "accounts:write", "kv", "http") into canonical domain.PluginPermission values
// while preserving any unknown tokens so script.ValidatePermissions rejects them.
func normalizePermissions(perms []domain.PluginPermission) []domain.PluginPermission {
	if len(perms) == 0 {
		return nil
	}
	seen := make(map[domain.PluginPermission]struct{}, len(perms)+2)
	out := make([]domain.PluginPermission, 0, len(perms)+2)
	add := func(p domain.PluginPermission) {
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, raw := range perms {
		p := domain.PluginPermission(strings.ToLower(strings.TrimSpace(string(raw))))
		switch p {
		case PermAliasEvents:
			add(domain.PluginPermissionReadEvents)
		case PermAliasAccountsWrite:
			add(domain.PluginPermissionSendMessages)
			add(domain.PluginPermissionPublishContent)
			add(domain.PluginPermissionEngage)
		case PermAliasAccountsRead:
			add(domain.PluginPermissionManageAccounts)
		case PermAliasKV:
			add(domain.PluginPermissionKVStorage)
		case PermAliasHTTP:
			add(domain.PluginPermissionHTTPOutbound)
		default:
			add(p)
		}
	}
	return out
}

// requirePerm checks that perms grants want, returning domain.ErrPermissionDenied if missing.
func requirePerm(perms []domain.PluginPermission, want domain.PluginPermission) error {
	return script.RequirePermission(perms, want)
}

// hasAnyPerm reports whether perms grants at least one of wants.
func hasAnyPerm(perms []domain.PluginPermission, wants ...domain.PluginPermission) bool {
	for _, w := range wants {
		if slices.Contains(perms, w) {
			return true
		}
	}
	return false
}

// unwrapGojaError extracts an underlying Go error wrapped via vm.NewGoError
// or goja.InterruptedError so callers can inspect sentinels with errors.Is.
func unwrapGojaError(err error) error {
	if err == nil {
		return nil
	}
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		if v, ok := interrupted.Value().(error); ok && v != nil {
			return v
		}
		return fmt.Errorf("script execution interrupted: %v", interrupted.Value())
	}
	var exc *goja.Exception
	if errors.As(err, &exc) {
		if val := exc.Value(); val != nil {
			if goErr, ok := val.Export().(error); ok && goErr != nil {
				return goErr
			}
			if obj, ok := val.(*goja.Object); ok {
				if v := obj.Get("value"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
					if goErr, ok := v.Export().(error); ok && goErr != nil {
						return goErr
					}
				}
			}
		}
	}
	return err
}

// diagnosticFromError converts a Goja compile/runtime/validation error into a
// structured script.Diagnostic carrying line and column metadata when available.
func diagnosticFromError(err error, defaultCode string) script.Diagnostic {
	if err == nil {
		return script.Diagnostic{}
	}
	code := defaultCode
	if code == "" {
		code = "validation_error"
	}
	unwrapped := unwrapGojaError(err)
	switch {
	case errors.Is(unwrapped, domain.ErrPermissionDenied):
		code = "permission_denied"
	case errors.Is(unwrapped, domain.ErrSSRFBlocked):
		code = "ssrf_blocked"
	case errors.Is(unwrapped, domain.ErrPluginValidationFailed):
		code = "validation_failed"
	}

	diag := script.Diagnostic{
		Severity: "error",
		Code:     code,
		Message:  unwrapped.Error(),
	}

	var synErr *goja.CompilerSyntaxError
	if errors.As(err, &synErr) {
		diag.Code = "syntax_error"
		diag.Line = int32(synErr.File.Position(synErr.Offset).Line)
		diag.Column = int32(synErr.File.Position(synErr.Offset).Column)
		return diag
	}
	var exc *goja.Exception
	if errors.As(err, &exc) {
		stack := exc.Stack()
		if len(stack) > 0 {
			pos := stack[0].Position()
			if pos.Line > 0 {
				diag.Line = int32(pos.Line)
				diag.Column = int32(pos.Column)
			}
		}
	}
	return diag
}

// wrapValidationError joins domain.ErrPluginValidationFailed with cause while
// keeping cause's sentinel (e.g. domain.ErrPermissionDenied) matchable via errors.Is.
func wrapValidationError(cause error) error {
	if cause == nil {
		return nil
	}
	if errors.Is(cause, domain.ErrPluginValidationFailed) {
		return cause
	}
	return fmt.Errorf("%w: %w", domain.ErrPluginValidationFailed, cause)
}

func throwGoError(vm *goja.Runtime, err error) {
	panic(vm.NewGoError(err))
}
