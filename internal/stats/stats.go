// Package stats computes the headline indicators from cleaned records: pure
// electric (BEV) penetration rate, year-over-year growth of BEV volume, market
// share across the selected countries, and pairwise two-proportion z-tests of
// penetration differences. All statistical primitives (normal CDF and its
// inverse) are implemented from the standard library so the package has no
// third-party dependencies and produces identical results offline.
package stats

import (
	"fmt"
	"math"
	"sort"

	"evanalysis/internal/config"
	"evanalysis/internal/model"
)

// Penetration is the BEV share of a country's total in one period.
type Penetration struct {
	Country string       `json:"country"`
	Metric  model.Metric `json:"metric"`
	Year    int          `json:"year"`
	Slot    int          `json:"slot"`
	BEV     int          `json:"bev"`
	Total   int          `json:"total"`
	Rate    float64      `json:"rate"`
}

// YoYGrowth is the relative change of BEV volume versus the same slot one year
// earlier.
type YoYGrowth struct {
	Country  string       `json:"country"`
	Metric   model.Metric `json:"metric"`
	Year     int          `json:"year"`
	Slot     int          `json:"slot"`
	BEV      int          `json:"bev"`
	PriorBEV int          `json:"prior_bev"`
	Growth   float64      `json:"growth"`
}

// MarketShare is a country's share of the selected countries' combined BEV
// volume in one period.
type MarketShare struct {
	Country  string       `json:"country"`
	Metric   model.Metric `json:"metric"`
	Year     int          `json:"year"`
	Slot     int          `json:"slot"`
	BEV      int          `json:"bev"`
	TotalBEV int          `json:"total_bev"`
	Share    float64      `json:"share"`
}

// SignificanceTest is a two-proportion z-test of the penetration difference
// between two countries in one period.
type SignificanceTest struct {
	CountryA    string       `json:"country_a"`
	CountryB    string       `json:"country_b"`
	Metric      model.Metric `json:"metric"`
	Year        int          `json:"year"`
	Slot        int          `json:"slot"`
	RateA       float64      `json:"rate_a"`
	RateB       float64      `json:"rate_b"`
	NA          int          `json:"n_a"`
	NB          int          `json:"n_b"`
	Z           float64      `json:"z"`
	PValue      float64      `json:"p_value"`
	Significant bool         `json:"significant"`
}

// Report bundles every indicator produced for a run.
type Report struct {
	Penetrations []Penetration      `json:"penetrations"`
	YoYGrowths   []YoYGrowth        `json:"yoy_growth"`
	MarketShares []MarketShare      `json:"market_share"`
	Tests        []SignificanceTest `json:"significance"`
	ZCritical    float64            `json:"z_critical"`
	Confidence   float64            `json:"confidence"`
}

// perKey indexes a (country, metric, year, slot) cell.
type perKey struct {
	country string
	metric  model.Metric
	year    int
	slot    int
}

// cell holds the resolved BEV and total volume for one period cell.
type cell struct {
	bev   int
	total int
}

