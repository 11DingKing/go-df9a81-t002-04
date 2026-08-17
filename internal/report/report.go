// Package report renders the statistics and cleaning results into reproducible
// artefacts: comparison tables (CSV or JSON), an SVG bar chart of BEV
// penetration, a cleaning-events log and a copy of the configuration that
// produced them. All output is deterministic.
package report

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"evanalysis/internal/clean"
	"evanalysis/internal/config"
	"evanalysis/internal/model"
	"evanalysis/internal/stats"
)

// Write emits every artefact into dir. Existing files are overwritten only
// inside dir; the original input data is never touched.
func Write(dir string, rep stats.Report, cr clean.Result, cfg config.Config) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("report: mkdir %s: %w", dir, err)
	}
	if cfg.Output.Format == "json" {
		if err := writeJSONTables(dir, rep); err != nil {
			return err
		}
	} else {
		if err := writeCSVTables(dir, rep); err != nil {
			return err
		}
	}
	if err := writeEvents(dir, cr); err != nil {
		return err
	}
	if cfg.Output.Charts {
		if err := writePenetrationSVG(dir, rep); err != nil {
			return err
		}
	}
	if err := writeManifest(dir, rep, cr, cfg); err != nil {
		return err
	}
	if err := cfg.Save(filepath.Join(dir, "config.json")); err != nil {
		return err
	}
	return nil
}

func writeCSVTables(dir string, rep stats.Report) error {
	if err := writeCSV(filepath.Join(dir, "penetration.csv"), []string{"country", "metric", "year", "slot", "bev", "total", "rate"},
		func() [][]string {
			rows := make([][]string, 0, len(rep.Penetrations))
			for _, p := range rep.Penetrations {
				rows = append(rows, []string{p.Country, string(p.Metric), strconv.Itoa(p.Year), strconv.Itoa(p.Slot), strconv.Itoa(p.BEV), strconv.Itoa(p.Total), f(p.Rate)})
			}
			return rows
		}()); err != nil {
		return err
	}
	if err := writeCSV(filepath.Join(dir, "yoy_growth.csv"), []string{"country", "metric", "year", "slot", "bev", "prior_bev", "growth"},
		func() [][]string {
			rows := make([][]string, 0, len(rep.YoYGrowths))
			for _, y := range rep.YoYGrowths {
				rows = append(rows, []string{y.Country, string(y.Metric), strconv.Itoa(y.Year), strconv.Itoa(y.Slot), strconv.Itoa(y.BEV), strconv.Itoa(y.PriorBEV), f(y.Growth)})
			}
			return rows
		}()); err != nil {
		return err
	}
	if err := writeCSV(filepath.Join(dir, "market_share.csv"), []string{"country", "metric", "year", "slot", "bev", "total_bev", "share"},
		func() [][]string {
			rows := make([][]string, 0, len(rep.MarketShares))
			for _, m := range rep.MarketShares {
				rows = append(rows, []string{m.Country, string(m.Metric), strconv.Itoa(m.Year), strconv.Itoa(m.Slot), strconv.Itoa(m.BEV), strconv.Itoa(m.TotalBEV), f(m.Share)})
			}
			return rows
		}()); err != nil {
		return err
	}
	if err := writeCSV(filepath.Join(dir, "significance.csv"), []string{"country_a", "country_b", "metric", "year", "slot", "rate_a", "rate_b", "z", "p_value", "significant"},
		func() [][]string {
			rows := make([][]string, 0, len(rep.Tests))
			for _, t := range rep.Tests {
				rows = append(rows, []string{t.CountryA, t.CountryB, string(t.Metric), strconv.Itoa(t.Year), strconv.Itoa(t.Slot), f(t.RateA), f(t.RateB), f(t.Z), f(t.PValue), strconv.FormatBool(t.Significant)})
			}
			return rows
		}()); err != nil {
		return err
	}
	return nil
}

func writeJSONTables(dir string, rep stats.Report) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return fmt.Errorf("report: marshal tables: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, "tables.json"), data, 0o644)
}

func writeEvents(dir string, cr clean.Result) error {
	return os.WriteFile(filepath.Join(dir, "cleaning_events.txt"), []byte(cr.EventsText()), 0o644)
}

// manifest captures the run metadata for reproducibility audits.
type manifest struct {
	Confidence     float64 `json:"confidence"`
	ZCritical      float64 `json:"z_critical"`
	Target         string  `json:"target_granularity"`
	Periods        int     `json:"periods_analyzed"`
	Countries      int     `json:"countries"`
	CleanRecords   int     `json:"clean_records"`
	CleaningEvents int     `json:"cleaning_events"`
	Penetrations   int     `json:"penetration_rows"`
	YoYGrowths     int     `json:"yoy_rows"`
	MarketShares   int     `json:"market_share_rows"`
	Tests          int     `json:"significance_rows"`
}

