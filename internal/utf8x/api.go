// Package utf8x implements extended UTF-8 encoding and decoding for Lua 5.5.
package utf8x

import "errors"

const CharPattern = "[\x00-\x7F\xC2-\xFD][\x80-\xBF]*"

const MaxCode = 0x7FFFFFFF

const (
	maxUnicode = 0x10FFFF
	surrMin    = 0xD800
	surrMax    = 0xDFFF
)

var (
	errInvalid = errors.New("invalid UTF-8 code")
	errCont    = errors.New("initial position is a continuation byte")
)