// Compute derives all indicators from cleaned records. It is deterministic and
// returns a located ErrInsufficientSample when a selected country does not meet
// the configured minimum sample size for the comparison.
func Compute(recs []model.CleanRecord, cfg config.Config) (Report, error) {
	zCrit := normInv(1 - (1-cfg.Confidence)/2)
	r := Report{ZCritical: zCrit, Confidence: cfg.Confidence}

	// Build per-cell BEV/total map.
	cells := make(map[perKey]cell)
	metrics := make(map[model.Metric]bool)
	for _, c := range recs {
		k := perKey{c.Country, c.Metric, c.Year, c.Slot}
		cl := cells[k]
		switch c.Powertrain {
		case model.PowertrainBEV:
			cl.bev += c.Vehicles
		case model.PowertrainTotal:
			cl.total += c.Vehicles
		}
		cells[k] = cl
		metrics[c.Metric] = true
	}
	// Fill totals from components when no explicit total was provided.
	compTotals := make(map[perKey]int)
	for _, c := range recs {
		k := perKey{c.Country, c.Metric, c.Year, c.Slot}
		if c.Powertrain == model.PowertrainBEV || c.Powertrain == model.PowertrainPHEV || c.Powertrain == model.PowertrainICE {
			compTotals[k] += c.Vehicles
		}
	}
	for k, cl := range cells {
		if cl.total == 0 {
			if ct, ok := compTotals[k]; ok && ct > 0 {
				cl.total = ct
				cells[k] = cl
			}
		}
	}

	// Enforce the minimum-sample rule per (country, metric).
	periodsByCountry := make(map[string]map[model.Metric]int)
	for k := range cells {
		if periodsByCountry[k.country] == nil {
			periodsByCountry[k.country] = make(map[model.Metric]int)
		}
		periodsByCountry[k.country][k.metric]++
	}
	for _, country := range cfg.Countries {
		for m := range metrics {
			n := periodsByCountry[country][m]
			if n < cfg.Stats.MinSample {
				return Report{}, &model.ErrInsufficientSample{
					What: fmt.Sprintf("%s %s periods", country, m),
					Have: n, Want: cfg.Stats.MinSample,
				}
			}
		}
	}

	// Penetration.
	keys := make([]perKey, 0, len(cells))
	for k := range cells {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.metric != b.metric {
			return a.metric < b.metric
		}
		if a.country != b.country {
			return a.country < b.country
		}
		if a.year != b.year {
			return a.year < b.year
		}
		return a.slot < b.slot
	})
	for _, k := range keys {
		cl := cells[k]
		if cl.total == 0 {
			continue
		}
		r.Penetrations = append(r.Penetrations, Penetration{
			Country: k.country, Metric: k.metric, Year: k.year, Slot: k.slot,
			BEV: cl.bev, Total: cl.total, Rate: float64(cl.bev) / float64(cl.total),
		})
	}

	// YoY growth (same slot, prior year).
	for _, k := range keys {
		cl := cells[k]
		priorKey := perKey{k.country, k.metric, k.year - 1, k.slot}
		prior, ok := cells[priorKey]
		if !ok || prior.bev == 0 {
			continue
		}
		g := (float64(cl.bev) - float64(prior.bev)) / float64(prior.bev)
		r.YoYGrowths = append(r.YoYGrowths, YoYGrowth{
			Country: k.country, Metric: k.metric, Year: k.year, Slot: k.slot,
			BEV: cl.bev, PriorBEV: prior.bev, Growth: g,
		})
	}

	// Market share: across selected countries per (metric, year, slot).
	type msKey struct {
		metric model.Metric
		year   int
		slot   int
	}
	agg := make(map[msKey]map[string]int) // metric/period -> country -> bev
	msOrder := make([]msKey, 0)
	for _, k := range keys {
		cl := cells[k]
		mk := msKey{k.metric, k.year, k.slot}
		if _, ok := agg[mk]; !ok {
			agg[mk] = make(map[string]int)
			msOrder = append(msOrder, mk)
		}
		agg[mk][k.country] += cl.bev
	}
	for _, mk := range msOrder {
		total := 0
		for _, bev := range agg[mk] {
			total += bev
		}
		if total == 0 {
			continue
		}
		// Deterministic country order.
		countries := make([]string, 0, len(agg[mk]))
		for c := range agg[mk] {
			countries = append(countries, c)
		}
		sort.Strings(countries)
		for _, c := range countries {
			bev := agg[mk][c]
			r.MarketShares = append(r.MarketShares, MarketShare{
				Country: c, Metric: mk.metric, Year: mk.year, Slot: mk.slot,
				BEV: bev, TotalBEV: total, Share: float64(bev) / float64(total),
			})
		}
	}

	// Significance tests: pairwise per (metric, period).
	r.Tests = pairwiseTests(keys, cells, cfg, zCrit)

	return r, nil
}