func writeManifest(dir string, rep stats.Report, cr clean.Result, cfg config.Config) error {
	periods := make(map[string]bool)
	countries := make(map[string]bool)
	for _, r := range cr.Records {
		periods[fmt.Sprintf("%d-%d", r.Year, r.Slot)] = true
		countries[r.Country] = true
	}
	m := manifest{
		Confidence: cfg.Confidence, ZCritical: rep.ZCritical, Target: string(cfg.Target),
		Periods: len(periods), Countries: len(countries),
		CleanRecords: len(cr.Records), CleaningEvents: len(cr.Events),
		Penetrations: len(rep.Penetrations), YoYGrowths: len(rep.YoYGrowths),
		MarketShares: len(rep.MarketShares), Tests: len(rep.Tests),
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("report: marshal manifest: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644)
}

func writeCSV(path string, header []string, rows [][]string) error {
	fh, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("report: create %s: %w", path, err)
	}
	defer fh.Close()
	w := csv.NewWriter(fh)
	if err := w.Write(header); err != nil {
		return err
	}
	for _, r := range rows {
		if err := w.Write(r); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// f formats a float deterministically with 6 significant decimals.
func f(v float64) string {
	if math.IsNaN(v) {
		return "nan"
	}
	if math.IsInf(v, 1) {
		return "inf"
	}
	if math.IsInf(v, -1) {
		return "-inf"
	}
	return strconv.FormatFloat(v, 'f', 6, 64)
}

// palette is a fixed, deterministic set of country colours.
var palette = []string{"#1f77b4", "#ff7f0e", "#2ca02c", "#d62728", "#9467bd", "#8c564b"}

// writePenetrationSVG renders a grouped bar chart of BEV penetration rate per
// country and period.
func writePenetrationSVG(dir string, rep stats.Report) error {
	if len(rep.Penetrations) == 0 {
		return os.WriteFile(filepath.Join(dir, "penetration_chart.svg"), []byte(emptySVG()), 0o644)
	}
	// Group by metric, then period.
	type key struct {
		metric model.Metric
		year   int
		slot   int
	}
	periods := make(map[model.Metric][]key)
	periodSeen := make(map[model.Metric]map[string]bool)
	for _, p := range rep.Penetrations {
		if periodSeen[p.Metric] == nil {
			periodSeen[p.Metric] = make(map[string]bool)
		}
		k := key{p.Metric, p.Year, p.Slot}
		if !periodSeen[p.Metric][fmt.Sprintf("%d-%d", k.year, k.slot)] {
			periodSeen[p.Metric][fmt.Sprintf("%d-%d", k.year, k.slot)] = true
			periods[p.Metric] = append(periods[p.Metric], k)
		}
	}
	// For simplicity render the first metric present (deterministic order).
	metrics := make([]model.Metric, 0, len(periods))
	for m := range periods {
		metrics = append(metrics, m)
	}
	sort.Slice(metrics, func(i, j int) bool { return metrics[i] < metrics[j] })
	if len(metrics) == 0 {
		return os.WriteFile(filepath.Join(dir, "penetration_chart.svg"), []byte(emptySVG()), 0o644)
	}
	metric := metrics[0]
	pkeys := periods[metric]
	sort.SliceStable(pkeys, func(i, j int) bool {
		if pkeys[i].year != pkeys[j].year {
			return pkeys[i].year < pkeys[j].year
		}
		return pkeys[i].slot < pkeys[j].slot
	})
	// Country order.
	cset := make(map[string]int)
	for _, p := range rep.Penetrations {
		if p.Metric != metric {
			continue
		}
		if _, ok := cset[p.Country]; !ok {
			cset[p.Country] = len(cset)
		}
	}
	countries := make([]string, len(cset))
	for c, i := range cset {
		countries[i] = c
	}
	sort.Strings(countries)
	for i, c := range countries {
		cset[c] = i
	}
	// Lookup rate by (period, country).
	lookup := make(map[string]float64)
	for _, p := range rep.Penetrations {
		if p.Metric != metric {
			continue
		}
		lookup[fmt.Sprintf("%d-%d|%s", p.Year, p.Slot, p.Country)] = p.Rate
	}

	nPeriods := len(pkeys)
	nCountries := len(countries)
	marginL, marginR, marginT, marginB := 60.0, 160.0, 40.0, 60.0
	groupW := 40.0 + 22*float64(nCountries)
	chartW := groupW * float64(nPeriods)
	width := marginL + chartW + marginR
	height := 360.0
	plotH := height - marginT - marginB

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" font-family="monospace" font-size="11">`, int(width), int(height), int(width), int(height))
	fmt.Fprintf(&b, `<rect x="0" y="0" width="%d" height="%d" fill="white"/>`, int(width), int(height))
	fmt.Fprintf(&b, `<text x="%f" y="20">BEV penetration rate (%s) by country and period</text>`, marginL, metric)
	// Y axis (0..max rate, capped at 1).
	maxRate := 0.0
	for _, p := range rep.Penetrations {
		if p.Metric == metric && p.Rate > maxRate {
			maxRate = p.Rate
		}
	}
	if maxRate <= 0 {
		maxRate = 1
	}
	// Round maxRate up to a nice tick.
	tick := niceTick(maxRate)
	axisX := marginL
	// Gridlines + Y labels.
	for g := 0; g <= 5; g++ {
		v := tick * float64(g) / 5
		y := marginT + plotH - (v/tick)*plotH
		fmt.Fprintf(&b, `<line x1="%f" y1="%f" x2="%f" y2="%f" stroke="#ddd"/>`, axisX, y, axisX+chartW, y)
		fmt.Fprintf(&b, `<text x="%f" y="%f" text-anchor="end">%.0f%%</text>`, axisX-6, y+3, v*100)
	}
	fmt.Fprintf(&b, `<line x1="%f" y1="%f" x2="%f" y2="%f" stroke="black"/>`, axisX, marginT, axisX, marginT+plotH)
	fmt.Fprintf(&b, `<line x1="%f" y1="%f" x2="%f" y2="%f" stroke="black"/>`, axisX, marginT+plotH, axisX+chartW, marginT+plotH)
	// Bars.
	bw := 18.0
	gap := 4.0
	for pi, pk := range pkeys {
		x0 := axisX + float64(pi)*groupW + (groupW-(bw+gap)*float64(nCountries))/2
		label := fmt.Sprintf("%d-H%d", pk.year, pk.slot)
		fmt.Fprintf(&b, `<text x="%f" y="%f" text-anchor="middle">%s</text>`, x0+(bw+gap)*float64(nCountries)/2, marginT+plotH+16, label)
		for ci, c := range countries {
			rate := lookup[fmt.Sprintf("%d-%d|%s", pk.year, pk.slot, c)]
			h := (rate / tick) * plotH
			x := x0 + float64(ci)*(bw+gap)
			y := marginT + plotH - h
			col := palette[ci%len(palette)]
			fmt.Fprintf(&b, `<rect x="%f" y="%f" width="%f" height="%f" fill="%s"/>`, x, y, bw, h, col)
		}
	}
	// Legend.
	lx := axisX + chartW + 12
	for ci, c := range countries {
		col := palette[ci%len(palette)]
		fmt.Fprintf(&b, `<rect x="%f" y="%f" width="12" height="12" fill="%s"/>`, lx, marginT+float64(ci)*18, col)
		fmt.Fprintf(&b, `<text x="%f" y="%f">%s</text>`, lx+16, marginT+float64(ci)*18+10, c)
	}
	b.WriteString(`</svg>`)
	return os.WriteFile(filepath.Join(dir, "penetration_chart.svg"), []byte(b.String()), 0o644)
}

func niceTick(maxVal float64) float64 {
	if maxVal <= 0 {
		return 1
	}
	// Round up to one of {0.05, 0.1, 0.15, ..., 1.0}.
	candidates := []float64{0.05, 0.1, 0.15, 0.2, 0.25, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1.0}
	for _, c := range candidates {
		if maxVal <= c {
			return c
		}
	}
	return 1.0
}

func emptySVG() string {
	return `<svg xmlns="http://www.w3.org/2000/svg" width="320" height="60" font-family="monospace" font-size="11"><text x="10" y="30">No penetration data to chart</text></svg>`
}

// PrintSummary writes a short human-readable summary to w.
func PrintSummary(w io.Writer, rep stats.Report, cr clean.Result) {
	fmt.Fprintf(w, "clean records: %d, cleaning events: %d\n", len(cr.Records), len(cr.Events))
	fmt.Fprintf(w, "penetration rows: %d\n", len(rep.Penetrations))
	fmt.Fprintf(w, "yoy rows: %d\n", len(rep.YoYGrowths))
	fmt.Fprintf(w, "market share rows: %d\n", len(rep.MarketShares))
	fmt.Fprintf(w, "significance tests: %d (z-critical %.4f, confidence %.0f%%)\n", len(rep.Tests), rep.ZCritical, rep.Confidence*100)
}
