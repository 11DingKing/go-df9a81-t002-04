// Package model defines the core domain types for the European passenger-car
// electric-vehicle analysis tool. Types are intentionally value-based so that
// records can be sorted deterministically, which is a prerequisite for
// reproducible output.
package model

import (
	"errors"
	"fmt"
	"strings"
)

// Frequency is the temporal granularity of a record.
type Frequency string

const (
	FrequencyMonthly    Frequency = "monthly"
	FrequencySemiannual Frequency = "semiannual"
)

// Metric identifies what a value measures.
type Metric string

const (
	MetricRegistrations Metric = "registrations"
	MetricProduction    Metric = "production"
)

// Powertrain identifies the propulsion type of a record.
type Powertrain string

const (
	PowertrainBEV   Powertrain = "bev"
	PowertrainPHEV  Powertrain = "phev"
	PowertrainICE   Powertrain = "ice"
	PowertrainTotal Powertrain = "total"
)

// Unit identifies the measurement unit of a raw value.
type Unit string

const (
	UnitUnits     Unit = "units"     // individual vehicles
	UnitThousands Unit = "thousands" // 1e3 vehicles
	UnitKilo      Unit = "k"         // 1e3 vehicles
	UnitMillion   Unit = "million"   // 1e6 vehicles
	UnitPercent   Unit = "percent"   // share * 100
)

// UnitFactor returns the multiplier that converts a raw value expressed in u
// into a base vehicle count. Percent is special-cased: it has no fixed factor
// because it must be combined with a period total. UnitFactor returns 0 and an
// error for percent so callers are forced to handle it explicitly.
func UnitFactor(u Unit) (float64, error) {
	switch u {
	case UnitUnits:
		return 1, nil
	case UnitThousands, UnitKilo:
		return 1e3, nil
	case UnitMillion:
		return 1e6, nil
	case UnitPercent:
		return 0, errors.New("percent has no absolute factor; convert via period total")
	default:
		return 0, fmt.Errorf("unrecognized unit %q", u)
	}
}

// RawRecord is a single observation as read from a national source file.
// RowNumber is 1-based and refers to the source row for error reporting.
type RawRecord struct {
	Source     string    // file path or label of the originating source
	RowNumber  int       // 1-based source row for diagnostics
	Country    string    // ISO-ish country label, e.g. "France"
	Period     string    // "2024-01" (monthly) or "2024-H1" (semiannual)
	Frequency  Frequency // granularity declared by the source
	Metric     Metric
	Powertrain Powertrain
	Value      float64
	Unit       Unit
	Missing    bool // true when the source value cell was empty
}

// CleanRecord is a normalized observation on the target temporal granularity.
// Vehicles is the integer vehicle count; Share is the powertrain's proportion
// of the period total (0..1). Either may be zero when the source only provided
// the other caliber, but at least one is always populated.
type CleanRecord struct {
	Country    string
	Year       int
	Slot       int       // within-year index: 1..2 (semiannual) or 1..12 (monthly)
	Gran       Frequency // granularity of this record (uniform per run)
	Metric     Metric
	Powertrain Powertrain
	Vehicles   int
	Share      float64
}

// PeriodKey groups records that belong to the same country/year/half/metric.
type PeriodKey struct {
	Country string
	Year    int
	Slot    int
	Metric  Metric
}

// Less is a deterministic ordering for PeriodKey used to make every downstream
// computation independent of input order.
func (k PeriodKey) Less(o PeriodKey) bool {
	if k.Country != o.Country {
		return k.Country < o.Country
	}
	if k.Year != o.Year {
		return k.Year < o.Year
	}
	if k.Slot != o.Slot {
		return k.Slot < o.Slot
	}
	return k.Metric < o.Metric
}

// Less is a deterministic ordering for CleanRecord.
func (c CleanRecord) Less(o CleanRecord) bool {
	if c.Country != o.Country {
		return c.Country < o.Country
	}
	if c.Year != o.Year {
		return c.Year < o.Year
	}
	if c.Slot != o.Slot {
		return c.Slot < o.Slot
	}
	if c.Metric != o.Metric {
		return c.Metric < o.Metric
	}
	return c.Powertrain < o.Powertrain
}

// TimeWindow defines an inclusive [Start, End] window using period strings.
type TimeWindow struct {
	Start string
	End   string
}

// ErrColumnMissing is returned when a required column is absent from a source.
type ErrColumnMissing struct {
	Source  string
	Columns []string
}

func (e *ErrColumnMissing) Error() string {
	return fmt.Sprintf("%s: missing required column(s): %s", e.Source, strings.Join(e.Columns, ", "))
}

// ErrBadUnit signals an unrecognized unit on a specific row.
type ErrBadUnit struct {
	Source  string
	Row     int
	Unit    string
	Country string
}

func (e *ErrBadUnit) Error() string {
	return fmt.Sprintf("%s: row %d: unrecognized unit %q for country %s", e.Source, e.Row, e.Unit, e.Country)
}

// ErrInsufficientSample is returned when a statistical computation cannot be
// performed because too few observations are available.
type ErrInsufficientSample struct {
	What string
	Have int
	Want int
}

func (e *ErrInsufficientSample) Error() string {
	return fmt.Sprintf("insufficient sample for %s: have %d, want %d", e.What, e.Have, e.Want)
}
