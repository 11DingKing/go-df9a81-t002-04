// Package clean turns a stream of heterogeneous model.RawRecord values into a
// deterministic slice of model.CleanRecord values on the configured target
// granularity. Every discard is reported as a cleaning Event so that nothing
// is silently dropped, and every unrecoverable problem (unknown unit, percent
// without an anchor total, conflicting duplicates, insufficient caliber) is a
// located error.
package clean

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"evanalysis/internal/config"
	"evanalysis/internal/model"
)

// EventKind enumerates the non-fatal cleaning decisions that are reported.
type EventKind string

const (
	EventDuplicate           EventKind = "duplicate"             // exact duplicate dropped
	EventCaliber             EventKind = "caliber"               // period rejected as inconsistent
	EventMissingZero         EventKind = "missing_zero"          // missing value treated as zero
	EventSemiannualOnMonthly EventKind = "semiannual_on_monthly" // semiannual record dropped on monthly target
	EventWindow              EventKind = "window"                // record outside selected window
	EventConflictDropped     EventKind = "conflict_dropped"      // semiannual dropped in favour of monthly aggregate
	EventOutOfScope          EventKind = "out_of_scope"          // country not in selection
)

// Event is a single reported cleaning decision.
type Event struct {
	Kind    EventKind `json:"kind"`
	Country string    `json:"country"`
	Period  string    `json:"period"`
	Detail  string    `json:"detail"`
}

// Result is the output of the cleaning stage.
type Result struct {
	Records []model.CleanRecord
	Events  []Event
}

// ErrMissingValue is returned when the missing-value strategy is "error".
type ErrMissingValue struct {
	Source  string
	Row     int
	Country string
	Period  string
}

func (e *ErrMissingValue) Error() string {
	return fmt.Sprintf("%s: row %d: missing value for %s %s", e.Source, e.Row, e.Country, e.Period)
}

// ErrPercentNoTotal is returned when a percent record has no volume anchor.
type ErrPercentNoTotal struct {
	Source  string
	Row     int
	Country string
	Period  string
}

func (e *ErrPercentNoTotal) Error() string {
	return fmt.Sprintf("%s: row %d: percent record for %s %s has no volume total to anchor against", e.Source, e.Row, e.Country, e.Period)
}

// ErrConflictDuplicate is returned when two records share a key but disagree.
type ErrConflictDuplicate struct {
	Source  string
	Row     int
	Country string
	Period  string
	Detail  string
}

func (e *ErrConflictDuplicate) Error() string {
	return fmt.Sprintf("%s: row %d: conflicting duplicate for %s %s: %s", e.Source, e.Row, e.Country, e.Period, e.Detail)
}

// normRec is an intermediate, unit-normalized record.
type normRec struct {
	source     string
	row        int
	country    string
	period     string
	freq       model.Frequency
	year       int
	slot       int
	metric     model.Metric
	powertrain model.Powertrain
	vehicles   float64
	share      float64 // valid when isPercent
	isPercent  bool
}

