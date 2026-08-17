// Command evanalysis is a local, offline scientific-computing tool that cleans
// heterogeneous national passenger-car datasets and computes pure-electric
// (BEV) penetration, year-over-year growth, market share and pairwise
// significance tests across a user-selected set of countries, time window and
// confidence level. Runs are deterministic and resumable.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"evanalysis/internal/checkpoint"
	"evanalysis/internal/clean"
	"evanalysis/internal/config"
	"evanalysis/internal/ingest"
	"evanalysis/internal/model"
	"evanalysis/internal/report"
	"evanalysis/internal/stats"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "evanalysis:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("evanalysis", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "path to JSON config (optional; defaults are used otherwise)")
	dataPath := fs.String("data", "examples/data", "CSV file, comma-separated list, or directory of CSV files")
	outDir := fs.String("out", "", "output directory (overrides config)")
	resume := fs.Bool("resume", false, "resume from the last completed stage if a checkpoint exists")
	confidence := fs.Float64("confidence", 0, "confidence level in (0,1), e.g. 0.95 (overrides config)")
	countries := fs.String("countries", "", "comma-separated country selection, e.g. France,Germany (overrides config)")
	start := fs.String("start", "", "window start period, e.g. 2023-H1 (overrides config)")
	end := fs.String("end", "", "window end period, e.g. 2024-H2 (overrides config)")
	target := fs.String("target", "", "target granularity: semiannual|monthly (overrides config)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	if err := applyOverrides(&cfg, *outDir, *confidence, *countries, *start, *end, *target); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	paths, err := expandData(*dataPath)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("no CSV input files found under %s", *dataPath)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return pipeline(ctx, cfg, paths, *resume)
}

func loadConfig(path string) (config.Config, error) {
	if path == "" {
		c := config.Default()
		return c, nil
	}
	return config.Load(path)
}

func applyOverrides(cfg *config.Config, out string, conf float64, countries, start, end, target string) error {
	if out != "" {
		cfg.Output.Dir = out
	}
	if conf > 0 {
		cfg.Confidence = conf
	}
	if countries != "" {
		parts := strings.Split(countries, ",")
		cfg.Countries = cfg.Countries[:0]
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				cfg.Countries = append(cfg.Countries, p)
			}
		}
	}
	if start != "" {
		cfg.TimeWindow.Start = start
	}
	if end != "" {
		cfg.TimeWindow.End = end
	}
	if target != "" {
		cfg.Target = model.Frequency(target)
	}
	return nil
}

// expandData resolves -data into a sorted list of CSV file paths.
func expandData(spec string) ([]string, error) {
	if spec == "" {
		return nil, nil
	}
	if strings.Contains(spec, ",") {
		var out []string
		for _, p := range strings.Split(spec, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
		sort.Strings(out)
		return out, nil
	}
	info, err := os.Stat(spec)
	if err != nil {
		return nil, fmt.Errorf("stat data %s: %w", spec, err)
	}
	if !info.IsDir() {
		return []string{spec}, nil
	}
	entries, err := os.ReadDir(spec)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", spec, err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(e.Name()), ".csv") {
			out = append(out, filepath.Join(spec, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// pipeline executes the four stages, resuming from the checkpoint when allowed.
// Each completed stage is marked atomically; a stage that fails (or is
// cancelled) is not marked, so the next run retries exactly that stage.
func pipeline(ctx context.Context, cfg config.Config, paths []string, resume bool) error {
	out := cfg.Output.Dir
	ck := checkpoint.New(filepath.Join(out, "checkpoint.json"))
	if err := ck.Load(); err != nil {
		return err
	}

	hash, err := checkpoint.HashInputs(paths)
	if err != nil {
		return err
	}
	if !resume {
		if err := ck.Reset(); err != nil {
			return err
		}
	} else if h := ck.InputHash(); h != "" && h != hash {
		fmt.Fprintln(os.Stderr, "evanalysis: inputs changed since last checkpoint; restarting from scratch")
		if err := ck.Reset(); err != nil {
			return err
		}
	}
	if err := ck.SetInputHash(hash); err != nil {
		return err
	}

	// Stage 1: ingest.
	var raw []model.RawRecord
	if ck.Done(checkpoint.StageIngest) {
		if raw, err = checkpoint.LoadRaw(out); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "evanalysis: resumed ingest (%d records)\n", len(raw))
	} else {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err = ingest.All(paths)
		if err != nil {
			return err
		}
		if err := checkpoint.SaveRaw(out, raw); err != nil {
			return err
		}
		if err := ck.SetRawCount(len(raw)); err != nil {
			return err
		}
		if err := ck.Mark(checkpoint.StageIngest); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "evanalysis: ingested %d records\n", len(raw))
	}

	// Stage 2: clean.
	var cr clean.Result
	if ck.Done(checkpoint.StageClean) {
		if cr, err = checkpoint.LoadClean(out); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "evanalysis: resumed clean (%d records, %d events)\n", len(cr.Records), len(cr.Events))
	} else {
		if err := ctx.Err(); err != nil {
			return err
		}
		cr, err = clean.Clean(raw, cfg)
		if err != nil {
			return err
		}
		if err := checkpoint.SaveClean(out, cr); err != nil {
			return err
		}
		if err := ck.Mark(checkpoint.StageClean); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "evanalysis: cleaned to %d records (%d events)\n", len(cr.Records), len(cr.Events))
	}

	// Stage 3: stats.
	var rep stats.Report
	if ck.Done(checkpoint.StageStats) {
		if rep, err = checkpoint.LoadReport(out); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "evanalysis: resumed stats\n")
	} else {
		if err := ctx.Err(); err != nil {
			return err
		}
		rep, err = stats.Compute(cr.Records, cfg)
		if err != nil {
			return err
		}
		if err := checkpoint.SaveReport(out, rep); err != nil {
			return err
		}
		if err := ck.Mark(checkpoint.StageStats); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "evanalysis: computed %d penetrations, %d tests\n", len(rep.Penetrations), len(rep.Tests))
	}

	// Stage 4: report.
	if !ck.Done(checkpoint.StageReport) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := report.Write(out, rep, cr, cfg); err != nil {
			return err
		}
		if err := ck.Mark(checkpoint.StageReport); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "evanalysis: wrote artefacts to %s\n", out)
	} else {
		fmt.Fprintf(os.Stderr, "evanalysis: resumed report (already complete in %s)\n", out)
	}

	report.PrintSummary(os.Stdout, rep, cr)
	return nil
}
