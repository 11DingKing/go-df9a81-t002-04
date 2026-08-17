package clean

import (
	"errors"
	"testing"

	"evanalysis/internal/config"
	"evanalysis/internal/model"
)

// rec builds a RawRecord with sane defaults for tests.
func rec(country, period string, freq model.Frequency, metric model.Metric, pt model.Powertrain, val float64, unit model.Unit) model.RawRecord {
	return model.RawRecord{
		Source: "test", RowNumber: 1, Country: country, Period: period,
		Frequency: freq, Metric: metric, Powertrain: pt, Value: val, Unit: unit,
	}
}

func twoCountryConfig() config.Config {
	c := config.Default()
	c.Countries = []string{"France", "Germany"}
	c.TimeWindow = model.TimeWindow{Start: "2023-H1", End: "2024-H2"}
	c.Target = model.FrequencySemiannual
	c.Stats.MinSample = 2
	return c
}

// syntheticBase is a small, internally-consistent dataset: two countries, two
// semiannual periods, units and thousands mixed.
func syntheticBase() []model.RawRecord {
	var r []model.RawRecord
	// France, units.
	fr := []struct {
		period                string
		total, bev, phev, ice float64
	}{
		{"2023-H1", 1000, 100, 200, 700},
		{"2024-H1", 1100, 150, 200, 750},
	}
	for _, p := range fr {
		r = append(r, rec("France", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainTotal, p.total, model.UnitUnits))
		r = append(r, rec("France", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainBEV, p.bev, model.UnitUnits))
		r = append(r, rec("France", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainPHEV, p.phev, model.UnitUnits))
		r = append(r, rec("France", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainICE, p.ice, model.UnitUnits))
	}
	// Germany, thousands.
	de := []struct {
		period                string
		total, bev, phev, ice float64
	}{
		{"2023-H1", 2.0, 0.2, 0.4, 1.4},
		{"2024-H1", 2.2, 0.33, 0.44, 1.43},
	}
	for _, p := range de {
		r = append(r, rec("Germany", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainTotal, p.total, model.UnitThousands))
		r = append(r, rec("Germany", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainBEV, p.bev, model.UnitThousands))
		r = append(r, rec("Germany", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainPHEV, p.phev, model.UnitThousands))
		r = append(r, rec("Germany", p.period, model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainICE, p.ice, model.UnitThousands))
	}
	return r
}

func TestCleanFullPipeline(t *testing.T) {
	cfg := twoCountryConfig()
	cr, err := Clean(syntheticBase(), cfg)
	if err != nil {
		t.Fatalf("Clean error: %v", err)
	}
	// 2 countries x 2 periods x 4 powertrains = 16 records.
	if len(cr.Records) != 16 {
		t.Fatalf("expected 16 clean records, got %d", len(cr.Records))
	}
	// France 2023-H1 BEV penetration = 100/1000 = 0.1.
	var france2023bev model.CleanRecord
	for _, c := range cr.Records {
		if c.Country == "France" && c.Year == 2023 && c.Slot == 1 && c.Powertrain == model.PowertrainBEV {
			france2023bev = c
		}
	}
	if france2023bev.Share < 0.099 || france2023bev.Share > 0.101 {
		t.Errorf("France 2023-H1 BEV share = %.4f, want ~0.1", france2023bev.Share)
	}
	// Germany 2024-H1 total vehicles = 2.2 * 1000 = 2200.
	var de2024total model.CleanRecord
	for _, c := range cr.Records {
		if c.Country == "Germany" && c.Year == 2024 && c.Slot == 1 && c.Powertrain == model.PowertrainTotal {
			de2024total = c
		}
	}
	if de2024total.Vehicles != 2200 {
		t.Errorf("Germany 2024-H1 total = %d, want 2200", de2024total.Vehicles)
	}
}

func TestCleanExactDuplicateDropped(t *testing.T) {
	cfg := twoCountryConfig()
	raw := append([]model.RawRecord{}, syntheticBase()...)
	// Add an exact duplicate of France 2023-H1 total.
	raw = append(raw, rec("France", "2023-H1", model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainTotal, 1000, model.UnitUnits))
	cr, err := Clean(raw, cfg)
	if err != nil {
		t.Fatalf("Clean error: %v", err)
	}
	var dups int
	for _, e := range cr.Events {
		if e.Kind == EventDuplicate {
			dups++
		}
	}
	if dups != 1 {
		t.Errorf("expected 1 duplicate event, got %d", dups)
	}
	// Still 16 records: duplicate does not add a record.
	if len(cr.Records) != 16 {
		t.Errorf("expected 16 records after dup, got %d", len(cr.Records))
	}
}

func TestCleanConflictDuplicateErrors(t *testing.T) {
	cfg := twoCountryConfig()
	raw := append([]model.RawRecord{}, syntheticBase()...)
	// Same key, different value -> conflict.
	raw = append(raw, rec("France", "2023-H1", model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainTotal, 9999, model.UnitUnits))
	_, err := Clean(raw, cfg)
	var e *ErrConflictDuplicate
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrConflictDuplicate, got %v", err)
	}
}

