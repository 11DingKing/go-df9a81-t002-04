// Package ingest reads national source files (CSV) that use differing column
// names, value formats and units, and normalizes them into a stream of
// model.RawRecord values tagged with their source and row number. Every
// malformed or unrecognized value produces a located error; nothing is silently
// skipped.
package ingest

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"evanalysis/internal/model"
)

// canonicalFields are the logical columns the pipeline requires. Source files
// may name them differently; aliases below map local names to these.
var canonicalFields = []string{
	"country", "period", "freq", "metric", "powertrain", "value", "unit",
}

// headerAliases maps a canonical field to the set of header strings (after
// lower-casing and trimming) that should be interpreted as that field. This
// lets French/German/Spanish/Italian source files use native column names.
var headerAliases = map[string][]string{
	"country":    {"country", "pays", "land", "paese", "pais"},
	"period":     {"period", "periode", "zeitraum", "periodo"},
	"freq":       {"freq", "frequency", "frequenz", "frequenza", "frequencia"},
	"metric":     {"metric", "metrik", "metrica"},
	"powertrain": {"powertrain", "antrieb", "propulsion"},
	"value":      {"value", "wert", "valeur", "valore", "valor"},
	"unit":       {"unit", "einheit", "unite", "unita", "unidad"},
}

// ErrBadValue signals a non-numeric value cell on a specific row.
type ErrBadValue struct {
	Source string
	Row    int
	Value  string
	Err    error
}

func (e *ErrBadValue) Error() string {
	return fmt.Sprintf("%s: row %d: bad value %q: %v", e.Source, e.Row, e.Value, e.Err)
}

func (e *ErrBadValue) Unwrap() error { return e.Err }

// ErrBadPeriod signals a period string that does not match its declared freq.
type ErrBadPeriod struct {
	Source string
	Row    int
	Period string
	Freq   string
	Err    error
}

func (e *ErrBadPeriod) Error() string {
	return fmt.Sprintf("%s: row %d: bad period %q for freq %q: %v", e.Source, e.Row, e.Period, e.Freq, e.Err)
}

func (e *ErrBadPeriod) Unwrap() error { return e.Err }

// resolveHeader builds a map from canonical field -> column index, validating
// that every required field is present.
func resolveHeader(source string, header []string) (map[string]int, error) {
	idx := make(map[string]int, len(canonicalFields))
	for i, h := range header {
		key := strings.ToLower(strings.TrimSpace(h))
		for canonical, aliases := range headerAliases {
			if key == canonical {
				idx[canonical] = i
				break
			}
			for _, a := range aliases {
				if key == a {
					idx[canonical] = i
					break
				}
			}
		}
	}
	var missing []string
	for _, f := range canonicalFields {
		if _, ok := idx[f]; !ok {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return nil, &model.ErrColumnMissing{Source: source, Columns: missing}
	}
	return idx, nil
}

// File reads a single CSV source file and returns its raw records.
func File(path string) ([]model.RawRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("ingest: open %s: %w", path, err)
	}
	defer f.Close()
	return Reader(path, f)
}

// Reader reads CSV records from r, tagging each with the given source label.
func Reader(source string, r io.Reader) ([]model.RawRecord, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1 // tolerate variable width, validate ourselves
	cr.ReuseRecord = false
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("ingest: %s: read header: %w", source, err)
	}
	idx, err := resolveHeader(source, header)
	if err != nil {
		return nil, err
	}
	var out []model.RawRecord
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("ingest: %s: %w", source, err)
		}
		// RowNumber is the 1-based file line; header is line 1, first data
		// row is line 2. We approximate using the count of records read.
		rowNum := len(out) + 2
		cell := func(field string) string {
			if i, ok := idx[field]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		valueStr := cell("value")
		var value float64
		missing := false
		if valueStr == "" {
			missing = true
		} else {
			v, perr := strconv.ParseFloat(valueStr, 64)
			if perr != nil {
				return nil, &ErrBadValue{Source: source, Row: rowNum, Value: valueStr, Err: perr}
			}
			value = v
		}
		period := cell("period")
		freq := model.Frequency(cell("freq"))
		if _, perr := model.ParsePeriod(period); perr != nil {
			return nil, &ErrBadPeriod{Source: source, Row: rowNum, Period: period, Freq: string(freq), Err: perr}
		}
		if !consistentFreq(period, freq) {
			return nil, &ErrBadPeriod{
				Source: source, Row: rowNum, Period: period, Freq: string(freq),
				Err: fmt.Errorf("period %q does not match freq %q", period, freq),
			}
		}
		out = append(out, model.RawRecord{
			Source:     source,
			RowNumber:  rowNum,
			Country:    cell("country"),
			Period:     period,
			Frequency:  freq,
			Metric:     model.Metric(cell("metric")),
			Powertrain: model.Powertrain(cell("powertrain")),
			Value:      value,
			Unit:       model.Unit(cell("unit")),
			Missing:    missing,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("ingest: %s: no data rows", source)
	}
	return out, nil
}

// consistentFreq checks that a period string matches its declared frequency.
func consistentFreq(period string, freq model.Frequency) bool {
	pp, err := model.ParsePeriod(period)
	if err != nil {
		return false
	}
	switch freq {
	case model.FrequencyMonthly:
		return pp.Freq == model.FrequencyMonthly
	case model.FrequencySemiannual:
		return pp.Freq == model.FrequencySemiannual
	default:
		return false
	}
}

// All reads every given source file in order and concatenates the records.
// The first error aborts the whole read so callers see exactly where parsing
// broke.
func All(paths []string) ([]model.RawRecord, error) {
	var all []model.RawRecord
	for _, p := range paths {
		recs, err := File(p)
		if err != nil {
			return nil, err
		}
		all = append(all, recs...)
	}
	return all, nil
}
