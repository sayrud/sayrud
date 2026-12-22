package i18n

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"

	"github.com/flamego/flamego"
)

var (
	localesMu sync.Mutex
	locales   = map[string]Locale{}
)

// LocaleOf returns the Locale of the language outside of a request, e.g. for the webhook deliveries; an unsupported language falls back to the default.
func LocaleOf(lang string) Locale {
	if !IsSupported(lang) {
		lang = LangZhCN
	}
	localesMu.Lock()
	defer localesMu.Unlock()
	if l, ok := locales[lang]; ok {
		return l
	}

	// The locales are only built by the middleware, so run it on a request asking for the language.
	var locale Locale
	f := flamego.New()
	f.Use(Middleware())
	f.Get("/", func(l Locale) { locale = l })
	r := httptest.NewRequest(http.MethodGet, "/?lang="+url.QueryEscape(lang), nil)
	f.ServeHTTP(httptest.NewRecorder(), r)
	if locale != nil {
		locales[lang] = locale
	}
	return locale
}