// Clean runs the full cleaning pipeline. It is deterministic: the same inputs
// and config always yield identical Records and Events.
func Clean(raw []model.RawRecord, cfg config.Config) (Result, error) {
	if err := cfg.Validate(); err != nil {
		return Result{}, err
	}
	res := Result{}

	// Stage 1: country filter.
	allowed := make(map[string]bool, len(cfg.Countries))
	for _, c := range cfg.Countries {
		allowed[c] = true
	}
	filtered := make([]model.RawRecord, 0, len(raw))
	for _, r := range raw {
		if !allowed[r.Country] {
			res.Events = append(res.Events, Event{Kind: EventOutOfScope, Country: r.Country, Period: r.Period, Detail: "country not in selection"})
			continue
		}
		filtered = append(filtered, r)
	}

	// Stage 2: missing-value strategy.
	for i := range filtered {
		r := &filtered[i]
		if !r.Missing {
			continue
		}
		switch cfg.Cleaning.MissingStrategy {
		case "zero":
			r.Value = 0
			r.Missing = false
			r.Unit = model.UnitUnits
			res.Events = append(res.Events, Event{Kind: EventMissingZero, Country: r.Country, Period: r.Period, Detail: fmt.Sprintf("%s/%s", r.Metric, r.Powertrain)})
		case "error":
			return Result{}, &ErrMissingValue{Source: r.Source, Row: r.RowNumber, Country: r.Country, Period: r.Period}
		}
	}

	// Stage 3: exact-duplicate detection on the raw key.
	filtered, dups, err := dedupExact(filtered, cfg)
	if err != nil {
		return Result{}, err
	}
	res.Events = append(res.Events, dups...)

	// Stage 4: unit normalization.
	norms, err := normalizeUnits(filtered, cfg)
	if err != nil {
		return Result{}, err
	}

	// Stage 5: resolve percent records against same-period volume totals.
	norms, err = resolvePercent(norms, &res)
	if err != nil {
		return Result{}, err
	}

	// Stage 6: time alignment to the target granularity.
	aligned, err := alignTime(norms, cfg, &res)
	if err != nil {
		return Result{}, err
	}

	// Stage 7: caliber consistency check per (country, year, slot, metric).
	aligned, calEvents := caliberCheck(aligned, cfg)
	res.Events = append(res.Events, calEvents...)

	// Stage 8: compute shares from totals and build CleanRecords.
	records := computeShares(aligned, cfg)

	// Stage 9: window filter.
	records, winEvents := applyWindow(records, cfg)
	res.Events = append(res.Events, winEvents...)

	// Stage 10: deterministic sort.
	sort.SliceStable(records, func(i, j int) bool { return records[i].Less(records[j]) })

	res.Records = records
	sortEvents(res.Events)
	return res, nil
}

// dedupExact removes records that share (country, period, metric, powertrain)
// and the same (value, unit). Conflicting values for the same key are a located
// error so that data-integrity problems are never silently resolved.
func dedupExact(in []model.RawRecord, cfg config.Config) ([]model.RawRecord, []Event, error) {
	if !cfg.Cleaning.DropDuplicates {
		return in, nil, nil
	}
	type key struct {
		country, period string
		metric          model.Metric
		powertrain      model.Powertrain
	}
	type seen struct {
		rec model.RawRecord
	}
	seenMap := make(map[key]seen, len(in))
	out := make([]model.RawRecord, 0, len(in))
	var events []Event
	for _, r := range in {
		k := key{r.Country, r.Period, r.Metric, r.Powertrain}
		if prev, ok := seenMap[k]; ok {
			if prev.rec.Value == r.Value && prev.rec.Unit == r.Unit {
				events = append(events, Event{Kind: EventDuplicate, Country: r.Country, Period: r.Period, Detail: fmt.Sprintf("dropped duplicate from %s row %d", r.Source, r.RowNumber)})
				continue
			}
			return nil, nil, &ErrConflictDuplicate{
				Source: r.Source, Row: r.RowNumber, Country: r.Country, Period: r.Period,
				Detail: fmt.Sprintf("value %.4g %s (%s row %d) vs %.4g %s (%s row %d)",
					r.Value, r.Unit, r.Source, r.RowNumber,
					prev.rec.Value, prev.rec.Unit, prev.rec.Source, prev.rec.RowNumber),
			}
		}
		seenMap[k] = seen{rec: r}
		out = append(out, r)
	}
	return out, events, nil
}

// normalizeUnits converts each record's value into base vehicles, deferring
// percent records (which need an anchor) by recording their share.
func normalizeUnits(in []model.RawRecord, cfg config.Config) ([]normRec, error) {
	out := make([]normRec, 0, len(in))
	for _, r := range in {
		pp, err := model.ParsePeriod(r.Period)
		if err != nil {
			return nil, fmt.Errorf("%s: row %d: %w", r.Source, r.RowNumber, err)
		}
		nr := normRec{
			source: r.Source, row: r.RowNumber, country: r.Country, period: r.Period,
			freq: r.Frequency, year: pp.Year, metric: r.Metric, powertrain: r.Powertrain,
		}
		if r.Unit == model.UnitPercent {
			nr.isPercent = true
			nr.share = r.Value / 100.0
		} else {
			fac, err := cfg.FactorFor(r.Unit)
			if err != nil {
				return nil, &model.ErrBadUnit{Source: r.Source, Row: r.RowNumber, Unit: string(r.Unit), Country: r.Country}
			}
			nr.vehicles = r.Value * fac
		}
		nr.slot = slotFor(pp, cfg.Target)
		out = append(out, nr)
	}
	return out, nil
}

