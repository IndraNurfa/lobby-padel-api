package analytics

import (
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

const (
	defaultDays = 30
	maxDays     = 366
)

// params is the query every analytics endpoint takes. Each generated
// parameter struct converts to it.
type params struct{ From, To, Granularity *string }

// period is a checked query: venue local dates, both ends included.
type period struct{ From, To, Granularity string }

func invalid(field, message string) error {
	return problem.Validation(problem.FieldError{Field: field, Code: "invalid", Message: message})
}

// parsePeriod applies the defaults (the last 30 days ending today at the
// venue, by day) and refuses a range that is reversed or longer than 366 days.
func parsePeriod(now time.Time, p params) (period, error) {
	date := func(field string, s *string, def time.Time) (time.Time, error) {
		if s == nil || *s == "" {
			return def, nil
		}
		d, err := time.Parse(time.DateOnly, *s)
		if err != nil {
			return d, invalid(field, "Use a date as YYYY-MM-DD.")
		}
		return d, nil
	}
	y, m, d := now.In(clock.Jakarta).Date()
	// Calendar arithmetic is done on UTC midnights.
	to, err := date("to", p.To, time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return period{}, err
	}
	from, err := date("from", p.From, to.AddDate(0, 0, 1-defaultDays))
	if err != nil {
		return period{}, err
	}
	switch {
	case from.Year() < 1: // PostgreSQL has no year 0
		return period{}, invalid("from", "The date is out of range.")
	case from.After(to):
		return period{}, invalid("from", "from must not be after to.")
	case to.After(from.AddDate(0, 0, maxDays-1)):
		return period{}, invalid("to", "The range may not be longer than 366 days.")
	}
	gran := "day"
	if p.Granularity != nil && *p.Granularity != "" {
		gran = *p.Granularity
	}
	if gran != "day" && gran != "week" && gran != "month" {
		return period{}, invalid("granularity", "Use day, week or month.")
	}
	return period{from.Format(time.DateOnly), to.Format(time.DateOnly), gran}, nil
}
