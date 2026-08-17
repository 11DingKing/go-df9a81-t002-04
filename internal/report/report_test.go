package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"evanalysis/internal/clean"
	"evanalysis/internal/config"
	"evanalysis/internal/model"
	"evanalysis/internal/stats"
)

func sampleReport() stats.Report {
	return stats.Report{
		Confidence: 0.95, ZCritical: 1.96,
		Penetrations: []stats.Penetration{
			{Country: "France", Metric: model.MetricRegistrations, Year: 2024, Slot: 1, BEV: 150, Total: 1500, Rate: 0.1},
			{Country: "Germany", Metric: model.MetricRegistrations, Year: 2024, Slot: 1, BEV: 300, Total: 1500, Rate: 0.2},
		},
		YoYGrowths: []stats.YoYGrowth{
			{Country: "France", Metric: model.MetricRegistrations, Year: 2024, Slot: 1, BEV: 150, PriorBEV: 100, Growth: 0.5},
		},
		MarketShares: []stats.MarketShare{
			{Country: "France", Metric: model.MetricRegistrations, Year: 2024, Slot: 1, BEV: 150, TotalBEV: 450, Share: 0.333333},
		},
		Tests: []stats.SignificanceTest{
			{CountryA: "France", CountryB: "Germany", Metric: model.MetricRegistrations, Year: 2024, Slot: 1, RateA: 0.1, RateB: 0.2, NA: 1500, NB: 1500, Z: -2.4, PValue: 0.016, Significant: true},
		},
	}
}

func sampleClean() clean.Result {
	return clean.Result{
		Records: []model.CleanRecord{
			{Country: "France", Year: 2024, Slot: 1, Gran: model.FrequencySemiannual, Metric: model.MetricRegistrations, Powertrain: model.PowertrainBEV, Vehicles: 150, Share: 0.1},
		},
		Events: []clean.Event{{Kind: clean.EventDuplicate, Country: "France", Period: "2024-H1", Detail: "dup"}},
	}
}

func baseCfg(dir, format string) config.Config {
	c := config.Default()
	c.Output.Dir = dir
	c.Output.Format = format
	return c
}

func TestWriteCSVArtifacts(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir, sampleReport(), sampleClean(), baseCfg(dir, "csv")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"penetration.csv", "yoy_growth.csv", "market_share.csv", "significance.csv", "cleaning_events.txt", "penetration_chart.svg", "manifest.json", "config.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("missing artefact %s: %v", name, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "penetration.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "France,registrations,2024,1,150,1500") {
		t.Errorf("penetration.csv content unexpected:\n%s", data)
	}
}

func TestWriteJSONArtifacts(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir, sampleReport(), sampleClean(), baseCfg(dir, "json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tables.json")); err != nil {
		t.Fatalf("tables.json missing: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tables.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\"z_critical\": 1.96") {
		t.Errorf("tables.json missing z_critical:\n%s", data)
	}
}

func TestWriteSVGWellFormed(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir, sampleReport(), sampleClean(), baseCfg(dir, "csv")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "penetration_chart.svg"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.HasPrefix(s, "<svg") || !strings.HasSuffix(strings.TrimSpace(s), "</svg>") {
		t.Errorf("SVG not well-formed:\n%s", s)
	}
	if !strings.Contains(s, "France") || !strings.Contains(s, "Germany") {
		t.Errorf("SVG missing country legend")
	}
}

func TestWriteIdempotent(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	rep := sampleReport()
	cr := sampleClean()
	if err := Write(dir1, rep, cr, baseCfg(dir1, "csv")); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir2, rep, cr, baseCfg(dir2, "csv")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"penetration.csv", "significance.csv", "penetration_chart.svg"} {
		a, _ := os.ReadFile(filepath.Join(dir1, name))
		b, _ := os.ReadFile(filepath.Join(dir2, name))
		if string(a) != string(b) {
			t.Errorf("artefact %s not idempotent", name)
		}
	}
}