// slotFor returns the within-year slot on the target granularity.
func slotFor(pp model.ParsedPeriod, target model.Frequency) int {
	if target == model.FrequencyMonthly {
		return pp.Month
	}
	return pp.Half
}

// resolvePercent turns percent records into vehicle counts using the volume
// total recorded for the same (country, period, metric).
func resolvePercent(in []normRec, res *Result) ([]normRec, error) {
	_ = res
	totals := make(map[string]float64)
	for _, n := range in {
		if n.isPercent || n.powertrain != model.PowertrainTotal {
			continue
		}
		k := n.country + "|" + n.period + "|" + string(n.metric)
		totals[k] = n.vehicles
	}
	out := make([]normRec, 0, len(in))
	for _, n := range in {
		if !n.isPercent {
			out = append(out, n)
			continue
		}
		k := n.country + "|" + n.period + "|" + string(n.metric)
		total, ok := totals[k]
		if !ok {
			return nil, &ErrPercentNoTotal{Source: n.source, Row: n.row, Country: n.country, Period: n.period}
		}
		n.vehicles = total * n.share
		out = append(out, n)
	}
	return out, nil
}

// alignTime aggregates records onto the target granularity. Monthly records are
// summed into a half when the target is semiannual; semiannual records on a
// monthly target are dropped as caliber-inconsistent.
func alignTime(in []normRec, cfg config.Config, res *Result) ([]normRec, error) {
	type key struct {
		country string
		year    int
		slot    int
		metric  model.Metric
		pt      model.Powertrain
	}
	groups := make(map[key][]normRec)
	order := make([]key, 0)
	for _, n := range in {
		k := key{n.country, n.year, n.slot, n.metric, n.powertrain}
		if n.freq == model.FrequencySemiannual && cfg.Target == model.FrequencyMonthly {
			res.Events = append(res.Events, Event{Kind: EventSemiannualOnMonthly, Country: n.country, Period: n.period, Detail: "semiannual record cannot be split to monthly"})
			continue
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], n)
	}
	out := make([]normRec, 0, len(in))
	for _, k := range order {
		group := groups[k]
		var hasMonthly, hasSemi bool
		var sumVeh float64
		for _, n := range group {
			if n.freq == model.FrequencySemiannual && cfg.Target == model.FrequencySemiannual {
				hasSemi = true
			} else {
				hasMonthly = true
			}
			sumVeh += n.vehicles
		}
		if hasSemi && hasMonthly {
			if cfg.Cleaning.PreferGranular {
				sumVeh = 0
				for _, n := range group {
					if n.freq != model.FrequencySemiannual {
						sumVeh += n.vehicles
					} else {
						res.Events = append(res.Events, Event{Kind: EventConflictDropped, Country: k.country, Period: n.period, Detail: "dropped semiannual in favour of monthly aggregate"})
					}
				}
			} else {
				return nil, &ErrConflictDuplicate{
					Source: group[0].source, Row: group[0].row, Country: k.country,
					Period: group[0].period, Detail: "conflicting monthly and semiannual values for same key",
				}
			}
		}
		first := group[0]
		first.vehicles = sumVeh
		first.period = periodLabel(first.year, k.slot, cfg.Target)
		out = append(out, first)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].country != out[j].country {
			return out[i].country < out[j].country
		}
		if out[i].year != out[j].year {
			return out[i].year < out[j].year
		}
		if out[i].slot != out[j].slot {
			return out[i].slot < out[j].slot
		}
		return out[i].metric < out[j].metric
	})
	return out, nil
}

// periodLabel reconstructs a canonical period string for the target granularity.
func periodLabel(year, slot int, target model.Frequency) string {
	if target == model.FrequencyMonthly {
		return fmt.Sprintf("%04d-%02d", year, slot)
	}
	return fmt.Sprintf("%04d-H%d", year, slot)
}

