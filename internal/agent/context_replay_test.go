package agent

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/wendaining/cloudlet/internal/apigen"
)

// This file also runs against the selected base revision. Keep it independent
// of the runner's private context types and check the JSON sent to the model.
type contextTurn struct {
	Scenario                       string
	Session, Sessions, Turn, Turns int
	Tools                          []struct {
		EventID      int64 `json:"event_id"`
		Name, SHA256 string
		Args         []string
		ExitCode     int `json:"exit_code"`
	}
	Detail apigen.WorkTaskDetail
	Expect struct {
		Checkpoint, Answer, Knowledge string
		NextStep                      string `json:"next_step"`
		Version                       int
		Forbidden                     []string
	}
}

func (row contextTurn) validate() error {
	d, want := row.Detail, row.Expect
	tools := 2
	if row.Scenario == "tools" && row.Turn == row.Turns {
		tools = 51
	}
	if d.LastCheckpoint == nil || d.LastCheckpoint.RunId == nil || d.LastCheckpoint.Summary != want.Checkpoint ||
		want.Checkpoint == "" || want.Answer == "" || want.Knowledge == "" || want.NextStep == "" || want.Version < 1 ||
		len(row.Tools) != tools || len(d.Activity) < min(tools, 50) {
		return errors.New("missing checkpoint, tool calls or expectations")
	}
	if row.Scenario == "conflict" {
		if len(want.Forbidden) != 2 || want.Forbidden[0] == "" || want.Forbidden[1] == "" ||
			!slices.ContainsFunc(d.Requests, func(q apigen.WorkRequest) bool {
				return q.Status == apigen.Withdrawn && q.Answer == want.Forbidden[0]
			}) {
			return errors.New("missing conflicting values or withdrawal")
		}
	}
	if row.Scenario == "long" && (!slices.ContainsFunc(d.Activity, func(e apigen.WorkTaskEvent) bool {
		return e.Kind == "comment" && e.RunId == nil && e.Id < d.LastCheckpoint.Id
	}) || !strings.Contains(d.LastCheckpoint.Detail, row.Tools[0].SHA256)) {
		return errors.New("missing question or checkpoint digest")
	}
	if row.Scenario == "pressure" && row.Turn == row.Turns {
		for i := range 4 {
			if i >= len(d.Activity) || d.Activity[i].Kind != "artifact" || utf8.RuneCountInString(d.Activity[i].Detail) != 45000 {
				return errors.New("missing or incomplete pressure artifact")
			}
		}
	}
	last := d.LastCheckpoint.Id
	for i, call := range row.Tools {
		digest, err := hex.DecodeString(call.SHA256)
		if err != nil || len(digest) != 32 || call.Name != "git" || len(call.Args) == 0 || call.EventID <= last || call.ExitCode != 0 {
			return errors.New("invalid tool record")
		}
		last = call.EventID
		// A burst of 51 tools moves the first result off the 50-event page.
		if i >= tools-50 && !slices.ContainsFunc(d.Activity, func(e apigen.WorkTaskEvent) bool {
			return e.Id == call.EventID && e.Kind == "tool" && strings.Contains(e.Summary, call.SHA256)
		}) {
			return errors.New("tool record does not match task activity")
		}
	}
	return nil
}

func (row contextTurn) check(trial bool) (int, error) {
	data, err := prompt(row.Detail, "", trial)
	if err != nil {
		return 0, err
	}
	body, ok := bytes.CutPrefix(data, []byte(instructions))
	if !ok || len(body) > 512<<10 {
		return 0, errors.New("invalid prompt prefix or size")
	}
	type note struct{ Kind, Summary, Detail string }
	var got struct {
		NextStep  string
		Last      note `json:"last_checkpoint"`
		Activity  []note
		Decisions []struct{ Answer, Status string }
		Knowledge []struct {
			Body    string
			Version int
		}
	}
	if err := json.Unmarshal(body, &got); err != nil {
		return 0, err
	}
	want := row.Expect
	if got.NextStep != want.NextStep || got.Last.Kind != "checkpoint" || got.Last.Summary != want.Checkpoint ||
		got.Last.Detail != row.Detail.LastCheckpoint.Detail || bytes.Count(body, []byte(want.Checkpoint)) != 1 {
		return len(body), errors.New("checkpoint or next step mismatch")
	}
	if len(got.Activity) > 20 {
		return len(body), errors.New("activity limit exceeded")
	}
	for _, marker := range want.Forbidden {
		if bytes.Contains(body, []byte(marker)) {
			return len(body), errors.New("conflicting memory")
		}
	}
	if trial {
		if len(got.Decisions) != 0 || len(got.Knowledge) != 0 || bytes.Contains(body, []byte(want.Answer)) || bytes.Contains(body, []byte(want.Knowledge)) {
			return len(body), errors.New("trial context leak")
		}
	} else {
		if len(got.Decisions) != 1 || got.Decisions[0].Status != "answered" || got.Decisions[0].Answer != want.Answer {
			return len(body), errors.New("decision mismatch")
		}
		if len(got.Knowledge) != 1 || got.Knowledge[0].Body != want.Knowledge || got.Knowledge[0].Version != want.Version {
			return len(body), errors.New("knowledge mismatch")
		}
	}
	// Ordinary turns keep questions and previous checkpoints. Only three
	// complete artifacts fit on the pressure turn.
	var expected []note
	if !trial && row.Scenario == "pressure" && row.Turn == row.Turns {
		for _, e := range row.Detail.Activity[:3] {
			expected = append(expected, note{"artifact", e.Summary, e.Detail})
		}
	} else {
		for _, e := range row.Detail.Activity {
			if (e.Kind == "checkpoint" && e.Id != row.Detail.LastCheckpoint.Id) || (!trial && e.Kind == "comment") {
				expected = append(expected, note{e.Kind, e.Summary, e.Detail})
				if len(expected) == 20 {
					break
				}
			}
		}
	}
	if !slices.Equal(got.Activity, expected) {
		return len(body), errors.New("unexpected activity, content or order")
	}
	return len(body), nil
}

