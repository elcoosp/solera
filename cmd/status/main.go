// Command status generates docs/status.json from the YAML front matter of
// milestones/SO-P*.md. Run with no arguments from the repository root.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type milestone struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"`
	Gate     string   `json:"gate"`
	Deps     []string `json:"deps"`
	Evidence []string `json:"evidence"`
}

func main() {
	dir := "milestones"
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "status:", err)
		os.Exit(1)
	}
	var out []milestone
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		m, err := parse(filepath.Join(dir, e.Name()))
		if err != nil {
			fmt.Fprintln(os.Stderr, "status:", err)
			os.Exit(1)
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	buf, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "status:", err)
		os.Exit(1)
	}
	if err := os.WriteFile("docs/status.json", append(buf, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "status:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote docs/status.json (%d milestones)\n", len(out))
}

func parse(path string) (milestone, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return milestone{}, fmt.Errorf("read %s: %w", path, err)
	}
	var m milestone
	lines := strings.Split(string(b), "\n")
	inFront := false
	section := ""
	for _, ln := range lines {
		if ln == "---" {
			if inFront {
				break
			}
			inFront = true
			continue
		}
		if !inFront {
			continue
		}
		if strings.HasPrefix(ln, "  - ") {
			item := strings.TrimSpace(strings.TrimPrefix(ln, "  - "))
			switch section {
			case "deps":
				m.Deps = append(m.Deps, item)
			case "evidence":
				m.Evidence = append(m.Evidence, item)
			}
			continue
		}
		key, val, ok := strings.Cut(strings.TrimSpace(ln), ":")
		if !ok {
			continue
		}
		section = ""
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "id":
			m.ID = val
		case "status":
			m.Status = val
		case "gate":
			m.Gate = val
		case "deps":
			section = "deps"
			m.Deps = parseInline(val)
		case "evidence":
			section = "evidence"
			m.Evidence = parseInline(val)
		}
	}
	if m.ID == "" {
		return m, fmt.Errorf("no id in %s", path)
	}
	return m, nil
}

func parseInline(v string) []string {
	if v == "" || v == "[]" {
		return []string{}
	}
	v = strings.TrimSuffix(strings.TrimPrefix(v, "["), "]")
	var out []string
	for _, p := range strings.Split(v, ",") {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}
