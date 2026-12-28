package fl

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The usage windows of a subscription: the harness counts them, a program or
// the human writes them to a file (usage/claude-statusline.sh does it for
// Claude Code), and the meter reads that file. The fleet asks no provider and
// reads no login of a harness.

var (
	usageRe   = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,63})=(/.+)$`)
	reserveRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,63})=([0-9]{1,2})/([0-9]{1,2})$`)
)

const (
	usageMaxBytes = 64 << 10
	// A reset further away than this is a wrong unit, not a window.
	usageMaxReset = 8 * 24 * time.Hour
	// How far the clock that wrote the file may run ahead.
	usageSkew = 5 * time.Minute
)

// usageSource is where a pool's shares are read and what is kept free of them.
type usageSource struct {
	file               string
	fiveHour, sevenDay int
}

// Window is one usage window of a pool. State: fresh, old (past
// meter.usage_max_age_minutes), reset (it reset after the reading) or unknown
// (no usable reading; Note says why).
type Window struct {
	Window  string     `json:"window"`
	State   string     `json:"state"`
	Used    *float64   `json:"used_percent"`
	Reserve int        `json:"reserve_percent"`
	Resets  *time.Time `json:"resets_at"`
	Read    *time.Time `json:"read_at"`
	Blocks  bool       `json:"blocks"`
	Note    string     `json:"note,omitempty"`
}

type usageReading struct {
	Used    *float64 `json:"used_percentage"`
	Resets  *float64 `json:"resets_at"`
	Read    *float64 `json:"read_at"`
	modTime time.Time
}

func (c *Config) checkUsage() (string, error) {
	c.usage = map[string]*usageSource{}
	for _, s := range c.Meter.Usage {
		m := usageRe.FindStringSubmatch(s)
		if m == nil || strings.ContainsRune(s, 0) {
			return "meter.usage", fmt.Errorf("%q is not POOL=/absolute/file", s)
		}
		if c.usage[m[1]] != nil {
			return "meter.usage", fmt.Errorf("pool %q is listed twice", m[1])
		}
		c.usage[m[1]] = &usageSource{file: m[2]}
	}
	seen := map[string]bool{}
	for _, s := range c.Meter.Reserve {
		m := reserveRe.FindStringSubmatch(s)
		if m == nil {
			return "meter.reserve", fmt.Errorf("%q is not POOL=FIVE_HOUR/SEVEN_DAY, each 0-99 percent", s)
		}
		if seen[m[1]] {
			return "meter.reserve", fmt.Errorf("pool %q is listed twice", m[1])
		}
		seen[m[1]] = true
		u := c.usage[m[1]]
		if u == nil {
			return "meter.reserve", fmt.Errorf("pool %q has no file in meter.usage, so nothing could be kept free", m[1])
		}
		u.fiveHour, _ = strconv.Atoi(m[2])
		u.sevenDay, _ = strconv.Atoi(m[3])
	}
	if a := c.Meter.UsageMaxAgeMinutes; a < 1 || a > 10080 {
		return "meter.usage_max_age_minutes", fmt.Errorf("%d is outside 1-10080", a)
	}
	return "", nil
}

