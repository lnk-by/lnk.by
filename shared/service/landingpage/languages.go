package landingpage

import (
	"regexp"
	"strings"
)

// Polyglot pages. A page lists its languages in config "languages" (the first is the default); a
// translatable value for language L is stored next to the default one under "<key>@L", also inside list
// items. An empty translation falls back to the default language. Each language is baked to its own
// static file (see Publish); the default language keeps the page's usual address.

var langCode = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})*$`)

// Languages returns a page's languages, default first: config "languages" (codes, deduplicated),
// else config "language", else English. Invalid codes are dropped; they also become file names.
func Languages(cfg Config) []string {
	var out []string
	seen := map[string]bool{}
	add := func(v any) {
		s, _ := v.(string)
		s = strings.ToLower(strings.TrimSpace(s))
		if langCode.MatchString(s) && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	switch v := cfg["languages"].(type) {
	case []any:
		for _, x := range v {
			add(x)
		}
	case []string:
		for _, x := range v {
			add(x)
		}
	}
	if len(out) == 0 {
		add(cfg["language"])
	}
	if len(out) == 0 {
		out = []string{"en"}
	}
	return out
}

// Localize returns the config as language lang sees it: every "<key>@lang" with a non-empty value
// replaces "<key>", in the config and in the items of its lists. The config itself is not changed.
func Localize(cfg Config, lang string) map[string]any {
	return localizeMap(cfg, "@"+lang)
}

func localizeMap(m map[string]any, suffix string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if list, ok := v.([]any); ok {
			items := make([]any, len(list))
			for i, it := range list {
				if im, ok := it.(map[string]any); ok {
					items[i] = localizeMap(im, suffix)
				} else {
					items[i] = it
				}
			}
			v = items
		}
		out[k] = v
	}
	for k, v := range m {
		if base, ok := strings.CutSuffix(k, suffix); ok && base != "" {
			if s, _ := v.(string); strings.TrimSpace(s) != "" {
				out[base] = s
			}
		}
	}
	return out
}

// rtl lists the right-to-left scripts' languages.
var rtl = map[string]bool{"ar": true, "he": true, "fa": true, "ur": true, "yi": true, "ps": true, "sd": true, "ckb": true, "dv": true, "ug": true}

// Dir is the text direction of a language: "rtl" or "ltr".
func Dir(lang string) string {
	primary, _, _ := strings.Cut(lang, "-")
	if rtl[primary] {
		return "rtl"
	}
	return "ltr"
}

// NativeName is a language's own name for the language bar ("עברית", "Русский"); the code when unknown.
func NativeName(lang string) string {
	if n, ok := nativeNames[lang]; ok {
		return n
	}
	primary, _, _ := strings.Cut(lang, "-")
	if n, ok := nativeNames[primary]; ok {
		return n
	}
	return strings.ToUpper(lang)
}

var nativeNames = map[string]string{
	"am": "አማርኛ", "ar": "العربية", "az": "Azərbaycan", "be": "Беларуская", "bg": "Български", "bn": "বাংলা",
	"ca": "Català", "cs": "Čeština", "da": "Dansk", "de": "Deutsch", "el": "Ελληνικά", "en": "English",
	"es": "Español", "et": "Eesti", "fa": "فارسی", "fi": "Suomi", "fr": "Français", "ga": "Gaeilge",
	"he": "עברית", "hi": "हिन्दी", "hr": "Hrvatski", "hu": "Magyar", "hy": "Հայերեն", "id": "Indonesia",
	"it": "Italiano", "ja": "日本語", "ka": "ქართული", "kk": "Қазақ", "ko": "한국어", "lt": "Lietuvių",
	"lv": "Latviešu", "ms": "Melayu", "nl": "Nederlands", "no": "Norsk", "pl": "Polski", "pt": "Português",
	"ro": "Română", "ru": "Русский", "sk": "Slovenčina", "sl": "Slovenščina", "sr": "Српски", "sv": "Svenska",
	"th": "ไทย", "tr": "Türkçe", "uk": "Українська", "ur": "اردو", "uz": "Oʻzbek", "vi": "Tiếng Việt",
	"yi": "ייִדיש", "zh": "中文",
}

// builtin translates the few texts the layouts carry themselves (not typed by the page's author).
// Missing languages and keys fall back to English (the key).
var builtin = map[string]map[string]string{
	"ru": {
		"You're invited":           "Приглашение",
		"Submit":                   "Отправить",
		"Redirecting…":             "Переход…",
		"Redirecting in {n}s…":     "Переход через {n} с…",
		"Auto-forwards after {n}s": "Автопереход через {n} с",
		"Your links appear here once the page is published.": "Ссылки появятся здесь после публикации страницы.",
		"No links yet — attach a router with some links.":    "Ссылок пока нет — подключите маршрутизатор со ссылками.",
		"Call":                                   "Позвонить",
		"Text message":                           "SMS",
		"Website":                                "Сайт",
		"Language":                               "Язык",
		"Other languages":                        "Другие языки",
		"Filter dishes":                          "Фильтр блюд",
		"All":                                    "Все",
		"No dishes match the chosen categories.": "Нет блюд в выбранных категориях.",
		"Password required":                      "Требуется пароль",
		"Password":                               "Пароль",
		"Continue":                               "Продолжить",
		"Hold to show the password":              "Удерживайте, чтобы показать пароль",
		"Wrong password. Please try again.":      "Неверный пароль. Попробуйте ещё раз.",
		"Too many attempts. Try again in {n} min.": "Слишком много попыток. Повторите через {n} мин.",
		"Page":                          "Страница",
		"Upload a PDF to show it here.": "Загрузите PDF, чтобы показать его здесь.",
		"Click to upload a PDF, or drop one here.": "Нажмите, чтобы загрузить PDF, или перетащите его сюда.",
	},
	"he": {
		"You're invited":           "הוזמנת",
		"Submit":                   "שליחה",
		"Redirecting…":             "מעבירים…",
		"Redirecting in {n}s…":     "מעבר בעוד {n} שנ׳…",
		"Auto-forwards after {n}s": "מעבר אוטומטי אחרי {n} שנ׳",
		"Your links appear here once the page is published.": "הקישורים יופיעו כאן אחרי פרסום הדף.",
		"No links yet — attach a router with some links.":    "עדיין אין קישורים — יש לחבר נתב עם קישורים.",
		"Call":                                   "שיחה",
		"Text message":                           "הודעת SMS",
		"Website":                                "אתר",
		"Language":                               "שפה",
		"Other languages":                        "שפות נוספות",
		"Filter dishes":                          "סינון מנות",
		"All":                                    "הכול",
		"No dishes match the chosen categories.": "אין מנות שמתאימות לקטגוריות שנבחרו.",
		"Password required":                      "נדרשת סיסמה",
		"Password":                               "סיסמה",
		"Continue":                               "המשך",
		"Hold to show the password":              "יש להחזיק כדי להציג את הסיסמה",
		"Wrong password. Please try again.":      "סיסמה שגויה. נסו שוב.",
		"Too many attempts. Try again in {n} min.": "יותר מדי ניסיונות. נסו שוב בעוד {n} דק׳.",
		"Page":                          "עמוד",
		"Upload a PDF to show it here.": "יש להעלות PDF כדי להציג אותו כאן.",
		"Click to upload a PDF, or drop one here.": "יש ללחוץ כדי להעלות PDF, או לגרור אותו לכאן.",
	},
}

// translate returns the built-in text in lang, falling back to the primary language, then English.
func translate(lang, text string) string {
	if s, ok := builtin[lang][text]; ok {
		return s
	}
	primary, _, _ := strings.Cut(lang, "-")
	if s, ok := builtin[primary][text]; ok {
		return s
	}
	return text
}
