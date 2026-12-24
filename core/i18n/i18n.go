// Package i18n provides a zero-dependency internationalization catalog with
// lock-free immutable snapshots, BCP-47 fallback chains, named {{var}}
// interpolation, plural forms, and Cordis-style reversible plugin namespaces.
package i18n

import (
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/eslizn/society/core/scope"
)

// DefaultLocale is the built-in fallback locale when no configured default matches.
const DefaultLocale = "en-US"

// CatalogKey binds a Catalog instance inside a Cordis-style Scope tree.
var CatalogKey = scope.NewServiceKey[*Catalog]("i18n.catalog")

// Entry holds a localized message string or optional one/other plural forms.
type Entry struct {
	Text  string `json:"text,omitempty"`
	One   string `json:"one,omitempty"`
	Other string `json:"other,omitempty"`
}

// StringEntry constructs a non-plural Entry.
func StringEntry(text string) Entry {
	return Entry{Text: text}
}

// PluralEntry constructs a pluralized Entry selecting One when count is 1 or -1.
func PluralEntry(one, other string) Entry {
	return Entry{One: one, Other: other}
}

type registration struct {
	id        uint64
	namespace string
	locale    string
	messages  map[string]Entry
}

type snapshot struct {
	defaultLocale string
	// locale -> namespaced key -> Entry
	bundles map[string]map[string]Entry
	// list of available normalized locales, sorted deterministically
	locales []string
}

// Catalog manages thread-safe localized message bundles with lock-free reads.
type Catalog struct {
	defaultLocale string

	mu            sync.Mutex
	nextID        uint64
	registrations []registration

	snap atomic.Pointer[snapshot]
}

// NewCatalog creates an isolated Catalog defaulting to defaultLocale (or en-US).
func NewCatalog(defaultLocale string) *Catalog {
	norm := NormalizeLocale(defaultLocale)
	if norm == "" {
		norm = DefaultLocale
	}
	c := &Catalog{
		defaultLocale: norm,
	}
	c.rebuildLocked()
	return c
}

// DefaultLocale returns the Catalog's configured default locale.
func (c *Catalog) DefaultLocale() string {
	if c == nil {
		return DefaultLocale
	}
	if s := c.snap.Load(); s != nil && s.defaultLocale != "" {
		return s.defaultLocale
	}
	return DefaultLocale
}

// Locale is an alias for DefaultLocale.
func (c *Catalog) Locale() string {
	return c.DefaultLocale()
}

// SetDefaultLocale updates the Catalog's default locale atomically for lock-free readers.
func (c *Catalog) SetDefaultLocale(locale string) {
	if c == nil {
		return
	}
	norm := NormalizeLocale(locale)
	if norm == "" {
		norm = DefaultLocale
	}
	c.mu.Lock()
	c.defaultLocale = norm
	c.rebuildLocked()
	c.mu.Unlock()
}

// Locales returns a sorted snapshot of registered normalized locale tags.
func (c *Catalog) Locales() []string {
	if c == nil {
		return nil
	}
	s := c.snap.Load()
	if s == nil {
		return nil
	}
	out := make([]string, len(s.locales))
	copy(out, s.locales)
	return out
}

// RegisterStrings registers flat key->string entries under namespace and locale,
// returning a reversible dispose function that removes this exact bundle.
func (c *Catalog) RegisterStrings(namespace, locale string, messages map[string]string) scope.DisposeFunc {
	entries := make(map[string]Entry, len(messages))
	for k, v := range messages {
		entries[k] = Entry{Text: v}
	}
	return c.RegisterBundle(namespace, locale, entries)
}

// RegisterBundle registers entries under namespace (prefixed with "namespace."
// when non-empty) and normalized locale, returning an idempotent dispose closure.
func (c *Catalog) RegisterBundle(namespace, locale string, messages map[string]Entry) scope.DisposeFunc {
	if c == nil || len(messages) == 0 {
		return func() {}
	}
	normLocale := NormalizeLocale(locale)
	if normLocale == "" {
		normLocale = DefaultLocale
	}
	ns := strings.Trim(strings.TrimSpace(namespace), ".")
	copied := make(map[string]Entry, len(messages))
	for k, v := range messages {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if ns != "" && !strings.HasPrefix(key, ns+".") {
			key = ns + "." + key
		}
		copied[key] = v
	}
	if len(copied) == 0 {
		return func() {}
	}

	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.registrations = append(c.registrations, registration{
		id:        id,
		namespace: ns,
		locale:    normLocale,
		messages:  copied,
	})
	c.rebuildLocked()
	c.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			filtered := c.registrations[:0]
			for _, reg := range c.registrations {
				if reg.id != id {
					filtered = append(filtered, reg)
				}
			}
			clear(c.registrations[len(filtered):])
			c.registrations = filtered
			c.rebuildLocked()
		})
	}
}

