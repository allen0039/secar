package tasks

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxLogEntries = 48
const maxLogTextBytes = 384
const leadingLogEntries = 6

type LogEntry struct {
	At       time.Time `json:"at"`
	Event    string    `json:"event"`
	Progress int       `json:"progress"`
	Message  string    `json:"message"`
}

type Log struct {
	Task Operation `json:"task"`
	Timeline
}

type Timeline struct {
	Entries      []LogEntry `json:"entries"`
	Omitted      int        `json:"omitted"`
	OmittedAfter int        `json:"omitted_after,omitempty"`
}

type timeline struct {
	entries  []LogEntry
	omitted  int
	sampleAt time.Time
}

func (line *timeline) record(at time.Time, event string, progress int, message string) {
	entry := LogEntry{At: at, Event: event, Progress: progress, Message: LogText(message)}
	if len(line.entries) > 0 {
		last := &line.entries[len(line.entries)-1]
		if event == "progress" && last.Event == event && last.Progress == progress {
			if last.Message == entry.Message {
				return
			}
			if at.Sub(line.sampleAt) < 2*time.Second {
				*last = entry
				return
			}
		}
	}
	line.sampleAt = at
	if len(line.entries) == MaxLogEntries {
		copy(line.entries[leadingLogEntries:], line.entries[leadingLogEntries+1:])
		line.entries[len(line.entries)-1] = entry
		line.omitted++
		return
	}
	line.entries = append(line.entries, entry)
}

func (line *timeline) snapshot(operation Operation) Log {
	operation.Result = nil
	snapshot := Timeline{Entries: slices.Clone(line.entries), Omitted: line.omitted}
	if line.omitted > 0 {
		snapshot.OmittedAfter = leadingLogEntries
	}
	return Log{Task: operation, Timeline: snapshot}
}

func LogText(text string) string {
	text = strings.TrimSpace(text)
	if len(text) <= maxLogTextBytes {
		return text
	}
	end := maxLogTextBytes - len("…")
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}
