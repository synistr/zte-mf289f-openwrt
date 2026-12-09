package main

import (
	"fmt"
	"os"
	"strings"
)

func parseCLILang(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case v == "" || v == "auto":
		return detectSystemLang(), nil
	case v == "de" || strings.HasPrefix(v, "de_") || strings.HasPrefix(v, "de-") || v == "german" || v == "deutsch":
		return "de", nil
	case v == "en" || strings.HasPrefix(v, "en_") || strings.HasPrefix(v, "en-") || v == "english" || v == "englisch":
		return "en", nil
	default:
		return "", fmt.Errorf("unsupported --lang %q (expected auto, de, or en)", raw)
	}
}

func detectSystemLang() string {
	for _, key := range []string{"MF289F_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
		if v == "" || v == "c" || v == "posix" {
			continue
		}
		if v == "de" || strings.HasPrefix(v, "de_") || strings.HasPrefix(v, "de-") {
			return "de"
		}
		return "en"
	}
	return "en"
}

func trLang(lang, de, en string) string {
	if lang == "de" {
		return de
	}
	return en
}
