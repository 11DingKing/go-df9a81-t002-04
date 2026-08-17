package ingest

import (
	"errors"
	"strings"
	"testing"

	"evanalysis/internal/model"
)

func TestReaderAliases(t *testing.T) {
	// German-native headers should map via aliases.
	src := "land,zeitraum,frequenz,metrik,antrieb,wert,einheit\n" +
		"Germany,2024-H1,semiannual,registrations,bev,130,thousands\n"
	recs, err := Reader("mem", strings.NewReader(src))
	if err != nil {
		t.Fatalf("Reader error: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 record, got %d", len(recs))
	}
	r := recs[0]
	if r.Country != "Germany" || r.Period != "2024-H1" || r.Metric != model.MetricRegistrations {
		t.Errorf("unexpected record: %+v", r)
	}
	if r.Value != 130 || r.Unit != model.UnitThousands {
		t.Errorf("value/unit wrong: %v %q", r.Value, r.Unit)
	}
}

func TestReaderMissingValueIsMarked(t *testing.T) {
	src := "country,period,freq,metric,powertrain,value,unit\n" +
		"France,2024-01,monthly,registrations,bev,,units\n"
	recs, err := Reader("mem", strings.NewReader(src))
	if err != nil {
		t.Fatalf("Reader error: %v", err)
	}
	if !recs[0].Missing {
		t.Errorf("expected Missing=true for empty value")
	}
}

func TestReaderMissingColumn(t *testing.T) {
	src := "country,period,freq,metric,powertrain,value\n" // no unit
	_, err := Reader("mem", strings.NewReader(src))
	var e *model.ErrColumnMissing
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrColumnMissing, got %v", err)
	}
	if e.Source != "mem" || len(e.Columns) == 0 {
		t.Errorf("bad column-missing error: %+v", e)
	}
}

func TestReaderBadValueLocated(t *testing.T) {
	src := "country,period,freq,metric,powertrain,value,unit\n" +
		"France,2024-01,monthly,registrations,bev,notanumber,units\n"
	_, err := Reader("mem", strings.NewReader(src))
	var e *ErrBadValue
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrBadValue, got %v", err)
	}
	if e.Row != 2 || e.Source != "mem" {
		t.Errorf("bad value not located: %+v", e)
	}
}

func TestReaderBadPeriodFreqMismatch(t *testing.T) {
	src := "country,period,freq,metric,powertrain,value,unit\n" +
		"France,2024-H1,monthly,registrations,bev,10,units\n"
	_, err := Reader("mem", strings.NewReader(src))
	var e *ErrBadPeriod
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrBadPeriod, got %v", err)
	}
	if e.Row != 2 {
		t.Errorf("bad period not located at row 2: %+v", e)
	}
}

func TestReaderEmptyFile(t *testing.T) {
	_, err := Reader("mem", strings.NewReader("country,period,freq,metric,powertrain,value,unit\n"))
	if err == nil {
		t.Fatal("expected error for header-only file")
	}
}