func (c *Catalog) rebuildLocked() {
	bundles := make(map[string]map[string]Entry)
	for _, reg := range c.registrations {
		dst, ok := bundles[reg.locale]
		if !ok {
			dst = make(map[string]Entry, len(reg.messages))
			bundles[reg.locale] = dst
		}
		maps.Copy(dst, reg.messages)
	}
	locales := make([]string, 0, len(bundles))
	for loc := range bundles {
		locales = append(locales, loc)
	}
	sort.Strings(locales)
	c.snap.Store(&snapshot{
		defaultLocale: c.defaultLocale,
		bundles:       bundles,
		locales:       locales,
	})
}

// Lookup returns the raw Entry for key along the BCP-47 fallback chain.
func (c *Catalog) Lookup(locale, key string) (Entry, bool) {
	if c == nil || key == "" {
		return Entry{}, false
	}
	s := c.snap.Load()
	if s == nil {
		return Entry{}, false
	}
	for _, loc := range FallbackChain(locale, c.DefaultLocale()) {
		if bundle, ok := s.bundles[loc]; ok {
			if entry, found := bundle[key]; found {
				return entry, true
			}
		}
	}
	return Entry{}, false
}

// T resolves key for locale using deterministic BCP-47 fallback and {{var}}
// interpolation. Returns key when no entry exists in any fallback locale.
func (c *Catalog) T(locale, key string, args map[string]any) string {
	return c.TFallback(locale, key, key, args)
}

// Format resolves and interpolates key for locale; alias for T.
func (c *Catalog) Format(locale, key string, args map[string]any) string {
	return c.T(locale, key, args)
}

// Has reports whether key exists in any locale along the fallback chain.
func (c *Catalog) Has(locale, key string) bool {
	_, ok := c.Lookup(locale, key)
	return ok
}

// TFallback resolves key for locale, returning fallback if no translation exists.
func (c *Catalog) TFallback(locale, key, fallback string, args map[string]any) string {
	if entry, found := c.Lookup(locale, key); found {
		tmpl := selectPlural(entry, args)
		return interpolate(tmpl, args)
	}
	return interpolate(fallback, args)
}

// Negotiate picks the best supported locale from a preference list (e.g.
// cookie, Accept-Language header, configured default).
func (c *Catalog) Negotiate(acceptLanguage string, preferred ...string) string {
	for _, p := range preferred {
		if loc := NormalizeLocale(p); loc != "" {
			if c.hasExactOrBase(loc) {
				return c.matchLocale(loc)
			}
		}
	}
	for _, tag := range parseAcceptLanguage(acceptLanguage) {
		norm := NormalizeLocale(tag)
		if norm == "" {
			continue
		}
		if c.hasExactOrBase(norm) {
			return c.matchLocale(norm)
		}
	}
	return c.DefaultLocale()
}

func (c *Catalog) hasExactOrBase(loc string) bool {
	s := c.snap.Load()
	if s == nil {
		return false
	}
	if _, ok := s.bundles[loc]; ok {
		return true
	}
	base := baseLang(loc)
	for avail := range s.bundles {
		if baseLang(avail) == base {
			return true
		}
	}
	return false
}

func (c *Catalog) matchLocale(loc string) string {
	s := c.snap.Load()
	if s == nil {
		return c.DefaultLocale()
	}
	if _, ok := s.bundles[loc]; ok {
		return loc
	}
	base := baseLang(loc)
	// Prefer canonical zh-CN / en-US mappings before alphabetical match.
	if canonical := canonicalBase(base); canonical != "" {
		if _, ok := s.bundles[canonical]; ok {
			return canonical
		}
	}
	for _, avail := range s.locales {
		if baseLang(avail) == base {
			return avail
		}
	}
	return c.DefaultLocale()
}