// pairwiseTests runs a two-proportion z-test for every unordered country pair
// that shares a (metric, year, slot) period with non-zero totals.
func pairwiseTests(keys []perKey, cells map[perKey]cell, cfg config.Config, zCrit float64) []SignificanceTest {
	type period struct {
		metric model.Metric
		year   int
		slot   int
	}
	grouped := make(map[period][]perKey)
	order := make([]period, 0)
	for _, k := range keys {
		p := period{k.metric, k.year, k.slot}
		if _, ok := grouped[p]; !ok {
			order = append(order, p)
		}
		grouped[p] = append(grouped[p], k)
	}
	var tests []SignificanceTest
	for _, p := range order {
		ks := grouped[p]
		// Deterministic country order within the period.
		sort.SliceStable(ks, func(i, j int) bool { return ks[i].country < ks[j].country })
		for i := 0; i < len(ks); i++ {
			for j := i + 1; j < len(ks); j++ {
				a, b := cells[ks[i]], cells[ks[j]]
				if a.total == 0 || b.total == 0 {
					continue
				}
				z, pv := twoPropZ(a.bev, a.total, b.bev, b.total, cfg.Stats.ContinuityCorrection)
				tests = append(tests, SignificanceTest{
					CountryA: ks[i].country, CountryB: ks[j].country, Metric: p.metric,
					Year: p.year, Slot: p.slot,
					RateA: float64(a.bev) / float64(a.total), RateB: float64(b.bev) / float64(b.total),
					NA: a.total, NB: b.total, Z: z, PValue: pv, Significant: math.Abs(z) > zCrit,
				})
			}
		}
	}
	return tests
}

// twoPropZ computes the two-proportion z-statistic and two-tailed p-value.
func twoPropZ(xA, nA, xB, nB int, continuity bool) (z, p float64) {
	pA := float64(xA) / float64(nA)
	pB := float64(xB) / float64(nB)
	pPool := float64(xA+xB) / float64(nA+nB)
	q := 1 - pPool
	if pPool <= 0 || q <= 0 {
		// Degenerate case: pooled proportion is 0 or 1, the standard error is 0
		// and the test is undefined. Report z=0, p=1 (no detectable difference).
		return 0, 1
	}
	se := math.Sqrt(pPool * q * (1.0/float64(nA) + 1.0/float64(nB)))
	if se == 0 {
		return 0, 1
	}
	diff := math.Abs(pA - pB)
	if continuity {
		adj := 0.5 * (1.0/float64(nA) + 1.0/float64(nB))
		diff = math.Max(0, diff-adj)
	}
	sign := 1.0
	if pA < pB {
		sign = -1.0
	}
	z = sign * diff / se
	p = 2 * (1 - normCDF(math.Abs(z)))
	if p < 0 {
		p = 0
	}
	if p > 1 {
		p = 1
	}
	return z, p
}

// normCDF is the standard normal cumulative distribution function.
func normCDF(z float64) float64 {
	return 0.5 * (1 + math.Erf(z/math.Sqrt2))
}

// normInv returns the inverse of the standard normal CDF (the quantile
// function) using Acklam's rational approximation, accurate to about 1e-9.
func normInv(p float64) float64 {
	if p <= 0 {
		return math.Inf(-1)
	}
	if p >= 1 {
		return math.Inf(1)
	}
	a := [...]float64{
		-3.969683028665376e+01, 2.209460984245205e+02, -2.759285104469687e+02,
		1.383577518672690e+02, -3.066479806614716e+01, 2.506628277459239e+00,
	}
	b := [...]float64{
		-5.447609879822406e+01, 1.615858368580409e+02, -1.556989798598866e+02,
		6.680131188771972e+01, -1.328068155288572e+01,
	}
	c := [...]float64{
		-7.784894002430293e-03, -3.223964580411365e-01, -2.400758277161838e+00,
		-2.549732539343734e+00, 4.374664141464968e+00, 2.938163982698783e+00,
	}
	d := [...]float64{
		7.784695709041462e-03, 3.224671290700398e-01, 2.445134137142996e+00,
		3.754408661907416e+00,
	}
	plow := 0.02425
	phigh := 1 - plow
	if p < plow {
		q := math.Sqrt(-2 * math.Log(p))
		x := (((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) /
			((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
		return x
	}
	if p <= phigh {
		q := p - 0.5
		r := q * q
		x := (((((a[0]*r+a[1])*r+a[2])*r+a[3])*r+a[4])*r + a[5]) * q /
			(((((b[0]*r+b[1])*r+b[2])*r+b[3])*r+b[4])*r + 1)
		return x
	}
	q := math.Sqrt(-2 * math.Log(1-p))
	x := -(((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) /
		((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
	return x
}

// ZCriticalFor returns the two-tailed critical z for a confidence level.
func ZCriticalFor(confidence float64) float64 {
	return normInv(1 - (1-confidence)/2)
}

// PValueForZ returns the two-tailed p-value for a z-statistic.
func PValueForZ(z float64) float64 {
	p := 2 * (1 - normCDF(math.Abs(z)))
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}
