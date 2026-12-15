package api

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	tokUser = `{"type":"user","timestamp":"2026-12-13T01:00:00Z","message":{"role":"user","content":"hi"}}` + "\n"
	// m1 split over two lines (same id+requestId): counted once, last line wins.
	tokM1a = `{"type":"assistant","timestamp":"2026-12-13T01:00:01Z","requestId":"r1","message":{"id":"m1","model":"claude-opus","usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":100,"cache_creation_input_tokens":5}}}` + "\n"
	tokM1b = `{"type":"assistant","timestamp":"2026-12-13T01:00:02Z","requestId":"r1","message":{"id":"m1","model":"claude-opus","usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":100,"cache_creation_input_tokens":5}}}` + "\n"
	tokM2  = `{"type":"assistant","timestamp":"2026-12-11T10:00:00Z","requestId":"r2","message":{"id":"m2","model":"claude-haiku","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}}` + "\n"
	tokM3  = `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","requestId":"r3","message":{"id":"m3","model":"claude-opus","usage":{"input_tokens":1000,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	tokSyn = `{"type":"assistant","timestamp":"2026-12-13T02:00:00Z","message":{"id":"x","model":"<synthetic>","usage":{"input_tokens":999,"output_tokens":999}}}` + "\n"
)

var tokNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func writeTok(t *testing.T, p, s string, appendMode bool) {
	t.Helper()
	flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendMode {
		flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(p, flag, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func checkTok(t *testing.T, st *tokenState) {
	t.Helper()
	r := summarizeTokenState(st, tokNow, time.UTC)
	if r.Total.Messages != 3 || r.Total.Total != 135+10+1000 || r.Total.Output != 22 {
		t.Fatalf("total = %+v", r.Total)
	}
	if r.Week.Messages != 2 || r.Week.Total != 145 {
		t.Fatalf("week = %+v", r.Week)
	}
	if r.Days[0].Date != "2026-12-07" || r.Days[6].Date != "2026-12-13" || r.Days[6].Total != 135 || r.Days[4].Total != 10 {
		t.Fatalf("days = %+v", r.Days)
	}
	if len(r.Models) != 2 || r.Models[0].Model != "claude-opus" || r.Models[0].Total != 1135 {
		t.Fatalf("models = %+v", r.Models)
	}
	if len(r.WeekModels) != 2 || r.WeekModels[0].Model != "claude-opus" || r.WeekModels[0].Total != 135 || r.WeekModels[1].Total != 10 {
		t.Fatalf("week models = %+v", r.WeekModels)
	}
	if d := r.Days[4]; len(d.Models) != 1 || d.Models[0].Model != "claude-haiku" || len(r.Days[0].Models) != 0 {
		t.Fatalf("day models = %+v", r.Days)
	}
	// UTC-8: m1 (01:00Z on the 13th) falls on the 12th locally.
	if w := summarizeTokenState(st, tokNow, time.FixedZone("w", -8*3600)); w.Days[6].Date != "2026-12-13" || w.Days[5].Total != 135 {
		t.Fatalf("tz west days = %+v", w.Days)
	}
	// UTC+5:30 (15-minute buckets): same day as UTC for these timestamps.
	if in := summarizeTokenState(st, tokNow, time.FixedZone("in", 330*60)); in.Days[6].Total != 135 {
		t.Fatalf("tz +5:30 days = %+v", in.Days)
	}
}

func TestTokenUsageFullScan(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	writeTok(t, p, tokM3+tokUser+tokM1a+tokM1b+tokM2+tokSyn+"not json\n", false)
	st := newTokenState().refresh([]string{p}, tokNow)
	checkTok(t, st)
}

// Incremental passes — including a message whose duplicate lines straddle two
// passes and a half-written trailing line — must equal one full scan.
func TestTokenUsageIncremental(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	writeTok(t, p, tokM3+tokUser+tokM1a, false)
	st := newTokenState().refresh([]string{p}, tokNow)
	if st.Total.Messages != 2 {
		t.Fatalf("pass 1 = %+v", st.Total)
	}
	writeTok(t, p, tokM1b+tokM2[:40], true) // m1's final line + a partial line
	if !st.stale([]string{p}) {
		t.Fatal("expected stale after append")
	}
	st = st.clone().refresh([]string{p}, tokNow)
	writeTok(t, p, tokM2[40:]+tokSyn, true)
	st = st.clone().refresh([]string{p}, tokNow)
	if st.stale([]string{p}) {
		t.Fatal("expected fresh")
	}
	checkTok(t, st)

	// Rewritten (shrunk) transcript → recomputed from scratch.
	writeTok(t, p, tokM2, false)
	st = st.clone().refresh([]string{p}, tokNow)
	if st.Total.Messages != 1 || st.Total.Total != 10 {
		t.Fatalf("after shrink = %+v", st.Total)
	}
}

// The handler-facing manager: first call computes in the background and
// persists; the state reloads from disk.
func TestTokenManagerPersist(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	writeTok(t, p, tokM3+tokM1a+tokM1b+tokM2, false)
	m := &tokenManager{dir: filepath.Join(dir, "store"), sem: make(chan struct{}, 1),
		states: map[string]*tokenState{}, running: map[string]bool{}, errs: map[string]string{}}
	m.mu.Lock()
	m.triggerLocked("sid", nil, []string{p})
	m.triggerLocked("sid", nil, []string{p}) // already running → ignored
	m.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		done := !m.running["sid"]
		m.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background refresh did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	m2 := &tokenManager{dir: m.dir, states: map[string]*tokenState{}}
	st := m2.getLocked("sid")
	if st == nil || st.Total.Messages != 3 || st.ComputedAt.IsZero() {
		t.Fatalf("reloaded = %+v", st)
	}
}
