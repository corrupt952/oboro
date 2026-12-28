package syntax

import "strings"

func StripShebang(src string) string {
	src = strings.TrimPrefix(src, "\xef\xbb\xbf")
	if strings.HasPrefix(src, "#") {
		if i := strings.IndexByte(src, '\n'); i >= 0 {
			return src[i:]
		}
		return ""
	}
	return src
}
