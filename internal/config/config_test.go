package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultValidates(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Config)
	}{
		{"empty countries", func(c *Config) { c.Countries = nil }},
		{"duplicate country", func(c *Config) { c.Countries = []string{"France", "France"} }},
		{"bad confidence", func(c *Config) { c.Confidence = 1.5 }},
		{"zero confidence", func(c *Config) { c.Confidence = 0 }},
		{"bad target", func(c *Config) { c.Target = "quarterly" }},
		{"bad missing strategy", func(c *Config) { c.Cleaning.MissingStrategy = "guess" }},
		{"negative tolerance", func(c *Config) { c.Cleaning.CaliberTolerance = -1 }},
		{"zero min sample", func(c *Config) { c.Stats.MinSample = 0 }},
		{"bad format", func(c *Config) { c.Output.Format = "xml" }},
		{"empty dir", func(c *Config) { c.Output.Dir = "" }},
		{"empty window", func(c *Config) { c.TimeWindow.Start = "" }},
		{"bad window period", func(c *Config) { c.TimeWindow.End = "2024-Q1" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mut(&c)
			if err := c.Validate(); err == nil {
				t.Errorf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.json")
	c := Default()
	c.Confidence = 0.99
	c.Countries = []string{"France", "Italy"}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Confidence != 0.99 {
		t.Errorf("confidence = %v, want 0.99", loaded.Confidence)
	}
	if len(loaded.Countries) != 2 || loaded.Countries[1] != "Italy" {
		t.Errorf("countries = %v", loaded.Countries)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.json")); err == nil {
		t.Error("expected error loading missing file")
	}
}

func TestLoadMalformed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	os.WriteFile(path, []byte("{not json"), 0o644)
	if _, err := Load(path); err == nil {
		t.Error("expected error loading malformed json")
	}
}

func TestFactorFor(t *testing.T) {
	c := Default()
	f, err := c.FactorFor("thousands")
	if err != nil || f != 1e3 {
		t.Errorf("thousands factor = %v err %v, want 1e3", f, err)
	}
	// Override via conversions.
	c.Conversions["thousands"] = 5000
	f, _ = c.FactorFor("thousands")
	if f != 5000 {
		t.Errorf("overridden thousands factor = %v, want 5000", f)
	}
	if _, err := c.FactorFor("percent"); err == nil {
		t.Error("percent must not have an absolute factor")
	}
}