// readUsage reads the shares file of a pool. Its errors name no content.
func readUsage(path string) (map[string]*usageReading, error) {
	// Looked at before it is opened: opening a pipe would wait for a writer.
	st, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("the usage file does not exist")
	}
	if err != nil {
		return nil, fmt.Errorf("the usage file cannot be read")
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("the usage file is not a regular file")
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("the usage file cannot be read")
	}
	defer fh.Close()
	raw, err := io.ReadAll(io.LimitReader(fh, usageMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("the usage file cannot be read")
	}
	if len(raw) > usageMaxBytes {
		return nil, fmt.Errorf("the usage file is larger than %d bytes", usageMaxBytes)
	}
	var doc struct {
		Limits map[string]json.RawMessage `json:"rate_limits"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil, fmt.Errorf("the usage file is not JSON with a rate_limits object")
	}
	out := map[string]*usageReading{}
	for _, name := range []string{"five_hour", "seven_day"} {
		one, ok := doc.Limits[name]
		if !ok || string(one) == "null" {
			continue
		}
		r := &usageReading{}
		if json.Unmarshal(one, r) != nil {
			r = &usageReading{}
		}
		r.modTime = st.ModTime()
		out[name] = r
	}
	return out, nil
}

// judge says what one reading means now. Usage only grows inside a window, so
// an old reading at the stop still stops until the window resets; anything
// else that is not fresh is unknown and stops nothing.
func (r *usageReading) judge(name string, reserve int, maxAge time.Duration, now time.Time) Window {
	w := Window{Window: name, State: "unknown", Reserve: reserve}
	switch {
	case r == nil:
		w.Note = "the usage file has no such window"
		return w
	case r.Used == nil || *r.Used < 0 || *r.Used > 1000:
		w.Note = "used_percentage is not a share"
		return w
	}
	read := r.modTime
	if r.Read != nil {
		read = time.Unix(int64(*r.Read), 0)
	}
	if read.After(now.Add(usageSkew)) {
		w.Note = "the reading is dated in the future"
		return w
	}
	if r.Resets != nil && (*r.Resets <= 0 || *r.Resets > float64(now.Add(usageMaxReset).Unix())) {
		w.Note = "resets_at is not a time in Unix seconds within 8 days"
		return w
	}
	read = read.UTC()
	w.Used, w.Read = r.Used, &read
	if r.Resets != nil {
		t := time.Unix(int64(*r.Resets), 0).UTC()
		w.Resets = &t
	}
	over := *r.Used >= float64(100-reserve)
	switch {
	case w.Resets != nil && !w.Resets.After(now):
		w.State = "reset"
	case now.Sub(read) > maxAge:
		// Without a reset time an old reading could stop the pool for ever.
		w.State, w.Blocks = "old", over && w.Resets != nil
	default:
		w.State, w.Blocks = "fresh", over
	}
	return w
}

func (w Window) label() string {
	if w.Window == "five_hour" {
		return "5-hour window"
	}
	return "7-day window"
}

// text is the window's part of a pool's why.
func (w Window) text(now time.Time) string {
	if w.State == "unknown" {
		return w.label() + " unknown: " + w.Note
	}
	age := max(0, now.Sub(*w.Read)).Round(time.Minute)
	read := "read " + strings.TrimSuffix(age.String(), "0s") + " ago"
	if age == 0 {
		read = "read just now"
	}
	if w.State == "reset" {
		return fmt.Sprintf("%s unknown: it reset at %s, after the last reading", w.label(), w.Resets.Format("2006-01-02 15:04 UTC"))
	}
	if w.State == "old" && !w.Blocks {
		return fmt.Sprintf("%s unknown: the last reading, %.0f%% used, is too old (%s)", w.label(), *w.Used, read)
	}
	s := fmt.Sprintf("%s %.0f%% used, agents stop at %d%%", w.label(), *w.Used, 100-w.Reserve)
	if w.Resets != nil {
		s += ", resets " + w.Resets.Format("2006-01-02 15:04 UTC")
	}
	return s + " (" + read + ")"
}

// headroom is the share of what agents may use that is left. A window that is
// not freshly read counts as half at most: not known to be free.
func (w Window) headroom() float64 {
	if w.Blocks {
		return 0
	}
	h := 0.5
	if w.State == "fresh" || w.State == "old" {
		stop := float64(100 - w.Reserve)
		h = max(0, (stop-*w.Used)/stop)
		if w.State == "old" {
			h = min(h, 0.5)
		}
	}
	return h
}

// usageWindows reads both windows of a pool; nil when meter.usage has no file
// for it.
func (f *Fleet) usageWindows(pool string, now time.Time) []Window {
	u := f.Cfg.usage[pool]
	if u == nil {
		return nil
	}
	got, err := readUsage(u.file)
	age := time.Duration(f.Cfg.Meter.UsageMaxAgeMinutes) * time.Minute
	out := []Window{got["five_hour"].judge("five_hour", u.fiveHour, age, now), got["seven_day"].judge("seven_day", u.sevenDay, age, now)}
	if err != nil {
		for i := range out {
			out[i].Note = err.Error()
		}
	}
	return out
}
