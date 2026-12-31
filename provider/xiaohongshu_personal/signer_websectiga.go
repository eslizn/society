package xiaohongshupersonal

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/eslizn/society/core/domain"
)

// WebSecTigaFunc evaluates the dynamic JavaScript challenge returned by
// POST https://as.xiaohongshu.com/api/sec/v1/scripting (callback="seccallback")
// and returns the resulting 64-character hex websectiga token.
type WebSecTigaFunc func(ctx context.Context, script, pageURL, userAgent string) (string, error)

const defaultWebSecTigaTimeout = 5 * time.Second

var webSecTigaHexPattern = regexp.MustCompile(`^[0-9a-fA-F]{32,128}$`)

// EvalWebSecTigaGoja executes a Xiaohongshu websectiga scripting payload inside
// a sandboxed pure-Go goja VM with minimal browser prototype/DOM/BOM shims and
// a hard execution timeout. It exposes no host filesystem, network, or env APIs.
func EvalWebSecTigaGoja(ctx context.Context, script, pageURL, userAgent string) (string, error) {
	return evalWebSecTigaGojaWithTimeout(ctx, script, pageURL, userAgent, defaultWebSecTigaTimeout)
}

func evalWebSecTigaGojaWithTimeout(ctx context.Context, script, pageURL, userAgent string, timeout time.Duration) (string, error) {
	script = strings.TrimSpace(script)
	if script == "" {
		return "", domain.WrapError(domain.ErrInvalidArgument, "empty websectiga script")
	}
	if strings.TrimSpace(pageURL) == "" {
		pageURL = "https://www.xiaohongshu.com/explore"
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = DefaultCryptoConfig().DefaultUserAgent
	}
	if timeout <= 0 {
		timeout = defaultWebSecTigaTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", wrapTransportError("websectiga eval", err)
	}

	parsedURL, err := url.Parse(pageURL)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid pageURL for websectiga evaluation")
	}
	protocol := parsedURL.Scheme + ":"
	if parsedURL.Scheme == "" {
		protocol = "https:"
	}
	origin := protocol + "//" + parsedURL.Host
	if parsedURL.Host == "" {
		origin = "https://www.xiaohongshu.com"
	}
	pathname := parsedURL.Path
	if pathname == "" {
		pathname = "/"
	}
	search := ""
	if parsedURL.RawQuery != "" {
		search = "?" + parsedURL.RawQuery
	}
	hash := ""
	if parsedURL.Fragment != "" {
		hash = "#" + parsedURL.Fragment
	}

	vm := goja.New()
	var (
		captured string
		doneCh   = make(chan struct{})
	)
	timer := time.AfterFunc(timeout, func() {
		vm.Interrupt("websectiga timeout")
	})
	defer timer.Stop()

	go func() {
		select {
		case <-ctx.Done():
			vm.Interrupt("websectiga canceled")
		case <-doneCh:
		}
	}()
	defer close(doneCh)

	if err := vm.Set("__xhs_capture", func(v string) {
		captured = strings.TrimSpace(v)
	}); err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to bind websectiga capture callback")
	}
	if err := vm.Set("__xhs_ua", userAgent); err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to bind websectiga user-agent")
	}
	if err := vm.Set("__xhs_loc", map[string]any{
		"href":     pageURL,
		"origin":   origin,
		"protocol": protocol,
		"host":     parsedURL.Host,
		"hostname": parsedURL.Hostname(),
		"port":     parsedURL.Port(),
		"pathname": pathname,
		"search":   search,
		"hash":     hash,
	}); err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to bind websectiga location")
	}
	if err := vm.Set("atob", func(in string) string {
		padded := in
		if rem := len(padded) % 4; rem != 0 {
			padded += strings.Repeat("=", 4-rem)
		}
		raw, decErr := base64.StdEncoding.DecodeString(padded)
		if decErr != nil {
			panic(vm.NewTypeError("Invalid base64 string"))
		}
		runes := make([]rune, len(raw))
		for i, b := range raw {
			runes[i] = rune(b)
		}
		return string(runes)
	}); err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to bind atob")
	}
	if err := vm.Set("btoa", func(in string) string {
		raw := make([]byte, 0, len(in))
		for _, r := range in {
			if r > 0xFF {
				panic(vm.NewTypeError("String contains invalid Latin-1 character"))
			}
			raw = append(raw, byte(r))
		}
		return base64.StdEncoding.EncodeToString(raw)
	}); err != nil {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "failed to bind btoa")
	}

	if _, err := vm.RunString(webSecTigaBootstrapJS); err != nil {
		return "", wrapGojaError("bootstrap websectiga sandbox", err)
	}
	if _, err := vm.RunString(script); err != nil {
		return "", wrapGojaError("execute websectiga script", err)
	}
	if captured == "" {
		// Some scripting payloads define seccallback without auto-invoking or store result globally.
		if resVal := vm.Get("__xhs_result"); resVal != nil && !goja.IsUndefined(resVal) && !goja.IsNull(resVal) {
			captured = strings.TrimSpace(resVal.String())
		}
	}
	if captured == "" {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "websectiga script did not invoke seccallback")
	}
	if !webSecTigaHexPattern.MatchString(captured) {
		return "", domain.WrapError(domain.ErrUpstreamTemporary, fmt.Sprintf("websectiga returned unexpected token format (len=%d)", len(captured)))
	}
	return strings.ToLower(captured), nil
}