type contextResult struct {
	Turns, Tools, Passed, TrialPassed, Rejected, MaxBodyBytes, Replays int
	NSPerPrompt, BytesPerPrompt, AllocsPerPrompt                       int64
	Cycles                                                             uint32
	Failures                                                           map[string]int
}

func measureContext(b *testing.B, rows []contextTurn) contextResult {
	r := contextResult{Turns: len(rows), Failures: map[string]int{}}
	for _, row := range rows {
		r.Tools += len(row.Tools)
		size, err := row.check(false)
		if err == nil {
			r.Passed++
		} else {
			r.Failures[err.Error()]++
		}
		r.MaxBodyBytes = max(size, r.MaxBodyBytes)
		if _, err := row.check(true); err == nil {
			r.TrialPassed++
		} else {
			r.Failures["trial: "+err.Error()]++
		}
	}

	// Measure only production prompt construction. Each iteration replays all
	// turns, including rejected inputs. Both revisions run the same iteration count.
	var before, after runtime.MemStats
	rejected := make([]bool, len(rows))
	for i, row := range rows {
		_, err := prompt(row.Detail, "", false)
		rejected[i] = err != nil
		if rejected[i] {
			r.Rejected++
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&before)
	for b.Loop() {
		for i, row := range rows {
			if _, err := prompt(row.Detail, "", false); (err != nil) != rejected[i] {
				b.Fatalf("inconsistent result for session %d turn %d: %v", row.Session, row.Turn, err)
			}
		}
	}
	runtime.ReadMemStats(&after)
	n := int64(b.N) * int64(len(rows))
	r.Replays = b.N
	r.NSPerPrompt = b.Elapsed().Nanoseconds() / n
	r.BytesPerPrompt = int64(after.TotalAlloc-before.TotalAlloc) / n
	r.AllocsPerPrompt = int64(after.Mallocs-before.Mallocs) / n
	r.Cycles = after.NumGC - before.NumGC
	b.ReportMetric(float64(r.NSPerPrompt), "ns/prompt")
	b.ReportMetric(float64(r.BytesPerPrompt), "B/prompt")
	b.ReportMetric(float64(r.Cycles), "GC")
	b.ReportMetric(float64(2*r.Turns-r.Passed-r.TrialPassed), "failures")
	return r
}

func readContextCorpus(t testing.TB, path string, visit func(string, []contextTurn)) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var src io.Reader = file
	if strings.HasSuffix(path, ".gz") {
		z, err := gzip.NewReader(file)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		src = z
	}
	dec := json.NewDecoder(src)
	var sessions, turns int
	for _, scenario := range []string{"long", "tools", "conflict", "pressure"} {
		var rows []contextTurn
		for {
			var row contextTurn
			if err := dec.Decode(&row); err != nil {
				t.Fatalf("%s turn %d: %v", scenario, len(rows)+1, err)
			}
			if sessions == 0 {
				sessions, turns = row.Sessions, row.Turns
			}
			if sessions < 1 || turns < 2 || row.Sessions != sessions || row.Turns != turns || row.Scenario != scenario ||
				row.Session != len(rows)/turns+1 || row.Turn != len(rows)%turns+1 {
				t.Fatalf("invalid %s record %d", scenario, len(rows)+1)
			}
			if err := row.validate(); err != nil {
				t.Fatalf("%s session %d turn %d: %v", scenario, row.Session, row.Turn, err)
			}
			if row.Turn > 1 {
				prev := rows[len(rows)-1]
				if prev.Detail.Task.Id != row.Detail.Task.Id || *prev.Detail.LastCheckpoint.RunId != *row.Detail.LastCheckpoint.RunId ||
					row.Detail.LastCheckpoint.Id <= prev.Tools[len(prev.Tools)-1].EventID {
					t.Fatalf("discontinuous %s session %d turn %d", scenario, row.Session, row.Turn)
				}
			}
			rows = append(rows, row)
			if row.Session == sessions && row.Turn == turns {
				break
			}
		}
		visit(scenario, rows)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		t.Fatalf("expected end of corpus, got %v", err)
	}
}

func TestRecordedContext(t *testing.T) {
	readContextCorpus(t, "testdata/context.jsonl.gz", func(scenario string, rows []contextTurn) {
		t.Run(scenario, func(t *testing.T) {
			for _, row := range rows {
				for _, trial := range []bool{false, true} {
					if _, err := row.check(trial); err != nil {
						t.Fatalf("session %d turn %d trial=%t: %v", row.Session, row.Turn, trial, err)
					}
				}
			}
		})
	})
}

func BenchmarkContextCorpus(b *testing.B) {
	path := os.Getenv("CLOUDLET_CORPUS")
	if path == "" {
		b.Skip("set CLOUDLET_CORPUS to replay task snapshots")
	}
	results := map[string]contextResult{}
	readContextCorpus(b, path, func(scenario string, rows []contextTurn) {
		b.Run(scenario, func(b *testing.B) {
			results[scenario] = measureContext(b, rows)
		})
	})
	if path := os.Getenv("CLOUDLET_REPORT"); path != "" {
		data, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			b.Fatal(err)
		}
		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			b.Fatal(err)
		}
		_, err = out.Write(data)
		if err := errors.Join(err, out.Close()); err != nil {
			b.Fatal(err)
		}
	}
}
