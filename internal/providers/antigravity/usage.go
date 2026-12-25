package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/providers/antigravity/failure"
)

var versionPattern = regexp.MustCompile(`\bv?([0-9]+\.[0-9]+\.[0-9]+)\b`)

func (a Adapter) CheckHomeUsage(ctx context.Context, home string, expected []byte) (provider.UsageResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	// Older versions could interpret "usage" as an agent prompt. Never
	// resend a failed request using another protocol.
	version, err := a.probe(ctx, home, expected, "--version")
	if err != nil {
		// The version check never contacts the account.
		return provider.UsageResult{Health: "local_error"}, nil
	}
	match := versionPattern.FindSubmatch(version)
	var major, minor, patch int
	if len(match) != 2 {
		return provider.UsageResult{Health: "unsupported"}, nil
	}
	if _, err = fmt.Sscanf(string(match[1]), "%d.%d.%d", &major, &minor, &patch); err != nil {
		return provider.UsageResult{Health: "unsupported"}, nil
	}
	args := []string{"usage", "--json"}
	if major == 0 || major == 1 && (minor < 5 || minor == 5 && patch < 22) {
		args = []string{"-p", "/usage"}
	}
	cmd, err := probeCommand(ctx, home, expected, args...)
	if err != nil {
		return provider.UsageResult{Health: "local_error"}, nil
	}
	var out boundedOutput
	var diagnostics failure.Diagnostics
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return provider.UsageResult{Health: "timeout"}, nil
		}
		if out.overflow {
			return provider.UsageResult{Health: "invalid_response"}, nil
		}
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() <= 0 {
			return provider.UsageResult{Health: "local_error"}, nil
		}
		// Only a failed usage command can supply rejection evidence.
		// Never infer login state or an HTTP status from the exit code.
		if info := diagnostics.Info(); info.Health != "" {
			return provider.UsageResult{Health: info.Health, HTTPStatus: info.HTTPStatus}, nil
		}
		return provider.UsageResult{Health: "error"}, nil
	}
	return parseUsage(out.buf.Bytes()), nil
}

type bucket struct {
	Name     string   `json:"name"`
	Window   string   `json:"window"`
	Fraction *float64 `json:"remaining_fraction"`
	Reset    string   `json:"reset_time"`
}

var safeLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()/:-]{0,95}$`)
var separators = regexp.MustCompile(`[^a-z0-9]+`)

func slug(label string) string {
	return strings.Trim(separators.ReplaceAllString(strings.ToLower(label), "-"), "-")
}

func quotaWindow(pool string, b bucket) (provider.QuotaWindow, bool) {
	pool = strings.TrimSpace(pool)
	if b.Name == "" {
		b.Name = b.Window
	}
	if !safeLabel.MatchString(pool) || !safeLabel.MatchString(b.Name) || b.Fraction == nil || *b.Fraction < 0 || *b.Fraction > 1 || math.IsNaN(*b.Fraction) {
		return provider.QuotaWindow{}, false
	}
	w := provider.QuotaWindow{PoolLabel: pool, Label: b.Name}
	switch strings.ToLower(pool) {
	case "gemini models":
		w.Pool = "gemini"
	case "claude and gpt models":
		w.Pool = "other"
	default:
		w.Pool = "agy-" + slug(pool)
	}
	if len(w.Pool) > 64 {
		return w, false
	}
	window := strings.ToLower(b.Window)
	if window == "" {
		window = strings.ToLower(b.Name)
	}
	switch {
	case window == "5h" || window == "short" || strings.Contains(window, "five hour"):
		w.Window = "short"
	case window == "weekly" || strings.Contains(window, "weekly"):
		w.Window = "weekly"
	default:
		w.Window = "limit-" + slug(b.Name)
	}
	pct := math.Round(*b.Fraction*1e8) / 1e6
	w.RemainingPercent = &pct
	if b.Reset != "" {
		reset, err := time.Parse(time.RFC3339Nano, b.Reset)
		if err != nil || reset.IsZero() {
			return w, false
		}
		w.ResetAt = &reset
	}
	return w, true
}

func parseUsage(raw []byte) provider.UsageResult {
	bad := provider.UsageResult{Health: "invalid_response"}
	var windows []provider.QuotaWindow
	add := func(pool string, b bucket) bool {
		w, ok := quotaWindow(pool, b)
		if !ok || len(windows) >= 256 {
			return false
		}
		windows = append(windows, w)
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		var doc struct {
			Command struct {
				Data struct {
					Groups []struct {
						Name    string
						Buckets []bucket
					}
				}
			}
		}
		if json.Unmarshal(raw, &doc) != nil {
			return bad
		}
		for _, group := range doc.Command.Data.Groups {
			for _, b := range group.Buckets {
				if !add(group.Name, b) {
					return bad
				}
			}
		}
	} else {
		for line := range strings.SplitSeq(string(raw), "\n") {
			fields := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
			if len(fields) != 4 {
				continue
			}
			left, ok := strings.CutSuffix(strings.TrimSpace(fields[2]), "%")
			pct, err := strconv.ParseFloat(left, 64)
			if !ok || err != nil {
				return bad
			}
			frac := pct / 100
			if !add(fields[0], bucket{Name: strings.TrimSpace(fields[1]), Fraction: &frac, Reset: strings.TrimSpace(fields[3])}) {
				return bad
			}
		}
	}
	if len(windows) == 0 {
		return bad
	}
	return provider.UsageResult{Health: "ready", Windows: windows}
}