// caliberCheck rejects a whole (country, year, slot, metric) group when the
// reported total disagrees with the sum of its powertrain components beyond the
// configured tolerance.
func caliberCheck(in []normRec, cfg config.Config) ([]normRec, []Event) {
	type key struct {
		country string
		year    int
		slot    int
		metric  model.Metric
	}
	groups := make(map[key][]normRec)
	order := make([]key, 0)
	for _, n := range in {
		k := key{n.country, n.year, n.slot, n.metric}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], n)
	}
	var out []normRec
	var events []Event
	for _, k := range order {
		g := groups[k]
		var total, compSum float64
		hasTotal := false
		compCount := 0
		for _, n := range g {
			if n.powertrain == model.PowertrainTotal {
				total = n.vehicles
				hasTotal = true
			} else {
				compSum += n.vehicles
				compCount++
			}
		}
		bad := false
		if hasTotal && compCount > 0 && compSum > 0 {
			rel := math.Abs(total-compSum) / compSum
			if rel > cfg.Cleaning.CaliberTolerance {
				bad = true
				events = append(events, Event{Kind: EventCaliber, Country: k.country, Period: periodLabel(k.year, k.slot, cfg.Target), Detail: fmt.Sprintf("total %.0f vs components %.0f (rel %.3f > %.3f)", total, compSum, rel, cfg.Cleaning.CaliberTolerance)})
			}
		}
		if !bad {
			out = append(out, g...)
		}
	}
	return out, events
}

// computeShares derives each powertrain's share from the period total and
// rounds vehicle counts to integers.
func computeShares(in []normRec, cfg config.Config) []model.CleanRecord {
	type key struct {
		country string
		year    int
		slot    int
		metric  model.Metric
	}
	totals := make(map[key]float64)
	for _, n := range in {
		if n.powertrain == model.PowertrainTotal {
			totals[key{n.country, n.year, n.slot, n.metric}] = n.vehicles
		}
	}
	out := make([]model.CleanRecord, 0, len(in))
	for _, n := range in {
		vehicles := int(math.Round(n.vehicles))
		share := 0.0
		if n.powertrain == model.PowertrainTotal {
			share = 1.0
		} else if t, ok := totals[key{n.country, n.year, n.slot, n.metric}]; ok && t > 0 {
			share = n.vehicles / t
		} else if n.isPercent {
			share = n.share
		}
		out = append(out, model.CleanRecord{
			Country: n.country, Year: n.year, Slot: n.slot, Gran: cfg.Target,
			Metric: n.metric, Powertrain: n.powertrain, Vehicles: vehicles, Share: share,
		})
	}
	return out
}

// applyWindow drops records whose canonical period falls outside [Start, End].
func applyWindow(in []model.CleanRecord, cfg config.Config) ([]model.CleanRecord, []Event) {
	out := make([]model.CleanRecord, 0, len(in))
	var events []Event
	for _, c := range in {
		p := periodLabel(c.Year, c.Slot, cfg.Target)
		if model.ComparePeriods(p, cfg.TimeWindow.Start) < 0 || model.ComparePeriods(p, cfg.TimeWindow.End) > 0 {
			events = append(events, Event{Kind: EventWindow, Country: c.Country, Period: p, Detail: "outside selected window"})
			continue
		}
		out = append(out, c)
	}
	return out, events
}

// sortEvents gives Events a stable, reproducible order.
func sortEvents(events []Event) {
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Kind != events[j].Kind {
			return events[i].Kind < events[j].Kind
		}
		if events[i].Country != events[j].Country {
			return events[i].Country < events[j].Country
		}
		if events[i].Period != events[j].Period {
			return events[i].Period < events[j].Period
		}
		return events[i].Detail < events[j].Detail
	})
}

// String renders an Event for human-readable logs and reports.
func (e Event) String() string {
	return fmt.Sprintf("[%s] %s %s: %s", e.Kind, e.Country, e.Period, e.Detail)
}

// EventsText renders all events, one per line.
func (r Result) EventsText() string {
	var b strings.Builder
	for _, e := range r.Events {
		fmt.Fprintln(&b, e.String())
	}
	return b.String()
}
