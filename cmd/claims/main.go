// Command claims validates docs/CLAIMS.md against bench/ledger.jsonl.
//
// Every row in CLAIMS.md is: | claim | benchmark | metric | bound |.
// The bound is one of ==N, <=N, >=N. The validator looks up the most recent
// ledger row for (benchmark, metric) and checks the bound. A claim with no
// backing ledger row fails, so the README cannot quote an unrecorded number.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type ledgerRow struct {
	Benchmark string  `json:"benchmark"`
	Metric    string  `json:"metric"`
	Value     float64 `json:"value"`
}

func main() {
	rows, err := loadLedger("bench/ledger.jsonl")
	if err != nil {
		fmt.Fprintln(os.Stderr, "claims:", err)
		os.Exit(1)
	}
	claims, err := loadClaims("docs/CLAIMS.md")
	if err != nil {
		fmt.Fprintln(os.Stderr, "claims:", err)
		os.Exit(1)
	}
	failed := 0
	for _, c := range claims {
		v, ok := latest(rows, c.benchmark, c.metric)
		if !ok {
			fmt.Printf("FAIL %-12s no ledger row for %s/%s\n", c.id, c.benchmark, c.metric)
			failed++
			continue
		}
		if !c.check(v) {
			fmt.Printf("FAIL %-12s %s/%s = %g, bound %s %g\n", c.id, c.benchmark, c.metric, v, c.op, c.bound)
			failed++
			continue
		}
		fmt.Printf("ok   %-12s %s/%s = %g\n", c.id, c.benchmark, c.metric, v)
	}
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "%d claim(s) not backed by the ledger\n", failed)
		os.Exit(1)
	}
	fmt.Printf("all %d claims are ledger-backed\n", len(claims))
}

type claim struct {
	id        string
	benchmark string
	metric    string
	op        string
	bound     float64
}

func (c claim) check(v float64) bool {
	switch c.op {
	case "==":
		return v == c.bound
	case "<=":
		return v <= c.bound
	case ">=":
		return v >= c.bound
	}
	return false
}

func loadLedger(path string) ([]ledgerRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var out []ledgerRow
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r ledgerRow
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("parse ledger line: %w", err)
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", path, err)
	}
	return out, nil
}

func latest(rows []ledgerRow, benchmark, metric string) (float64, bool) {
	var v float64
	found := false
	for _, r := range rows {
		if r.Benchmark == benchmark && r.Metric == metric {
			v = r.Value
			found = true
		}
	}
	return v, found
}

func loadClaims(path string) ([]claim, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var out []claim
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "|---") || strings.Contains(line, "| claim |") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 6 {
			continue
		}
		id := strings.TrimSpace(parts[1])
		bench := strings.TrimSpace(parts[2])
		metric := strings.TrimSpace(parts[3])
		bound := strings.TrimSpace(parts[4])
		c := claim{id: id, benchmark: bench, metric: metric}
		switch {
		case strings.HasPrefix(bound, "=="):
			c.op, c.bound = "==", mustParse(strings.TrimPrefix(bound, "=="))
		case strings.HasPrefix(bound, "<="):
			c.op, c.bound = "<=", mustParse(strings.TrimPrefix(bound, "<="))
		case strings.HasPrefix(bound, ">="):
			c.op, c.bound = ">=", mustParse(strings.TrimPrefix(bound, ">="))
		default:
			return nil, fmt.Errorf("claim %s: bad bound %q", id, bound)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", path, err)
	}
	return out, nil
}

func mustParse(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "claims: bad number %q: %v\n", s, err)
		os.Exit(1)
	}
	return v
}
