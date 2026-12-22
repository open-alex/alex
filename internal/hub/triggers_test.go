package hub

import (
	"testing"
	"time"
)

// Each case starts at after and checks the following runs one by one.
func TestCronNextInLocalTime(t *testing.T) {
	for _, tc := range []struct {
		name, zone, expr, after string
		want                    []string
	}{
		{"daily", "UTC", "0 9 * * *", "2026-12-22T21:00:00Z",
			[]string{"2026-12-23T09:00:00Z", "2026-12-24T09:00:00Z"}},
		{"daily", "Asia/Shanghai", "0 9 * * *", "2026-12-22T21:00:00+08:00",
			[]string{"2026-12-23T09:00:00+08:00", "2026-12-24T09:00:00+08:00"}},
		{"daily", "Asia/Kolkata", "0 9 * * *", "2026-12-22T21:00:00+05:30",
			[]string{"2026-12-23T09:00:00+05:30", "2026-12-24T09:00:00+05:30"}},
		{"daily", "America/New_York", "0 9 * * *", "2026-12-22T21:00:00-05:00",
			[]string{"2026-12-23T09:00:00-05:00", "2026-12-24T09:00:00-05:00"}},

		// Monday and the 1st in local time, while UTC is still on the day before.
		{"monday night", "Asia/Shanghai", "30 1 * * 1", "2026-12-22T21:00:00+08:00",
			[]string{"2026-12-28T01:30:00+08:00", "2027-01-04T01:30:00+08:00"}},
		{"first of the month", "Asia/Shanghai", "0 1 1 * *", "2026-12-22T21:00:00+08:00",
			[]string{"2027-01-01T01:00:00+08:00", "2027-02-01T01:00:00+08:00"}},

		{"hourly", "Asia/Kolkata", "@hourly", "2026-12-22T21:10:00+05:30",
			[]string{"2026-12-22T22:00:00+05:30", "2026-12-22T23:00:00+05:30", "2026-12-23T00:00:00+05:30"}},
		{"midnight", "Asia/Shanghai", "@daily", "2026-12-22T21:00:00+08:00",
			[]string{"2026-12-23T00:00:00+08:00", "2026-12-24T00:00:00+08:00"}},
		{"every", "Asia/Shanghai", "@every 90m", "2026-12-22T21:10:00+08:00",
			[]string{"2026-12-22T22:40:00+08:00"}},

		{"daily across DST start", "America/New_York", "0 9 * * *", "2026-03-07T10:00:00-05:00",
			[]string{"2026-03-08T09:00:00-04:00", "2026-03-09T09:00:00-04:00"}},
		{"daily across DST end", "America/New_York", "0 9 * * *", "2026-10-31T10:00:00-04:00",
			[]string{"2026-11-01T09:00:00-05:00", "2026-11-02T09:00:00-05:00"}},
		{"skipped time runs one hour later", "America/New_York", "30 2 * * *", "2026-03-07T10:00:00-05:00",
			[]string{"2026-03-08T03:30:00-04:00", "2026-03-09T02:30:00-04:00"}},
		{"skipped time runs one hour later", "Europe/Berlin", "30 2 * * *", "2026-03-28T10:00:00+01:00",
			[]string{"2026-03-29T03:30:00+02:00", "2026-03-30T02:30:00+02:00"}},
		{"repeated time runs once", "America/New_York", "30 1 * * *", "2026-10-31T10:00:00-04:00",
			[]string{"2026-11-01T01:30:00-04:00", "2026-11-02T01:30:00-05:00"}},
		{"hourly keeps running in the repeated hour", "America/New_York", "0 * * * *", "2026-11-01T00:30:00-04:00",
			[]string{"2026-11-01T01:00:00-04:00", "2026-11-01T01:00:00-05:00", "2026-11-01T02:00:00-05:00"}},
		{"day without midnight", "America/Santiago", "0 0 6 9 *", "2026-09-01T10:00:00-04:00",
			[]string{"2026-09-06T01:00:00-03:00"}},
	} {
		t.Run(tc.zone+"/"+tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			at, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			at = at.In(loc)
			for _, want := range tc.want {
				if at, err = ParseCronNext(tc.expr, at); err != nil {
					t.Fatal(err)
				}
				if got := at.Format(time.RFC3339); got != want {
					t.Fatalf("%s: got %s, want %s", tc.expr, got, want)
				}
			}
		})
	}
}