func wrapGojaError(op string, err error) error {
	if _, ok := err.(*goja.InterruptedError); ok {
		return domain.WrapError(domain.ErrUpstreamTemporary, op+" timed out or canceled", domain.WithRetryable(true, 0))
	}
	return domain.WrapError(domain.ErrUpstreamTemporary, op+" failed")
}

const webSecTigaBootstrapJS = `
(function(global) {
  var origToString = Function.prototype.toString;
  var nativeMap = typeof WeakMap === "function" ? new WeakMap() : null;
  var nativeList = [];
  function markNative(fn, name) {
    if (typeof fn !== "function") return fn;
    var label = "function " + (name || fn.name || "") + "() { [native code] }";
    if (nativeMap) {
      nativeMap.set(fn, label);
    } else {
      nativeList.push([fn, label]);
    }
    return fn;
  }
  function lookupNative(fn) {
    if (nativeMap) return nativeMap.get(fn);
    for (var i = 0; i < nativeList.length; i++) {
      if (nativeList[i][0] === fn) return nativeList[i][1];
    }
    return undefined;
  }
  var spoofToString = function toString() {
    var hit = lookupNative(this);
    if (hit) return hit;
    return origToString.call(this);
  };
  markNative(spoofToString, "toString");
  Object.defineProperty(Function.prototype, "toString", {
    value: spoofToString,
    writable: true,
    enumerable: false,
    configurable: true
  });

  function setObjNative(obj, tag) {
    if (!obj || typeof Symbol === "undefined" || !Symbol.toStringTag) return obj;
    try {
      Object.defineProperty(obj, Symbol.toStringTag, {
        value: tag,
        configurable: true,
        enumerable: false,
        writable: false
      });
    } catch (_) {}
    return obj;
  }

  function makeCtor(name, proto) {
    var fn = function() {};
    markNative(fn, name);
    if (proto) {
      fn.prototype = proto;
      try {
        Object.defineProperty(proto, "constructor", { value: fn, configurable: true, writable: true });
      } catch (_) {}
    }
    return fn;
  }

  var EventTargetProto = {};
  setObjNative(EventTargetProto, "EventTarget");
  EventTargetProto.addEventListener = markNative(function addEventListener() {}, "addEventListener");
  EventTargetProto.removeEventListener = markNative(function removeEventListener() {}, "removeEventListener");
  EventTargetProto.dispatchEvent = markNative(function dispatchEvent() { return true; }, "dispatchEvent");
  global.EventTarget = makeCtor("EventTarget", EventTargetProto);

  var NodeProto = Object.create(EventTargetProto);
  setObjNative(NodeProto, "Node");
  NodeProto.appendChild = markNative(function appendChild(node) {
    if (!this || typeof this !== "object" || this === HTMLElementProto) {
      throw new TypeError("Illegal invocation");
    }
    return node;
  }, "appendChild");
  global.Node = makeCtor("Node", NodeProto);

  var ElementProto = Object.create(NodeProto);
  setObjNative(ElementProto, "Element");
  ElementProto.setAttribute = markNative(function setAttribute() {}, "setAttribute");
  ElementProto.getAttribute = markNative(function getAttribute() { return null; }, "getAttribute");
  global.Element = makeCtor("Element", ElementProto);

  var HTMLElementProto = Object.create(ElementProto);
  setObjNative(HTMLElementProto, "HTMLElement");
  global.HTMLElement = makeCtor("HTMLElement", HTMLElementProto);

  var HTMLDivElementProto = Object.create(HTMLElementProto);
  setObjNative(HTMLDivElementProto, "HTMLDivElement");
  HTMLDivElementProto.appendChild = markNative(function appendChild() {
    throw new TypeError("Illegal invocation");
  }, "appendChild");
  global.HTMLDivElement = makeCtor("HTMLDivElement", HTMLDivElementProto);

  var HTMLHtmlElementProto = Object.create(HTMLElementProto);
  setObjNative(HTMLHtmlElementProto, "HTMLHtmlElement");
  global.HTMLHtmlElement = makeCtor("HTMLHtmlElement", HTMLHtmlElementProto);

  var HTMLBodyElementProto = Object.create(HTMLElementProto);
  setObjNative(HTMLBodyElementProto, "HTMLBodyElement");
  global.HTMLBodyElement = makeCtor("HTMLBodyElement", HTMLBodyElementProto);

  var HTMLHeadElementProto = Object.create(HTMLElementProto);
  setObjNative(HTMLHeadElementProto, "HTMLHeadElement");
  global.HTMLHeadElement = makeCtor("HTMLHeadElement", HTMLHeadElementProto);

  var HTMLImageElementProto = Object.create(HTMLElementProto);
  setObjNative(HTMLImageElementProto, "HTMLImageElement");
  global.HTMLImageElement = makeCtor("HTMLImageElement", HTMLImageElementProto);
  global.Image = markNative(function Image(w, h) {
    var img = Object.create(HTMLImageElementProto);
    img.width = w || 0;
    img.height = h || 0;
    img.src = "";
    return img;
  }, "Image");

  var HTMLCanvasElementProto = Object.create(HTMLElementProto);
  setObjNative(HTMLCanvasElementProto, "HTMLCanvasElement");
  HTMLCanvasElementProto.getContext = markNative(function getContext() { return null; }, "getContext");
  global.HTMLCanvasElement = makeCtor("HTMLCanvasElement", HTMLCanvasElementProto);

  var WindowPropertiesProto = Object.create(EventTargetProto);
  var WindowProto = Object.create(WindowPropertiesProto);
  setObjNative(WindowProto, "Window");
  global.Window = makeCtor("Window", WindowProto);

  var NavigatorProto = {};
  setObjNative(NavigatorProto, "Navigator");
  var nav = Object.create(NavigatorProto);
  nav.userAgent = global.__xhs_ua;
  nav.appVersion = global.__xhs_ua.replace(/^Mozilla\//, "");
  nav.appName = "Netscape";
  nav.appCodeName = "Mozilla";
  nav.platform = "Win32";
  nav.vendor = "Google Inc.";
  nav.language = "zh-CN";
  nav.languages = ["zh-CN", "zh"];
  nav.webdriver = false;
  nav.cookieEnabled = true;
  nav.hardwareConcurrency = 8;
  nav.deviceMemory = 8;
  nav.maxTouchPoints = 0;
  nav.plugins = setObjNative({ length: 0 }, "PluginArray");
  nav.mimeTypes = setObjNative({ length: 0 }, "MimeTypeArray");
  global.Navigator = makeCtor("Navigator", NavigatorProto);
  global.navigator = nav;

  var LocationProto = {};
  setObjNative(LocationProto, "Location");
  var loc = Object.create(LocationProto);
  var srcLoc = global.__xhs_loc || {};
  loc.href = srcLoc.href || "https://www.xiaohongshu.com/explore";
  loc.origin = srcLoc.origin || "https://www.xiaohongshu.com";
  loc.protocol = srcLoc.protocol || "https:";
  loc.host = srcLoc.host || "www.xiaohongshu.com";
  loc.hostname = srcLoc.hostname || "www.xiaohongshu.com";
  loc.port = srcLoc.port || "";
  loc.pathname = srcLoc.pathname || "/explore";
  loc.search = srcLoc.search || "";
  loc.hash = srcLoc.hash || "";
  loc.toString = markNative(function toString() { return loc.href; }, "toString");
  global.Location = makeCtor("Location", LocationProto);
  global.location = loc;

  var ScreenProto = {};
  setObjNative(ScreenProto, "Screen");
  var scr = Object.create(ScreenProto);
  scr.width = 1920;
  scr.height = 1080;
  scr.availWidth = 1920;
  scr.availHeight = 1040;
  scr.colorDepth = 24;
  scr.pixelDepth = 24;
  global.Screen = makeCtor("Screen", ScreenProto);
  global.screen = scr;

  var HistoryProto = {};
  setObjNative(HistoryProto, "History");
  var hist = Object.create(HistoryProto);
  hist.length = 2;
  hist.state = null;
  hist.pushState = markNative(function pushState() {}, "pushState");
  hist.replaceState = markNative(function replaceState() {}, "replaceState");
  global.History = makeCtor("History", HistoryProto);
  global.history = hist;

  var ExternalProto = {};
  setObjNative(ExternalProto, "External");
  global.External = makeCtor("External", ExternalProto);
  global.external = Object.create(ExternalProto);

  var DocumentProto = Object.create(NodeProto);
  setObjNative(DocumentProto, "HTMLDocument");
  var htmlEl = Object.create(HTMLHtmlElementProto);
  var headEl = Object.create(HTMLHeadElementProto);
  var bodyEl = Object.create(HTMLBodyElementProto);
  var doc = Object.create(DocumentProto);
  doc.location = loc;
  doc.cookie = "";
  doc.referrer = "";
  doc.readyState = "complete";
  doc.characterSet = "UTF-8";
  doc.documentElement = htmlEl;
  doc.head = headEl;
  doc.body = bodyEl;
  doc.createElement = markNative(function createElement(tag) {
    var t = String(tag || "").toLowerCase();
    var el;
    if (t === "div") el = Object.create(HTMLDivElementProto);
    else if (t === "html") el = Object.create(HTMLHtmlElementProto);
    else if (t === "body") el = Object.create(HTMLBodyElementProto);
    else if (t === "head") el = Object.create(HTMLHeadElementProto);
    else if (t === "img") el = Object.create(HTMLImageElementProto);
    else if (t === "canvas") el = Object.create(HTMLCanvasElementProto);
    else el = Object.create(HTMLElementProto);
    el.tagName = t.toUpperCase();
    el.nodeName = el.tagName;
    el.style = {};
    return el;
  }, "createElement");
  doc.getElementById = markNative(function getElementById() { return null; }, "getElementById");
  doc.getElementsByTagName = markNative(function getElementsByTagName() { return []; }, "getElementsByTagName");
  doc.querySelector = markNative(function querySelector() { return null; }, "querySelector");
  doc.querySelectorAll = markNative(function querySelectorAll() { return []; }, "querySelectorAll");
  global.Document = makeCtor("Document", DocumentProto);
  global.HTMLDocument = makeCtor("HTMLDocument", DocumentProto);
  global.document = doc;

  global.chrome = { runtime: {} };
  global.outerWidth = 1920;
  global.outerHeight = 1080;
  global.innerWidth = 1920;
  global.innerHeight = 960;
  global.devicePixelRatio = 1;
  global.performance = {
    now: markNative(function now() { return 123.4; }, "now"),
    timeOrigin: Date.now() - 2000
  };
  global.setTimeout = markNative(function setTimeout(fn) {
    if (typeof fn === "function") {
      try { fn(); } catch (_) {}
    }
    return 1;
  }, "setTimeout");
  global.clearTimeout = markNative(function clearTimeout() {}, "clearTimeout");
  global.setInterval = markNative(function setInterval() { return 1; }, "setInterval");
  global.clearInterval = markNative(function clearInterval() {}, "clearInterval");
  global.console = {
    log: markNative(function log() {}, "log"),
    warn: markNative(function warn() {}, "warn"),
    error: markNative(function error() {}, "error"),
    info: markNative(function info() {}, "info"),
    debug: markNative(function debug() {}, "debug")
  };

  global.seccallback = function seccallback(val) {
    if (val !== undefined && val !== null) {
      global.__xhs_capture(String(val));
    }
  };
  global.window = global;
  global.self = global;
  global.top = global;
  global.parent = global;
  global.globalThis = global;
  setObjNative(global, "Window");
})(this);
`