func TestCleanMissingZero(t *testing.T) {
	cfg := twoCountryConfig()
	cfg.Cleaning.MissingStrategy = "zero"
	raw := append([]model.RawRecord{}, syntheticBase()...)
	// Zero out the France 2023-H1 BEV value and mark missing.
	for i := range raw {
		if raw[i].Country == "France" && raw[i].Period == "2023-H1" && raw[i].Powertrain == model.PowertrainBEV {
			raw[i].Value = 0
			raw[i].Missing = true
		}
	}
	cr, err := Clean(raw, cfg)
	if err != nil {
		t.Fatalf("Clean error: %v", err)
	}
	var zeroed bool
	for _, e := range cr.Events {
		if e.Kind == EventMissingZero {
			zeroed = true
		}
	}
	if !zeroed {
		t.Error("expected a missing_zero event")
	}
}

func TestCleanMissingError(t *testing.T) {
	cfg := twoCountryConfig()
	cfg.Cleaning.MissingStrategy = "error"
	raw := append([]model.RawRecord{}, syntheticBase()...)
	for i := range raw {
		if raw[i].Country == "France" && raw[i].Period == "2023-H1" && raw[i].Powertrain == model.PowertrainBEV {
			raw[i].Value = 0
			raw[i].Missing = true
		}
	}
	_, err := Clean(raw, cfg)
	var e *ErrMissingValue
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrMissingValue, got %v", err)
	}
	if e.Country != "France" {
		t.Errorf("missing-value error country = %s, want France", e.Country)
	}
}

func TestCleanBadUnitLocated(t *testing.T) {
	cfg := twoCountryConfig()
	raw := append([]model.RawRecord{}, syntheticBase()...)
	for i := range raw {
		if raw[i].Country == "Germany" && raw[i].Period == "2024-H1" && raw[i].Powertrain == model.PowertrainTotal {
			raw[i].Unit = model.Unit("parsecs")
		}
	}
	_, err := Clean(raw, cfg)
	var e *model.ErrBadUnit
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrBadUnit, got %v", err)
	}
	if e.Country != "Germany" {
		t.Errorf("bad-unit error country = %s, want Germany", e.Country)
	}
}

func TestCleanPercentNoTotalErrors(t *testing.T) {
	cfg := twoCountryConfig()
	// A percent record whose period has no volume total anchor.
	raw := []model.RawRecord{
		rec("France", "2024-H1", model.FrequencySemiannual, model.MetricRegistrations, model.PowertrainBEV, 12.5, model.UnitPercent),
	}
	_, err := Clean(raw, cfg)
	var e *ErrPercentNoTotal
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrPercentNoTotal, got %v", err)
	}
}

func TestCleanCaliberInconsistentDropped(t *testing.T) {
	cfg := twoCountryConfig()
	raw := append([]model.RawRecord{}, syntheticBase()...)
	// Corrupt France 2024-H1 total so it disagrees with components.
	for i := range raw {
		if raw[i].Country == "France" && raw[i].Period == "2024-H1" && raw[i].Powertrain == model.PowertrainTotal {
			raw[i].Value = 5000 // components sum to 1100, far beyond 2% tolerance.
		}
	}
	cr, err := Clean(raw, cfg)
	if err != nil {
		t.Fatalf("Clean error: %v", err)
	}
	var cal int
	for _, e := range cr.Events {
		if e.Kind == EventCaliber {
			cal++
		}
	}
	if cal != 1 {
		t.Errorf("expected 1 caliber event, got %d", cal)
	}
	// France 2024-H1 records (4 powertrains) must be gone; 16 - 4 = 12.
	if len(cr.Records) != 12 {
		t.Errorf("expected 12 records after caliber drop, got %d", len(cr.Records))
	}
}

func TestCleanWindowFilter(t *testing.T) {
	cfg := twoCountryConfig()
	cfg.TimeWindow = model.TimeWindow{Start: "2024-H1", End: "2024-H2"}
	cr, err := Clean(syntheticBase(), cfg)
	if err != nil {
		t.Fatalf("Clean error: %v", err)
	}
	// Only 2024-H1 records survive: 2 countries x 1 period x 4 powertrains = 8.
	if len(cr.Records) != 8 {
		t.Errorf("expected 8 records after windowing, got %d", len(cr.Records))
	}
	for _, c := range cr.Records {
		if c.Year != 2024 {
			t.Errorf("record outside window survived: %+v", c)
		}
	}
}

func TestCleanDeterministic(t *testing.T) {
	cfg := twoCountryConfig()
	// Shuffle-like reordering should not change the output.
	rawA := append([]model.RawRecord{}, syntheticBase()...)
	rawB := make([]model.RawRecord, len(rawA))
	// Reverse copy.
	for i := range rawA {
		rawB[len(rawA)-1-i] = rawA[i]
	}
	ca, err := Clean(rawA, cfg)
	if err != nil {
		t.Fatal(err)
	}
	cb, err := Clean(rawB, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(ca.Records) != len(cb.Records) {
		t.Fatalf("record counts differ: %d vs %d", len(ca.Records), len(cb.Records))
	}
	for i := range ca.Records {
		if ca.Records[i] != cb.Records[i] {
			t.Errorf("record %d differs:\n %+v\n %+v", i, ca.Records[i], cb.Records[i])
		}
	}
}
