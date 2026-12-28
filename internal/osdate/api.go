// Package osdate implements Lua 5.5 os.date and os.time calculations in the C locale.
package osdate

import (
	"errors"
	"time"
)

type Fields struct {
	Year, Month, Day, Hour, Min, Sec, WDay, YDay int64
	IsDST                                        bool
}

var (
	errDate = errors.New("date result cannot be represented in this installation")
	errTime = errors.New("time result cannot be represented in this installation")
)

const (
	minYear = -1<<31 + 1900
	maxYear = 1<<31 - 1 + 1900
)

func Split(unix int64, loc *time.Location) (Fields, error) {
	f, _, _, ok := split(unix, loc)
	if !ok {
		return Fields{}, errDate
	}
	return f, nil
}
