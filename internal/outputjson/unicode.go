package outputjson

import "unicode"

func isFormatOrSeparator(r rune) bool {
	return unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Zl, r) ||
		unicode.Is(unicode.Zp, r)
}
