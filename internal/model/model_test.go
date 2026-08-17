package model

import (
	"sort"
	"testing"
)

func TestParsePeriodValid(t *testing.T) {
	cases := []struct {
		in   string
		want ParsedPeriod
	}{
		{"2024-03", ParsedPeriod{Year: 2024, Month: 3, Half: 1, Freq: FrequencyMonthly}},
		{"2024-09", ParsedPeriod{Year: 2024, Month: 9, Half: 2, Freq: FrequencyMonthly}},
		{"2024-H1", ParsedPeriod{Year: 2024, Half: 1, Freq: FrequencySemiannual}},
		{"2024-H2", ParsedPeriod{Year: 2024, Half: 2, Freq: FrequencySemiannual}},
	}
	for _, c := range cases {
		got, err := ParsePeriod(c.in)
		if err != nil {
			t.Fatalf("ParsePeriod(%q) error: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("ParsePeriod(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestParsePeriodInvalid(t *testing.T) {
	bad := []string{"", "2024", "2024-13", "2024-00", "2024-H3", "2024X01", "abc-def", "202401", "2024-1"}
	for _, b := range bad {
		if _, err := ParsePeriod(b); err == nil {
			t.Errorf("ParsePeriod(%q) expected error, got nil", b)
		}
	}
}

func TestComparePeriods(t *testing.T) {
	if got := ComparePeriods("2023-H2", "2024-H1"); got >= 0 {
		t.Errorf("2023-H2 < 2024-H1, got %d", got)
	}
	if got := ComparePeriods("2024-H1", "2024-H1"); got != 0 {
		t.Errorf("equal periods should compare 0, got %d", got)
	}
	if got := ComparePeriods("2024-H2", "2024-H1"); got <= 0 {
		t.Errorf("2024-H2 > 2024-H1, got %d", got)
	}
}

func TestUnitFactor(t *testing.T) {
	cases := []struct {
		u    Unit
		want float64
	}{
		{UnitUnits, 1},
		{UnitThousands, 1e3},
		{UnitKilo, 1e3},
		{UnitMillion, 1e6},
	}
	for _, c := range cases {
		got, err := UnitFactor(c.u)
		if err != nil {
			t.Fatalf("UnitFactor(%q) error: %v", c.u, err)
		}
		if got != c.want {
			t.Errorf("UnitFactor(%q) = %v, want %v", c.u, got, c.want)
		}
	}
	if _, err := UnitFactor(UnitPercent); err == nil {
		t.Error("UnitPercent must error (no absolute factor)")
	}
	if _, err := UnitFactor(Unit("parsecs")); err == nil {
		t.Error("unknown unit must error")
	}
}

func TestCleanRecordLess(t *testing.T) {
	recs := []CleanRecord{
		{Country: "Spain", Year: 2024, Slot: 1},
		{Country: "France", Year: 2023, Slot: 2},
		{Country: "France", Year: 2024, Slot: 1},
		{Country: "France", Year: 2023, Slot: 1},
	}
	want := []string{"France-2023-1", "France-2023-2", "France-2024-1", "Spain-2024-1"}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Less(recs[j]) })
	for i, r := range recs {
		got := r.Country + "-" + itoa(r.Year) + "-" + itoa(r.Slot)
		if got != want[i] {
			t.Errorf("order[%d] = %s, want %s", i, got, want[i])
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
