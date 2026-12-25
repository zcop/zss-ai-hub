package diagnostics

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"time"
)

const (
	maxLogBytes = 64 << 10
	maxEvents   = 24
)

// Report is safe to encode directly for review. Even private logs can be
// edited. Read only known fields, then reconstruct each event from scratch.
type Report struct {
	Version string  `json:"version"`
	OS      string  `json:"os"`
	Arch    string  `json:"arch"`
	Events  []Event `json:"events"`
}

type Event struct {
	Time        time.Time     `json:"time"`
	OperationID string        `json:"operation_id"`
	Component   string        `json:"component"`
	Command     string        `json:"command"`
	Outcome     string        `json:"outcome"`
	Quota       *QuotaDetails `json:"quota,omitempty"`
	Stage       string        `json:"stage,omitempty"`
	Probes      *int          `json:"probes,omitempty"`
}

func Collect() Report {
	report := Report{Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Events: []Event{}}
	for _, data := range readLogs() {
		for line := range bytes.Lines(data) {
			var event Event
			if len(line) > 4096 || json.Unmarshal(line, &event) != nil || event.Time.IsZero() {
				continue
			}
			event.Time = event.Time.UTC()
			if event.Time.Year() < 1 || event.Time.Year() > 9999 {
				continue
			}
			if len(event.OperationID) != 16 {
				continue
			}
			if _, err := hex.DecodeString(event.OperationID); err != nil {
				continue
			}
			switch {
			case event.Command == "network_recovery":
				if event.Quota != nil || event.Probes == nil || !validRelayRecovery(event.Stage, event.Outcome, *event.Probes) {
					continue
				}
				event.Component = "relay"
			case event.Stage != "" || event.Probes != nil:
				continue
			case event.Quota != nil:
				if !event.Quota.valid(event.Command, event.Outcome) {
					continue
				}
				event.Component = "relay"
			default:
				switch event.Outcome {
				case "ok", "failed", "interrupted", "panic":
				default:
					continue
				}
				event.Component, _ = classify(event.Command)
				if event.Component == "" {
					if event.Command != "unknown" || event.Outcome != "panic" {
						continue
					}
					event.Component = "cli"
				}
			}
			report.Events = append(report.Events, event)
			if len(report.Events) > maxEvents {
				report.Events = report.Events[1:]
			}
		}
	}
	return report
}
