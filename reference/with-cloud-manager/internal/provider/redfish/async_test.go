package redfish

import (
	"net/http"
	"testing"
	"time"
)

func TestObservationNotBefore(t *testing.T) {
	now := time.Now().UTC()
	date := now.Truncate(time.Second).Add(2 * time.Minute)
	for _, test := range []struct {
		name, header string
		want         time.Time
	}{
		{name: "seconds", header: " 120 ", want: now.Add(2 * time.Minute)},
		{name: "HTTP date", header: date.Format(http.TimeFormat), want: date},
		{name: "bounded delay", header: "100000", want: now.Add(24 * time.Hour)},
		{name: "invalid", header: "tomorrow"},
		{name: "past", header: now.Add(-time.Minute).Format(http.TimeFormat)},
		{name: "missing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			res := &http.Response{Header: http.Header{}}
			res.Header.Set("Retry-After", test.header)
			got := observationNotBefore(res)
			if test.want.IsZero() {
				if !got.IsZero() {
					t.Fatalf("invalid hint deferred observation until %s", got)
				}
				return
			}
			if got.IsZero() || got.Sub(test.want).Abs() > time.Second {
				t.Fatalf("observation not before %s, want %s", got, test.want)
			}
		})
	}
}