// NormalizeLocale canonicalizes BCP-47 locale tags (e.g. "zh_cn" -> "zh-CN",
// "zh" -> "zh-CN", "en" -> "en-US").
func NormalizeLocale(raw string) string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "_", "-"))
	if raw == "" {
		return ""
	}
	if idx := strings.IndexAny(raw, ".;@"); idx >= 0 {
		raw = raw[:idx]
	}
	parts := strings.Split(strings.TrimSpace(raw), "-")
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	lang := strings.ToLower(parts[0])
	if len(parts) == 1 {
		if c := canonicalBase(lang); c != "" {
			return c
		}
		return lang
	}
	region := strings.ToUpper(parts[1])
	// Handle script subtags like zh-Hans-CN or zh-Hant-TW cleanly.
	if len(parts[1]) == 4 {
		script := strings.ToUpper(parts[1][:1]) + strings.ToLower(parts[1][1:])
		if len(parts) >= 3 && parts[2] != "" {
			return lang + "-" + script + "-" + strings.ToUpper(parts[2])
		}
		if lang == "zh" && script == "Hans" {
			return "zh-CN"
		}
		if lang == "zh" && script == "Hant" {
			return "zh-TW"
		}
		return lang + "-" + script
	}
	return lang + "-" + region
}

// FallbackChain returns the ordered deduplicated BCP-47 lookup chain:
// exact locale -> canonical base locale -> defaultLocale -> en-US.
func FallbackChain(locale, defaultLocale string) []string {
	var chain []string
	add := func(l string) {
		l = strings.TrimSpace(l)
		if l == "" {
			return
		}
		for _, existing := range chain {
			if existing == l {
				return
			}
		}
		chain = append(chain, l)
	}
	norm := NormalizeLocale(locale)
	if norm != "" {
		add(norm)
		base := baseLang(norm)
		if c := canonicalBase(base); c != "" {
			add(c)
		}
		add(base)
	}
	if def := NormalizeLocale(defaultLocale); def != "" {
		add(def)
		if c := canonicalBase(baseLang(def)); c != "" {
			add(c)
		}
	}
	add(DefaultLocale)
	return chain
}

func baseLang(loc string) string {
	if idx := strings.IndexByte(loc, '-'); idx >= 0 {
		return strings.ToLower(loc[:idx])
	}
	return strings.ToLower(loc)
}

func canonicalBase(base string) string {
	switch base {
	case "zh":
		return "zh-CN"
	case "en":
		return "en-US"
	default:
		return ""
	}
}

func selectPlural(entry Entry, args map[string]any) string {
	if entry.One != "" || entry.Other != "" {
		if raw, ok := args["count"]; ok {
			if isSingular(raw) && entry.One != "" {
				return entry.One
			}
		}
		if entry.Other != "" {
			return entry.Other
		}
		if entry.One != "" {
			return entry.One
		}
	}
	return entry.Text
}

func isSingular(v any) bool {
	switch n := v.(type) {
	case int:
		return n == 1 || n == -1
	case int64:
		return n == 1 || n == -1
	case int32:
		return n == 1 || n == -1
	case uint:
		return n == 1
	case uint64:
		return n == 1
	case float64:
		return n == 1 || n == -1
	case float32:
		return n == 1 || n == -1
	case string:
		return n == "1" || n == "-1"
	default:
		return false
	}
}

// interpolate replaces {{var}} placeholders without positional format hazards.
func interpolate(tmpl string, args map[string]any) string {
	if len(args) == 0 || !strings.Contains(tmpl, "{{") {
		return tmpl
	}
	var b strings.Builder
	b.Grow(len(tmpl) + 16)
	rest := tmpl
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			b.WriteString(rest)
			break
		}
		end := strings.Index(rest[start+2:], "}}")
		if end < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:start])
		name := strings.TrimSpace(rest[start+2 : start+2+end])
		if val, ok := args[name]; ok {
			fmt.Fprint(&b, val)
		} else {
			b.WriteString(rest[start : start+2+end+2])
		}
		rest = rest[start+2+end+2:]
	}
	return b.String()
}

type langWeight struct {
	tag string
	q   float64
	idx int
}

func parseAcceptLanguage(header string) []string {
	if strings.TrimSpace(header) == "" {
		return nil
	}
	parts := strings.Split(header, ",")
	items := make([]langWeight, 0, len(parts))
	for i, part := range parts {
		seg := strings.Split(strings.TrimSpace(part), ";")
		tag := strings.TrimSpace(seg[0])
		if tag == "" || tag == "*" {
			continue
		}
		q := 1.0
		for _, param := range seg[1:] {
			kv := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "q") {
				var parsed float64
				if _, err := fmt.Sscanf(strings.TrimSpace(kv[1]), "%f", &parsed); err == nil && parsed >= 0 && parsed <= 1 {
					q = parsed
				}
			}
		}
		if q > 0 {
			items = append(items, langWeight{tag: tag, q: q, idx: i})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].q != items[j].q {
			return items[i].q > items[j].q
		}
		return items[i].idx < items[j].idx
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.tag
	}
	return out
}
