package protocol

import (
	"net/http"
	"strconv"
	"time"
)

// RetryAfter converts an HTTP delay or date to the earliest retry time.
// A missing or invalid header imposes no delay.
func RetryAfter(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseUint(value, 10, 63); err == nil && seconds <= uint64(1<<63-1)/uint64(time.Second) {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	t, err := http.ParseTime(value)
	if err != nil {
		return time.Time{}
	}
	return t
}
