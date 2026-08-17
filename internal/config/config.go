// Package config holds the tunable parameters of the analysis pipeline:
// cleaning rules, unit conversion factors, statistical parameters and the
// selected country/time slice. A config is plain JSON so it can be persisted
// alongside results to guarantee reproducibility.
package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"evanalysis/internal/model"
)

// CleaningRules controls the cleaning stage.
type CleaningRules struct {
	// DropDuplicates removes records that are exact duplicates on the
	// (country, period, metric, powertrain) key after unit normalization.
	DropDuplicates bool `json:"drop_duplicates"`
	// MissingStrategy is "error" (fail loudly) or "zero" (treat as 0).
	MissingStrategy string `json:"missing_strategy"`
	// CaliberTolerance is the maximum allowed relative difference between a
	// reported period total and the sum of its powertrain components before
	// the period is rejected as caliber-inconsistent.
	CaliberTolerance float64 `json:"caliber_tolerance"`
	// PreferGranular, on a conflict between a monthly-aggregated value and a
	// semiannual value for the same key, keeps the monthly-aggregated value.
	PreferGranular bool `json:"prefer_granular"`
}

// StatsParams controls the statistics stage.
type StatsParams struct {
	// MinSample is the minimum number of period observations required per
	// country before a statistic is emitted.
	MinSample int `json:"min_sample"`
	// ContinuityCorrection applies a 0.5 continuity correction to the
	// two-proportion z-test.
	ContinuityCorrection bool `json:"continuity_correction"`
}

// OutputConfig controls where and how results are written.
type OutputConfig struct {
	Dir    string `json:"dir"`
	Format string `json:"format"` // "csv" or "json"
	Tables bool   `json:"tables"` // emit comparison tables
	Charts bool   `json:"charts"` // emit SVG charts
}

// Config is the top-level configuration object.
type Config struct {
	Countries   []string           `json:"countries"`
	TimeWindow  model.TimeWindow   `json:"time_window"`
	Confidence  float64            `json:"confidence"`
	Target      model.Frequency    `json:"target"`
	Cleaning    CleaningRules      `json:"cleaning"`
	Conversions map[string]float64 `json:"conversions"`
	Stats       StatsParams        `json:"stats"`
	Output      OutputConfig       `json:"output"`
}

// Default returns a sensible default configuration used when no file is given.
func Default() Config {
	return Config{
		Countries:  []string{"France", "Germany", "Spain", "Italy"},
		TimeWindow: model.TimeWindow{Start: "2023-H1", End: "2024-H2"},
		Confidence: 0.95,
		Target:     model.FrequencySemiannual,
		Cleaning: CleaningRules{
			DropDuplicates:   true,
			MissingStrategy:  "error",
			CaliberTolerance: 0.02,
			PreferGranular:   true,
		},
		Conversions: map[string]float64{
			"units": 1, "thousands": 1e3, "k": 1e3, "million": 1e6,
		},
		Stats: StatsParams{
			MinSample:            2,
			ContinuityCorrection: true,
		},
		Output: OutputConfig{
			Dir:    "out",
			Format: "csv",
			Tables: true,
			Charts: true,
		},
	}
}

// Validate checks the configuration for internal consistency and returns the
// first problem found, or nil. It is called before any pipeline work so that
// misconfiguration fails fast with an actionable message.
func (c *Config) Validate() error {
	if len(c.Countries) == 0 {
		return fmt.Errorf("config: countries must not be empty")
	}
	seen := make(map[string]bool, len(c.Countries))
	for _, co := range c.Countries {
		if co == "" {
			return fmt.Errorf("config: country must not be empty")
		}
		if seen[co] {
			return fmt.Errorf("config: duplicate country %q", co)
		}
		seen[co] = true
	}
	if c.TimeWindow.Start == "" || c.TimeWindow.End == "" {
		return fmt.Errorf("config: time_window start and end must be set")
	}
	if !validPeriod(c.TimeWindow.Start) || !validPeriod(c.TimeWindow.End) {
		return fmt.Errorf("config: time_window entries must look like 2024-01 or 2024-H1")
	}
	if c.Confidence <= 0 || c.Confidence >= 1 {
		return fmt.Errorf("config: confidence must be in (0,1), got %v", c.Confidence)
	}
	switch c.Target {
	case model.FrequencyMonthly, model.FrequencySemiannual:
	default:
		return fmt.Errorf("config: target frequency %q is not supported", c.Target)
	}
	switch c.Cleaning.MissingStrategy {
	case "error", "zero":
	default:
		return fmt.Errorf("config: missing_strategy %q is not supported", c.Cleaning.MissingStrategy)
	}
	if c.Cleaning.CaliberTolerance < 0 || math.IsNaN(c.Cleaning.CaliberTolerance) {
		return fmt.Errorf("config: caliber_tolerance must be >= 0")
	}
	if c.Stats.MinSample < 1 {
		return fmt.Errorf("config: stats.min_sample must be >= 1")
	}
	switch c.Output.Format {
	case "csv", "json":
	default:
		return fmt.Errorf("config: output.format %q is not supported", c.Output.Format)
	}
	if c.Output.Dir == "" {
		return fmt.Errorf("config: output.dir must not be empty")
	}
	return nil
}

// validPeriod accepts "YYYY-MM" or "YYYY-H[12]".
func validPeriod(p string) bool {
	if len(p) != 7 {
		return false
	}
	if p[4] != '-' {
		return false
	}
	for i := 0; i < 4; i++ {
		if p[i] < '0' || p[i] > '9' {
			return false
		}
	}
	suf := p[5:]
	if suf[0] == 'H' {
		return suf == "H1" || suf == "H2"
	}
	if suf[0] >= '0' && suf[0] <= '1' && suf[1] >= '0' && suf[1] <= '9' {
		m := (int(suf[0]-'0'))*10 + int(suf[1]-'0')
		return m >= 1 && m <= 12
	}
	return false
}

// FactorFor resolves the effective conversion factor for a unit, preferring an
// explicit override from Conversions and falling back to the model default.
// It returns an error for units (such as percent) that have no absolute factor.
func (c *Config) FactorFor(u model.Unit) (float64, error) {
	if f, ok := c.Conversions[string(u)]; ok && u != model.UnitPercent {
		return f, nil
	}
	return model.UnitFactor(u)
}

// Load reads and validates a JSON config from path.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("config: read %s: %w", path, err)
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("config: parse %s: %w", path, err)
	}
	// Backfill defaults for omitted collections so partial configs work.
	if c.Conversions == nil {
		c.Conversions = Default().Conversions
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Save writes the config as pretty JSON to path.
func (c *Config) Save(path string) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("config: write %s: %w", path, err)
	}
	return nil
}
