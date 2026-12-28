package fl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What each reading means: only a known share at the stop, in a window that
// still runs, stops a pool; everything else that is not fresh is unknown.
func TestUsageJudge(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := func(f float64) *float64 { return &f }
	at := func(d time.Duration) *float64 { return p(float64(now.Add(d).Unix())) }
	for name, tc := range map[string]struct {
		r      *usageReading
		state  string
		blocks bool
		head   float64
	}{
		"fresh, half used":        {&usageReading{Used: p(35), Resets: at(time.Hour), Read: at(-time.Minute)}, "fresh", false, 0.5},
		"fresh, at the stop":      {&usageReading{Used: p(70), Resets: at(time.Hour), Read: at(-time.Minute)}, "fresh", true, 0},
		"fresh, no reset":         {&usageReading{Used: p(90), Read: at(-time.Minute)}, "fresh", true, 0},
		"old, at the stop":        {&usageReading{Used: p(70), Resets: at(time.Hour), Read: at(-4 * time.Hour)}, "old", true, 0},
		"old, under the stop":     {&usageReading{Used: p(7), Resets: at(time.Hour), Read: at(-4 * time.Hour)}, "old", false, 0.5},
		"old, no reset":           {&usageReading{Used: p(100), Read: at(-4 * time.Hour)}, "old", false, 0},
		"reset since":             {&usageReading{Used: p(100), Resets: at(-time.Second), Read: at(-time.Minute)}, "reset", false, 0.5},
		"no window":               {nil, "unknown", false, 0.5},
		"no share is not 0%":      {&usageReading{Resets: at(time.Hour), Read: at(-time.Minute)}, "unknown", false, 0.5},
		"negative":                {&usageReading{Used: p(-1), Resets: at(time.Hour), Read: at(-time.Minute)}, "unknown", false, 0.5},
		"reset in milliseconds":   {&usageReading{Used: p(99), Resets: p(1.8e12), Read: at(-time.Minute)}, "unknown", false, 0.5},
		"dated ahead":             {&usageReading{Used: p(99), Resets: at(time.Hour), Read: at(time.Hour)}, "unknown", false, 0.5},
		"read time from the file": {&usageReading{Used: p(35), Resets: at(time.Hour), modTime: now.Add(-3 * time.Hour)}, "old", false, 0.5},
	} {
		w := tc.r.judge("five_hour", 30, 2*time.Hour, now)
		if w.State != tc.state || w.Blocks != tc.blocks || w.headroom() != tc.head {
			t.Errorf("%s: %s blocks=%v headroom=%g, want %s %v %g", name, w.State, w.Blocks, w.headroom(), tc.state, tc.blocks, tc.head)
		}
		if s := w.text(now); (w.State != "fresh" && !w.Blocks) != strings.Contains(s, "unknown") {
			t.Errorf("%s: text %q", name, s)
		}
	}
}

func TestReadUsage(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "u.json")
	for body, want := range map[string]string{
		`{"rate_limits": {"five_hour": {"used_percentage": "9"}, "seven_day": {"used_percentage": 5}}}`: "",
		`{"model": {"id": "x"}}`:             "",
		`[1]`:                                "not JSON",
		``:                                   "not JSON",
		strings.Repeat(" ", usageMaxBytes+1): "larger",
	} {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readUsage(file)
		if (err == nil) != (want == "") || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%.40q: %v", body, err)
		}
		if r := got["five_hour"]; r != nil && r.Used != nil {
			t.Errorf("a share that is no number passed: %v", *r.Used)
		}
		if strings.Contains(body, "seven_day") && (got["seven_day"] == nil || *got["seven_day"].Used != 5) {
			t.Error("one broken window took the other along")
		}
	}
	if _, err := readUsage(dir); err == nil {
		t.Error("a directory passed")
	}
}
