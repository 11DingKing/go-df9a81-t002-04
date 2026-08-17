package model

import (
	"fmt"
	"strconv"
)

// ParsedPeriod is the decomposition of a period string.
type ParsedPeriod struct {
	Year  int
	Half  int // 1 or 2 for semiannual; 0 when only a month is known
	Month int // 1..12 for monthly; 0 when only a half is known
	Freq  Frequency
}

// ParsePeriod parses "YYYY-MM" (monthly) or "YYYY-H1"/"YYYY-H2" (semiannual).
// It returns an error describing the malformed input so callers can attach a
// source row.
func ParsePeriod(p string) (ParsedPeriod, error) {
	if len(p) != 7 || p[4] != '-' {
		return ParsedPeriod{}, fmt.Errorf("malformed period %q", p)
	}
	year, err := strconv.Atoi(p[0:4])
	if err != nil {
		return ParsedPeriod{}, fmt.Errorf("malformed period %q: %w", p, err)
	}
	suf := p[5:]
	if suf[0] == 'H' {
		switch suf {
		case "H1":
			return ParsedPeriod{Year: year, Half: 1, Freq: FrequencySemiannual}, nil
		case "H2":
			return ParsedPeriod{Year: year, Half: 2, Freq: FrequencySemiannual}, nil
		}
		return ParsedPeriod{}, fmt.Errorf("malformed period %q: bad half", p)
	}
	m, err := strconv.Atoi(suf)
	if err != nil || m < 1 || m > 12 {
		return ParsedPeriod{}, fmt.Errorf("malformed period %q: bad month", p)
	}
	pp := ParsedPeriod{Year: year, Month: m, Freq: FrequencyMonthly}
	if m <= 6 {
		pp.Half = 1
	} else {
		pp.Half = 2
	}
	return pp, nil
}

// ComparePeriods orders two period strings by (year, then half, then month).
// Monthly periods sort before semiannual periods within the same half because
// they carry finer information; this ordering is only used for window checks.
func ComparePeriods(a, b string) int {
	pa, errA := ParsePeriod(a)
	pb, errB := ParsePeriod(b)
	if errA != nil || errB != nil {
		// Fall back to lexical comparison for unparseable strings.
		if a == b {
			return 0
		}
		if a < b {
			return -1
		}
		return 1
	}
	if pa.Year != pb.Year {
		return pa.Year - pb.Year
	}
	if pa.Half != pb.Half {
		return pa.Half - pb.Half
	}
	// Same half: a monthly (month>0) is "smaller" than a pure semiannual.
	switch {
	case pa.Month == pb.Month:
		return 0
	case pb.Month == 0:
		return -1
	case pa.Month == 0:
		return 1
	default:
		return pa.Month - pb.Month
	}
}
