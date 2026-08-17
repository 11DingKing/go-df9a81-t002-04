package checkpoint

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"evanalysis/internal/clean"
	"evanalysis/internal/model"
	"evanalysis/internal/stats"
)

func TestMarkLoadNextStage(t *testing.T) {
	dir := t.TempDir()
	ck := New(filepath.Join(dir, "checkpoint.json"))
	if err := ck.Load(); err != nil {
		t.Fatal(err)
	}
	if ck.Done(StageIngest) {
		t.Error("fresh checkpoint should not have ingest done")
	}
	if ck.NextStage() != StageIngest {
		t.Errorf("NextStage = %s, want ingest", ck.NextStage())
	}
	if err := ck.Mark(StageIngest); err != nil {
		t.Fatal(err)
	}
	if err := ck.Mark(StageClean); err != nil {
		t.Fatal(err)
	}

	// Reload from disk to verify persistence.
	ck2 := New(filepath.Join(dir, "checkpoint.json"))
	if err := ck2.Load(); err != nil {
		t.Fatal(err)
	}
	if !ck2.Done(StageIngest) || !ck2.Done(StageClean) {
		t.Error("stages not persisted across reload")
	}
	if ck2.Done(StageStats) {
		t.Error("stats should not be done")
	}
	if ck2.NextStage() != StageStats {
		t.Errorf("NextStage = %s, want stats", ck2.NextStage())
	}
	if ck2.NextStageAfter(StageStats) != StageReport {
		t.Errorf("NextStageAfter(stats) = %s, want report", ck2.NextStageAfter(StageStats))
	}
}

func TestReset(t *testing.T) {
	dir := t.TempDir()
	ck := New(filepath.Join(dir, "checkpoint.json"))
	ck.Mark(StageIngest)
	ck.Mark(StageClean)
	ck.SetInputHash("abc")
	if err := ck.Reset(); err != nil {
		t.Fatal(err)
	}
	if ck.Done(StageIngest) || ck.InputHash() != "" {
		t.Error("Reset did not clear state")
	}
}

func TestInputHashDeterministicAndChangeDetecting(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.csv")
	p2 := filepath.Join(dir, "b.csv")
	os.WriteFile(p1, []byte("hello"), 0o644)
	os.WriteFile(p2, []byte("world"), 0o644)
	h1, err := HashInputs([]string{p1, p2})
	if err != nil {
		t.Fatal(err)
	}
	// Same inputs in different order must hash identically.
	h2, err := HashInputs([]string{p2, p1})
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Error("HashInputs must be order-independent")
	}
	// Modify a file -> hash changes.
	os.WriteFile(p1, []byte("hello!"), 0o644)
	h3, err := HashInputs([]string{p1, p2})
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h3 {
		t.Error("HashInputs must change when file content changes")
	}
}

func TestConcurrentMark(t *testing.T) {
	dir := t.TempDir()
	ck := New(filepath.Join(dir, "checkpoint.json"))
	if err := ck.Load(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	// All goroutines mark all stages + set a distinct raw count; this must not
	// race or corrupt the on-disk state.
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ck.Mark(StageIngest)
			ck.Mark(StageClean)
			ck.Mark(StageStats)
			ck.SetRawCount(n)
		}(i)
	}
	wg.Wait()
	ck2 := New(filepath.Join(dir, "checkpoint.json"))
	if err := ck2.Load(); err != nil {
		t.Fatal(err)
	}
	for _, s := range []Stage{StageIngest, StageClean, StageStats} {
		if !ck2.Done(s) {
			t.Errorf("stage %s not persisted after concurrent marks", s)
		}
	}
}

func TestResumeFromCheckpoint(t *testing.T) {
	dir := t.TempDir()
	ck := New(filepath.Join(dir, "checkpoint.json"))
	ck.Load()
	// Simulate ingest + clean completed, then a crash before stats.
	ck.Mark(StageIngest)
	ck.Mark(StageClean)

	// A new run resumes: it should detect stats as the next stage.
	ck2 := New(filepath.Join(dir, "checkpoint.json"))
	if err := ck2.Load(); err != nil {
		t.Fatal(err)
	}
	if next := ck2.NextStage(); next != StageStats {
		t.Fatalf("resume should start at stats, got %s", next)
	}
	// Completing stats then report finishes the run.
	ck2.Mark(StageStats)
	ck2.Mark(StageReport)
	if next := ck2.NextStage(); next != "" {
		t.Errorf("after all stages done, NextStage should be empty, got %s", next)
	}
}

func TestIntermediateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	raw := []model.RawRecord{
		{Source: "s", RowNumber: 2, Country: "France", Period: "2024-H1", Frequency: model.FrequencySemiannual, Metric: model.MetricRegistrations, Powertrain: model.PowertrainBEV, Value: 150, Unit: model.UnitUnits},
	}
	if err := SaveRaw(dir, raw); err != nil {
		t.Fatal(err)
	}
	got, err := LoadRaw(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Country != "France" || got[0].Value != 150 {
		t.Errorf("raw round-trip mismatch: %+v", got)
	}

	cr := clean.Result{
		Records: []model.CleanRecord{
			{Country: "France", Year: 2024, Slot: 1, Gran: model.FrequencySemiannual, Metric: model.MetricRegistrations, Powertrain: model.PowertrainBEV, Vehicles: 150, Share: 0.1},
		},
		Events: []clean.Event{{Kind: clean.EventDuplicate, Country: "France", Period: "2024-H1", Detail: "x"}},
	}
	if err := SaveClean(dir, cr); err != nil {
		t.Fatal(err)
	}
	gotCR, err := LoadClean(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotCR.Records) != 1 || len(gotCR.Events) != 1 {
		t.Errorf("clean round-trip mismatch: %+v", gotCR)
	}

	rep := stats.Report{Penetrations: []stats.Penetration{{Country: "France", Year: 2024, Slot: 1, BEV: 150, Total: 1500, Rate: 0.1}}, ZCritical: 1.96, Confidence: 0.95}
	if err := SaveReport(dir, rep); err != nil {
		t.Fatal(err)
	}
	gotRep, err := LoadReport(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotRep.Penetrations) != 1 || gotRep.Penetrations[0].BEV != 150 {
		t.Errorf("report round-trip mismatch: %+v", gotRep)
	}
}
