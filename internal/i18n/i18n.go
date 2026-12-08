// Package i18n holds the UI message catalogs (T19.5, design §16.9). Persian is the default and
// the reference language; keys are semantic (`settings.calendar.save`) so fixing a Persian
// typo never breaks another language.
package i18n

import (
	"fmt"
	"html"
	"html/template"
	"strings"
)

// Default is the UI language when neither config nor the settings page chose one.
const Default = "fa"

var catalogs = map[string]map[string]string{"fa": fa, "en": en}

// Valid reports whether lang has a catalog.
func Valid(lang string) bool { _, ok := catalogs[lang]; return ok }

// Has reports whether key is in the catalog.
func Has(key string) bool { _, ok := fa[key]; return ok }

// Dir is the text direction of lang for <html dir>.
func Dir(lang string) string {
	if lang == "fa" {
		return "rtl"
	}
	return "ltr"
}

// ContentDir is the direction of AI content written in lang (config language), for .md containers (CR-71).
func ContentDir(lang string) string {
	switch lang {
	case "fa", "ar", "he", "ur":
		return "rtl"
	}
	return "ltr"
}

// T formats key in lang with fmt.Sprintf args. A key missing from lang falls back to Persian;
// an unknown key returns itself so it shows up in tests and on the page.
func T(lang, key string, args ...any) string {
	msg, ok := catalogs[lang][key]
	if !ok {
		if msg, ok = fa[key]; !ok {
			return key
		}
	}
	if len(args) == 0 {
		return msg
	}
	return fmt.Sprintf(msg, args...)
}

// JS is the js.* part of lang's catalog, embedded in the layout as JSON for app.js and theme.js.
func JS(lang string) map[string]string {
	m := map[string]string{}
	for k := range fa {
		if strings.HasPrefix(k, "js.") {
			m[k] = T(lang, k)
		}
	}
	return m
}

// HTML is T for catalog entries that carry markup (<bdi>, <code>). The catalog is compiled in
// and trusted; args are escaped because they may be user data.
func HTML(lang, key string, args ...any) template.HTML {
	for i, a := range args {
		args[i] = html.EscapeString(fmt.Sprint(a))
	}
	return template.HTML(T(lang, key, args...))
}
