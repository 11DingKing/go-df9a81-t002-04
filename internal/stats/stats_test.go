package stats

import (
	"errors"
	"math"
	"testing"

	"evanalysis/internal/config"
	"evanalysis/internal/model"
)

func approxEq(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestNormCDF(t *testing.T) {
	if !approxEq(normCDF(0), 0.5, 1e-12) {
		t.Errorf("normCDF(0) = %v, want 0.5", normCDF(0))
	}
	if !approxEq(normCDF(1.96), 0.975, 1.5e-3) {
		t.Errorf("normCDF(1.96) = %v, want ~0.975", normCDF(1.96))
	}
	if !approxEq(normCDF(-1.96), 0.025, 1.5e-3) {
		t.Errorf("normCDF(-1.96) = %v, want ~0.025", normCDF(-1.96))
	}
}

func TestNormInv(t *testing.T) {
	if !approxEq(normInv(0.975), 1.959964, 1e-4) {
		t.Errorf("normInv(0.975) = %v, want ~1.96", normInv(0.975))
	}
	if !approxEq(normInv(0.5), 0, 1e-9) {
		t.Errorf("normInv(0.5) = %v, want 0", normInv(0.5))
	}
	// Symmetry.
	if !approxEq(normInv(0.025), -normInv(0.975), 1e-9) {
		t.Errorf("normInv symmetry failed")
	}
}

func TestZCriticalFor(t *testing.T) {
	if !approxEq(ZCriticalFor(0.95), 1.959964, 1e-4) {
		t.Errorf("ZCriticalFor(0.95) = %v, want ~1.96", ZCriticalFor(0.95))
	}
	if !approxEq(ZCriticalFor(0.99), 2.575829, 1e-3) {
		t.Errorf("ZCriticalFor(0.99) = %v, want ~2.576", ZCriticalFor(0.99))
	}
}

func TestTwoPropZ(t *testing.T) {
	// xA=100/1000 (0.1), xB=150/1000 (0.15). No continuity correction.
	z, p := twoPropZ(100, 1000, 150, 1000, false)
	// pA=0.1 < pB=0.15, so z carries a negative sign; magnitude ~3.38.
	if !approxEq(math.Abs(z), 3.3795, 0.02) {
		t.Errorf("|z| = %v, want ~3.38", math.Abs(z))
	}
	if z >= 0 {
		t.Errorf("z should be negative when rateA < rateB, got %v", z)
	}
	if p >= 0.001 || p > 0.01 {
		t.Errorf("p = %v, want in (0.001, 0.01)", p)
	}
	// Degenerate case: both proportions identical and pooled = 0 -> undefined.
	zd, pd := twoPropZ(0, 1000, 0, 1000, false)
	if zd != 0 || pd != 1 {
		t.Errorf("degenerate z-test = (%v,%v), want (0,1)", zd, pd)
	}
}

func TestPValueForZ(t *testing.T) {
	if !approxEq(PValueForZ(0), 1.0, 1e-12) {
		t.Errorf("PValueForZ(0) = %v, want 1", PValueForZ(0))
	}
	if !approxEq(PValueForZ(1.96), 0.05, 3e-3) {
		t.Errorf("PValueForZ(1.96) = %v, want ~0.05", PValueForZ(1.96))
	}
}

// mk builds a CleanRecord.
func mk(country string, year, slot int, pt model.Powertrain, vehicles int) model.CleanRecord {
	return model.CleanRecord{Country: country, Year: year, Slot: slot, Gran: model.FrequencySemiannual, Metric: model.MetricRegistrations, Powertrain: pt, Vehicles: vehicles}
}

func sampleRecords() []model.CleanRecord {
	return []model.CleanRecord{
		mk("France", 2023, 1, model.PowertrainTotal, 1000),
		mk("France", 2023, 1, model.PowertrainBEV, 100),
		mk("France", 2023, 1, model.PowertrainPHEV, 200),
		mk("France", 2023, 1, model.PowertrainICE, 700),
		mk("France", 2024, 1, model.PowertrainTotal, 1100),
		mk("France", 2024, 1, model.PowertrainBEV, 150),
		mk("France", 2024, 1, model.PowertrainPHEV, 200),
		mk("France", 2024, 1, model.PowertrainICE, 750),
		mk("Germany", 2023, 1, model.PowertrainTotal, 2000),
		mk("Germany", 2023, 1, model.PowertrainBEV, 300),
		mk("Germany", 2023, 1, model.PowertrainPHEV, 400),
		mk("Germany", 2023, 1, model.PowertrainICE, 1300),
		mk("Germany", 2024, 1, model.PowertrainTotal, 2200),
		mk("Germany", 2024, 1, model.PowertrainBEV, 400),
		mk("Germany", 2024, 1, model.PowertrainPHEV, 440),
		mk("Germany", 2024, 1, model.PowertrainICE, 1360),
	}
}

func testConfig() config.Config {
	c := config.Default()
	c.Countries = []string{"France", "Germany"}
	c.Confidence = 0.95
	c.Stats.MinSample = 2
	c.Stats.ContinuityCorrection = false
	return c
}

func TestCompute(t *testing.T) {
	rep, err := Compute(sampleRecords(), testConfig())
	if err != nil {
		t.Fatalf("Compute error: %v", err)
	}
	// 2 countries x 2 periods = 4 penetrations.
	if len(rep.Penetrations) != 4 {
		t.Errorf("expected 4 penetrations, got %d", len(rep.Penetrations))
	}
	// France 2023-H1 penetration = 100/1000 = 0.1.
	for _, p := range rep.Penetrations {
		if p.Country == "France" && p.Year == 2023 {
			if !approxEq(p.Rate, 0.1, 1e-9) {
				t.Errorf("France 2023 rate = %v, want 0.1", p.Rate)
			}
		}
	}
	// YoY: France 2024 vs 2023 = (150-100)/100 = 0.5.
	if len(rep.YoYGrowths) != 2 {
		t.Errorf("expected 2 yoy rows, got %d", len(rep.YoYGrowths))
	}
	for _, y := range rep.YoYGrowths {
		if y.Country == "France" {
			if !approxEq(y.Growth, 0.5, 1e-9) {
				t.Errorf("France yoy = %v, want 0.5", y.Growth)
			}
		}
	}
	// Market share 2023-H1: total bev = 400; France = 0.25, Germany = 0.75.
	if len(rep.MarketShares) != 4 {
		t.Errorf("expected 4 market shares, got %d", len(rep.MarketShares))
	}
	for _, m := range rep.MarketShares {
		if m.Year == 2023 && m.Country == "France" {
			if !approxEq(m.Share, 0.25, 1e-9) {
				t.Errorf("France 2023 mkt share = %v, want 0.25", m.Share)
			}
		}
	}
	// Significance: 1 pair x 2 periods = 2 tests.
	if len(rep.Tests) != 2 {
		t.Errorf("expected 2 tests, got %d", len(rep.Tests))
	}
	for _, tt := range rep.Tests {
		if !tt.Significant {
			t.Errorf("expected test to be significant: %+v", tt)
		}
	}
}

func TestComputeInsufficientSample(t *testing.T) {
	cfg := testConfig()
	cfg.Stats.MinSample = 5 // only 2 periods exist
	_, err := Compute(sampleRecords(), cfg)
	var e *model.ErrInsufficientSample
	if !errors.As(err, &e) {
		t.Fatalf("expected ErrInsufficientSample, got %v", err)
	}
	if e.Have != 2 || e.Want != 5 {
		t.Errorf("insufficient sample have/want = %d/%d, want 2/5", e.Have, e.Want)
	}
}

func TestComputeDeterministic(t *testing.T) {
	cfg := testConfig()
	r1, err := Compute(sampleRecords(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := Compute(sampleRecords(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(r1.Penetrations) != len(r2.Penetrations) || len(r1.Tests) != len(r2.Tests) {
		t.Fatal("non-deterministic result counts")
	}
	for i := range r1.Tests {
		if r1.Tests[i] != r2.Tests[i] {
			t.Errorf("test %d differs", i)
		}
	}
}
