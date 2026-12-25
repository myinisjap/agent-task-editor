package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

func agyInput(t *testing.T) agent.RunInput {
	return agent.RunInput{
		RunID:       "agy-run",
		Task:        agent.Task{ID: "t1", Title: "title"},
		AgentConfig: agent.AgentConfig{TimeoutSecs: 10},
		RepoPath:    t.TempDir(),
	}
}

func argAfter(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func TestBuildAntigravityArgs(t *testing.T) {
	in := agyInput(t)
	args := buildAntigravityArgs(in, "", false)
	if args[0] != "-p" || !strings.Contains(args[1], "title") {
		t.Fatalf("args = %v", args)
	}
	if v, _ := argAfter(args, "--output-format"); v != "stream-json" {
		t.Errorf("output-format = %q", v)
	}
	if v, _ := argAfter(args, "--add-dir"); v != in.RepoPath {
		t.Errorf("add-dir = %q", v)
	}
	for _, f := range []string{"--dangerously-skip-permissions"} {
		if !hasArg(args, f) {
			t.Errorf("missing %s", f)
		}
	}
	for _, f := range []string{"--settings", "--model", "--effort", "--conversation"} {
		if hasArg(args, f) {
			t.Errorf("unexpected %s in %v", f, args)
		}
	}

	in.AgentConfig.Model = "gemini-x"
	in.AgentConfig.Effort = "xhigh"
	in.ResumeSessionID = "conv-9"
	args = buildAntigravityArgs(in, "/tmp/s.json", false)
	for flag, want := range map[string]string{"--model": "gemini-x", "--effort": "xhigh", "--conversation": "conv-9", "--settings": "/tmp/s.json"} {
		if v, ok := argAfter(args, flag); !ok || v != want {
			t.Errorf("%s = %q (ok=%v), want %q", flag, v, ok, want)
		}
	}
	if !strings.Contains(args[1], "resumed") {
		t.Errorf("resume prompt expected, got %q", args[1])
	}
}

func hasArg(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestAntigravityEffort(t *testing.T) {
	for _, l := range []string{"low", "medium", "high", "xhigh", "max"} {
		if v, ok := antigravityEffort(l); !ok || v != l {
			t.Errorf("%s -> %q,%v", l, v, ok)
		}
	}
	if _, ok := antigravityEffort(""); ok {
		t.Error("empty should omit")
	}
	if _, ok := antigravityEffort("bogus"); ok {
		t.Error("bogus should omit")
	}
}

func TestAntigravitySettingsContent(t *testing.T) {
	data, err := antigravitySettingsContent([]string{"git status*"}, []string{"rm -rf*", ""}, true, "")
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	if _, bad := top["mcpServers"]; bad || len(top) != 1 {
		t.Errorf("settings keys must be only permissions, got %s", data)
	}
	var got struct {
		Permissions struct{ Allow, Deny []string }
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Permissions.Deny) != 1 || got.Permissions.Deny[0] != "command(rm -rf)" {
		t.Errorf("deny = %v", got.Permissions.Deny)
	}
	if len(got.Permissions.Allow) != 2 || got.Permissions.Allow[0] != "command(git status)" || got.Permissions.Allow[1] != "mcp(task-editor/*)" {
		t.Errorf("allow = %v", got.Permissions.Allow)
	}

	data, _ = antigravitySettingsContent(nil, nil, false, "")
	if string(data) != "{}" {
		t.Errorf("empty settings = %s", data)
	}

	data, _ = antigravitySettingsContent(nil, nil, false, "gemini")
	if string(data) != `{"modelProvider":"gemini"}` {
		t.Errorf("provider-only settings = %s", data)
	}
	data, _ = antigravitySettingsContent([]string{"git status*"}, nil, false, "gemini")
	if !strings.Contains(string(data), `"modelProvider":"gemini"`) || !strings.Contains(string(data), "permissions") {
		t.Errorf("rules+provider settings = %s", data)
	}
}

// writeFakeAgy writes a shell script standing in for agy. It appends its argv
// (one line per invocation) to log, then runs body.
func writeFakeAgy(t *testing.T, body string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	bin = filepath.Join(dir, "agy")
	script := "#!/bin/sh\necho \"$*\" | head -c 4000 | tr '\\n' ' ' >> " + log + "\necho >> " + log + "\n" + body
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func runAgy(t *testing.T, r *AntigravityRunner, in agent.RunInput) (agent.Result, error) {
	t.Helper()
	logCh := make(chan agent.LogEntry, 1024)
	done := make(chan struct{})
	go func() {
		for range logCh {
		}
		close(done)
	}()
	res, err := r.Run(context.Background(), in, logCh)
	close(logCh)
	<-done
	return res, err
}

func TestAntigravityRunner_Success(t *testing.T) {
	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	bin, _ := writeFakeAgy(t, "cat '"+fixture+"'\n")
	r := &AntigravityRunner{BinaryPath: bin, PriceResolver: fakePriceResolver{inPer1M: 10, outPer1M: 20, known: true}}
	res, err := runAgy(t, r, agyInput(t))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "completed" || res.Outcome != "success" || res.SessionID != "conv-123" {
		t.Errorf("res = %+v", res)
	}
	if res.InputTokens != 1300 || res.OutputTokens != 200 || res.TurnsUsed != 2 || res.CostUSD <= 0 || res.CostUnknown {
		t.Errorf("usage/cost = %+v", res)
	}

	r.PriceResolver = fakePriceResolver{known: false}
	res, _ = runAgy(t, r, agyInput(t))
	if !res.CostUnknown {
		t.Errorf("expected CostUnknown, got %+v", res)
	}
}

func TestAntigravityRunner_ColdStartFallback(t *testing.T) {
	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	body := `case "$*" in
*--conversation*) echo 'conversation "old" not found' >&2; exit 1;;
esac
cat '` + fixture + "'\n"
	bin, log := writeFakeAgy(t, body)
	in := agyInput(t)
	in.ResumeSessionID = "old"
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, in)
	if err != nil || res.Status != "completed" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	data, _ := os.ReadFile(log)
	calls := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(calls) != 2 {
		t.Fatalf("calls = %d: %q", len(calls), calls)
	}
	if !strings.Contains(calls[0], "--conversation old") || strings.Contains(calls[1], "--conversation") {
		t.Errorf("calls = %q", calls)
	}
}

func TestAntigravityRunner_MaxTurns(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		sb.WriteString(`echo '{"type":"step_update","step_id":"` + string(rune('a'+i)) + `","step_type":"run_command","status":"DONE"}'` + "\n")
	}
	sb.WriteString("sleep 30\n")
	bin, _ := writeFakeAgy(t, sb.String())
	in := agyInput(t)
	in.AgentConfig.MaxTurns = 3
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, in)
	var mt *agent.ErrMaxTurns
	if !asErr(err, &mt) || mt.MaxTurns != 3 {
		t.Fatalf("err = %v", err)
	}
	if res.TurnsUsed < 4 || res.Status != "failed" {
		t.Errorf("res = %+v", res)
	}
}

func asErr[T any](err error, target *T) bool {
	e, ok := err.(T)
	if ok {
		*target = e
	}
	return ok
}

func TestAntigravityRunner_QuotaIsRateLimit(t *testing.T) {
	bin, _ := writeFakeAgy(t, "echo 'AGY_ERROR: You have exhausted your quota on this model.'\nexit 3\n")
	_, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, agyInput(t))
	var rl *agent.ErrRateLimit
	if !asErr(err, &rl) {
		t.Fatalf("err = %v, want ErrRateLimit", err)
	}
}

func TestAntigravityRunner_Exit3Fails(t *testing.T) {
	bin, _ := writeFakeAgy(t, "echo 'AGY_ERROR: model blew up'\nexit 3\n")
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, agyInput(t))
	if err != nil || res.Status != "failed" {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

func TestAntigravityRunner_Binary(t *testing.T) {
	var r AntigravityRunner
	if r.binary() != "agy" {
		t.Error("default binary")
	}
}

func TestAntigravityPermissionRule(t *testing.T) {
	cases := []struct{ in, want string }{
		{"rm -rf*", "command(rm -rf)"},
		{"rm -rf *", "command(rm -rf)"},
		{"git status", "command(git status)"},
		{"*", "command(regex:^.*$)"},
		{"git push * --force", `command(regex:^git push .* --force$)`},
		{"git * --force*", `command(regex:^git .* --force.*$)`},
		{"curl http://x.com/*?a=1 *", `command(regex:^curl http://x\.com/.*\?a=1 .*$)`},
		{"regex:^ls( |$)", "command(regex:^ls( |$))"},
		{"", ""},
		{"   ", ""},
	}
	for _, c := range cases {
		if got := antigravityPermissionRule(c.in); got != c.want {
			t.Errorf("rule(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	re := regexp.MustCompile(`^git push .* --force$`)
	if !re.MatchString("git push origin main --force") {
		t.Error("regex should match sample")
	}
}

func TestAntigravityRunner_GeminiKeySettings(t *testing.T) {
	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	const secret = "sekrit-key-123"
	tests := []struct {
		name     string
		cfgEnv   map[string]string
		envKey   string
		signedIn bool
		want     bool
	}{
		{"cfg key", map[string]string{"GEMINI_API_KEY": secret}, "", true, true},
		{"inherited key no token", nil, secret, false, true},
		{"inherited key with token", nil, secret, true, false},
		{"no key", nil, "", false, false},
		{"ADC beats inherited key", map[string]string{"AGY_ADC_AUTH": "1"}, secret, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GEMINI_API_KEY", tc.envKey)
			side := filepath.Join(t.TempDir(), "settings.out")
			body := `prev=""
for a in "$@"; do
  if [ "$prev" = "--settings" ]; then cat "$a" > '` + side + `'; fi
  prev="$a"
done
cat '` + fixture + "'\n"
			bin, log := writeFakeAgy(t, body)
			in := agyInput(t)
			in.AgentConfig.Env = tc.cfgEnv
			signedIn := tc.signedIn
			r := &AntigravityRunner{BinaryPath: bin, SignedIn: func() bool { return signedIn }}
			if res, err := runAgy(t, r, in); err != nil || res.Status != "completed" {
				t.Fatalf("res=%+v err=%v", res, err)
			}
			argv, _ := os.ReadFile(log)
			if strings.Contains(string(argv), secret) {
				t.Errorf("key leaked into argv: %s", argv)
			}
			got, err := os.ReadFile(side)
			if tc.want {
				if err != nil || string(got) != `{"modelProvider":"gemini"}` {
					t.Errorf("settings = %q err=%v", got, err)
				}
				if !strings.Contains(string(argv), "--settings") {
					t.Errorf("argv lacks --settings: %s", argv)
				}
			} else if err == nil || strings.Contains(string(argv), "--settings") {
				t.Errorf("unexpected settings %q argv=%s", got, argv)
			}
		})
	}
}

const agyEffortErr = `invalid model selection (--model "" --effort "max"): gemini-4-neon has no "max" effort (available: low, medium, high, xhigh)`

func TestAntigravityEffortRejected(t *testing.T) {
	rej, av, ok := antigravityEffortRejected(agyEffortErr)
	if !rej || !ok || strings.Join(av, ",") != "low,medium,high,xhigh" {
		t.Errorf("got %v %v %v", rej, av, ok)
	}
	rej, av, ok = antigravityEffortRejected(`x has no "max" effort`)
	if !rej || ok || len(av) != 0 {
		t.Errorf("no list: got %v %v %v", rej, av, ok)
	}
	if rej, _, _ := antigravityEffortRejected("something else"); rej {
		t.Error("unrelated line matched")
	}
}

func TestAntigravityFallbackEffort(t *testing.T) {
	cases := []struct {
		req  string
		av   []string
		want string
	}{
		{"max", []string{"low", "medium", "high", "xhigh"}, "xhigh"},
		{"xhigh", []string{"low", "high"}, "high"},
		{"low", []string{"medium", "high"}, "medium"},
		{"max", nil, ""},
		{"max", []string{"bogus"}, ""},
		{"high", []string{"high"}, ""},
	}
	for _, c := range cases {
		if got := antigravityFallbackEffort(c.req, c.av); got != c.want {
			t.Errorf("fallback(%q,%v)=%q want %q", c.req, c.av, got, c.want)
		}
	}
}

func agyCalls(t *testing.T, log string) []string {
	data, _ := os.ReadFile(log)
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestAntigravityRunner_EffortRetry(t *testing.T) {
	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	body := "case \"$*\" in\n*--effort\\ max*) echo '" + agyEffortErr + "' >&2; exit 1;;\nesac\ncat '" + fixture + "'\n"
	bin, log := writeFakeAgy(t, body)
	in := agyInput(t)
	in.AgentConfig.Effort = "max"
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, in)
	if err != nil || res.Status != "completed" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	calls := agyCalls(t, log)
	if len(calls) != 2 || !strings.Contains(calls[1], "--effort xhigh") {
		t.Errorf("calls = %q", calls)
	}
}

func TestAntigravityRunner_EffortRetryUnparseable(t *testing.T) {
	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	body := "case \"$*\" in\n*--effort*) echo 'm has no \"max\" effort' >&2; exit 1;;\nesac\ncat '" + fixture + "'\n"
	bin, log := writeFakeAgy(t, body)
	in := agyInput(t)
	in.AgentConfig.Effort = "max"
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, in)
	if err != nil || res.Status != "completed" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	calls := agyCalls(t, log)
	if len(calls) != 2 || strings.Contains(calls[1], "--effort") {
		t.Errorf("calls = %q", calls)
	}
}

func TestAntigravityRunner_EffortAndResumeCompose(t *testing.T) {
	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	body := "case \"$*\" in\n*--effort\\ max*) echo '" + agyEffortErr + "' >&2; exit 1;;\n*--conversation*) echo 'conversation \"old\" not found' >&2; exit 1;;\nesac\ncat '" + fixture + "'\n"
	bin, log := writeFakeAgy(t, body)
	in := agyInput(t)
	in.AgentConfig.Effort = "max"
	in.ResumeSessionID = "old"
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, in)
	if err != nil || res.Status != "completed" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	calls := agyCalls(t, log)
	if len(calls) != 3 || !strings.Contains(calls[2], "--effort xhigh") || strings.Contains(calls[2], "--conversation") {
		t.Errorf("calls = %q", calls)
	}
}

func TestAntigravityRunner_EffortNoLoop(t *testing.T) {
	bin, log := writeFakeAgy(t, "echo '"+agyEffortErr+"' >&2\nexit 1\n")
	in := agyInput(t)
	in.AgentConfig.Effort = "max"
	res, _ := runAgy(t, &AntigravityRunner{BinaryPath: bin}, in)
	if res.Status != "failed" {
		t.Errorf("res=%+v", res)
	}
	if calls := agyCalls(t, log); len(calls) != 2 {
		t.Errorf("calls = %q", calls)
	}
}

const agyRealInit = `{"event":"init","conversation_id":"37ca5c5b-0000-4000-8000-000000000001","init":{"model":"gemini-4-neon","cwd":"/w","tools":["read_file"]}}`

func TestParseAgy_RealInitShape(t *testing.T) {
	ev := classifyAgyJSON(agyRealInit)
	if ev.SessionID != "37ca5c5b-0000-4000-8000-000000000001" || ev.Model != "gemini-4-neon" {
		t.Fatalf("ev = %+v", ev)
	}
	ev = classifyAgyJSON(`{"type":"init","conversation_id":"conv-1","model":"m"}`)
	if ev.SessionID != "conv-1" || ev.Model != "m" {
		t.Fatalf("flat ev = %+v", ev)
	}
	ev = classifyAgyJSON(`{"event":"step_update","conversation_id":"c2","step_update":{"step_type":"tool","state":"ACTIVE"}}`)
	if ev.SessionID != "c2" {
		t.Fatalf("step ev = %+v", ev)
	}
	ev = classifyAgyJSON(`{"event":"step_update","step_update":{"id":"s1","step_type":"tool","state":"DONE"}}`)
	if ev.SessionID != "" {
		t.Fatalf("step id leaked as session: %+v", ev)
	}
}

func TestAntigravityRunner_MaxTurnsKeepsSessionID(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("echo '" + agyRealInit + "'\n")
	for i := 0; i < 10; i++ {
		sb.WriteString(`echo '{"type":"step_update","step_id":"` + string(rune('a'+i)) + `","step_type":"run_command","status":"DONE"}'` + "\n")
	}
	sb.WriteString("sleep 30\n")
	bin, _ := writeFakeAgy(t, sb.String())
	in := agyInput(t)
	in.AgentConfig.MaxTurns = 3
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin}, in)
	var mt *agent.ErrMaxTurns
	if !asErr(err, &mt) {
		t.Fatalf("err = %v", err)
	}
	if res.SessionID != "37ca5c5b-0000-4000-8000-000000000001" {
		t.Errorf("session id = %q", res.SessionID)
	}
}

func TestAntigravityRunner_CancelKeepsSessionID(t *testing.T) {
	bin, _ := writeFakeAgy(t, "echo '"+agyRealInit+"'\nsleep 30\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logCh := make(chan agent.LogEntry, 1024)
	go func() {
		for e := range logCh {
			if strings.Contains(e.Content, "37ca5c5b") {
				cancel()
			}
		}
	}()
	res, _ := (&AntigravityRunner{BinaryPath: bin}).Run(ctx, agyInput(t), logCh)
	close(logCh)
	if res.SessionID != "37ca5c5b-0000-4000-8000-000000000001" {
		t.Errorf("session id = %q", res.SessionID)
	}
}

// modelPriceResolver prices only the named model.
type modelPriceResolver struct{ model string }

func (m modelPriceResolver) Price(_ context.Context, model string) (float64, float64, bool) {
	if model == m.model {
		return 10, 20, true
	}
	return 0, 0, false
}

const agyBigUsageStep = `{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":1000000,"output_tokens":1000,"cache_read_tokens":0}}}`

func TestAntigravityRunner_BudgetKillKeepsSessionID(t *testing.T) {
	bin, _ := writeFakeAgy(t, "echo '"+agyRealInit+"'\necho '"+agyBigUsageStep+"'\nsleep 30\n")
	in := agyInput(t)
	in.AgentConfig.Model = "" // priced by the model agy reports in init.model
	in.CostBudgetUSD = 0.01
	start := time.Now()
	res, err := runAgy(t, &AntigravityRunner{BinaryPath: bin, PriceResolver: modelPriceResolver{"gemini-4-neon"}}, in)
	var ce *agent.ErrCostBudgetExceeded
	if !asErr(err, &ce) {
		t.Fatalf("err = %v, res = %+v", err, res)
	}
	if time.Since(start) > 15*time.Second {
		t.Errorf("kill was not prompt: %v", time.Since(start))
	}
	if res.SessionID != "37ca5c5b-0000-4000-8000-000000000001" || res.CostUSD <= 0 || res.Status != "failed" {
		t.Errorf("res = %+v", res)
	}
}

type agyCachedResolver struct{ fakePriceResolver }

func (agyCachedResolver) CachedInputPrice(context.Context, string) (float64, bool) { return 1, true }

// agyStepLine is a real-shape (agy 1.6.3) DONE agent_response step: 60k fresh
// input + 40k cache-read tokens, so normalised InputTokens=100k, cached=40k.
func agyStepLine(idx int) string {
	return fmt.Sprintf(`echo '{"event":"step_update","step_update":{"step_index":%d,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":60000,"output_tokens":0,"cache_read_tokens":40000}}}'`+"\n", idx)
}

func runAgyLogs(t *testing.T, r *AntigravityRunner, in agent.RunInput) (agent.Result, []string, error) {
	t.Helper()
	logCh := make(chan agent.LogEntry, 1024)
	res, err := r.Run(context.Background(), in, logCh)
	close(logCh)
	var logs []string
	for e := range logCh {
		logs = append(logs, e.Content)
	}
	return res, logs, err
}

func agyWatchdogInput(t *testing.T, budget, spent float64) agent.RunInput {
	in := agyInput(t)
	in.AgentConfig.Model = "gemini-x"
	in.CostBudgetUSD = budget
	in.CostSpentUSD = spent
	in.CostWarnRatio = 0.5
	return in
}

// per step: 60k*$10/M + 40k*$1/M = $0.64.
const agyStepCost = 0.64

func TestAntigravityRunner_CostWatchdogKillsRun(t *testing.T) {
	body := agyStepLine(1) + agyStepLine(1) + agyStepLine(2) + agyStepLine(3) + agyStepLine(4) + "sleep 30\n"
	bin, _ := writeFakeAgy(t, body)
	r := &AntigravityRunner{BinaryPath: bin, PriceResolver: agyCachedResolver{fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}}}
	start := time.Now()
	res, _, err := runAgyLogs(t, r, agyWatchdogInput(t, 1.5, 0))
	if time.Since(start) > 15*time.Second {
		t.Fatal("run was not stopped promptly")
	}
	var ce *agent.ErrCostBudgetExceeded
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v", err)
	}
	// Duplicate DONE for step 1 counted once: kill happens at step index 3.
	if math.Abs(ce.SpentUSD-3*agyStepCost) > 1e-9 || ce.BudgetUSD != 1.5 {
		t.Errorf("err = %+v", ce)
	}
	if res.Status != "failed" || res.InputTokens != 300000 || res.OutputTokens != 0 || !res.CostWarned {
		t.Errorf("res = %+v", res)
	}
	if math.Abs(res.CostUSD-3*agyStepCost) > 1e-9 {
		t.Errorf("cost = %v", res.CostUSD)
	}
}

func TestAntigravityRunner_CostWatchdogSubtractsPriorSpend(t *testing.T) {
	body := agyStepLine(1) + agyStepLine(2) + agyStepLine(3) + "sleep 30\n"
	bin, _ := writeFakeAgy(t, body)
	r := &AntigravityRunner{BinaryPath: bin, PriceResolver: agyCachedResolver{fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}}}
	// 1.0 already spent: headroom 0.5 -> kill after the first step (0.64).
	res, _, err := runAgyLogs(t, r, agyWatchdogInput(t, 1.5, 1.0))
	var ce *agent.ErrCostBudgetExceeded
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v", err)
	}
	if res.InputTokens != 100000 || math.Abs(res.CostUSD-agyStepCost) > 1e-9 {
		t.Errorf("res = %+v", res)
	}
}

func TestAntigravityRunner_BudgetUnpricedModelNoKill(t *testing.T) {
	bin, _ := writeFakeAgy(t, "echo '"+agyRealInit+"'\necho '"+agyBigUsageStep+"'\n")
	in := agyInput(t)
	in.CostBudgetUSD = 0.01
	logCh := make(chan agent.LogEntry, 1024)
	res, err := (&AntigravityRunner{BinaryPath: bin, PriceResolver: modelPriceResolver{"other"}}).Run(context.Background(), in, logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	found := false
	for e := range logCh {
		if strings.Contains(e.Content, "cost watchdog: no price for model") {
			found = true
		}
	}
	if !found || res.SessionID == "" {
		t.Errorf("found=%v res=%+v", found, res)
	}
}

func TestAntigravityRunner_CostWatchdogWarnOnly(t *testing.T) {
	body := agyStepLine(1) + agyStepLine(2) + `echo '{"event":"result","result":{"status":"SUCCESS","conversation_id":"c"}}'` + "\n"
	bin, _ := writeFakeAgy(t, body)
	r := &AntigravityRunner{BinaryPath: bin, PriceResolver: agyCachedResolver{fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}}}
	res, logs, err := runAgyLogs(t, r, agyWatchdogInput(t, 2.0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !res.CostWarned || res.Status != "completed" {
		t.Errorf("res = %+v", res)
	}
	found := false
	for _, l := range logs {
		found = found || strings.Contains(l, "warning threshold")
	}
	if !found {
		t.Errorf("no warning log: %q", logs)
	}
}

func TestAntigravityRunner_CostWatchdogUnpriced(t *testing.T) {
	for _, model := range []string{"gemini-x", ""} {
		body := agyStepLine(1) + agyStepLine(2) + agyStepLine(3) + agyStepLine(4) + "\n"
		bin, _ := writeFakeAgy(t, body)
		r := &AntigravityRunner{BinaryPath: bin, PriceResolver: fakePriceResolver{known: false}}
		in := agyWatchdogInput(t, 0.1, 0)
		in.AgentConfig.Model = model
		_, logs, err := runAgyLogs(t, r, in)
		if err != nil {
			t.Fatalf("model %q: %v", model, err)
		}
		n := 0
		for _, l := range logs {
			if strings.Contains(l, "can't be enforced") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("model %q: unpriced lines = %d: %q", model, n, logs)
		}
	}
}

func TestAntigravityRunner_CostWatchdogResumedRunIgnoresResultUsage(t *testing.T) {
	small := `echo '{"event":"step_update","step_update":{"step_index":%d,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":1000,"output_tokens":10,"cache_read_tokens":0}}}'` + "\n"
	body := fmt.Sprintf(small, 4) + fmt.Sprintf(small, 5) + fmt.Sprintf(small, 6) +
		`echo '{"event":"result","result":{"status":"SUCCESS","conversation_id":"c","usage":{"input_tokens":50000000,"output_tokens":9000000,"cache_read_tokens":0}}}'` + "\n"
	bin, _ := writeFakeAgy(t, body)
	r := &AntigravityRunner{BinaryPath: bin, PriceResolver: agyCachedResolver{fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}}}
	in := agyWatchdogInput(t, 1.0, 0)
	in.ResumeSessionID = "c"
	res, _, err := runAgyLogs(t, r, in)
	if err != nil {
		t.Fatal(err)
	}
	if res.InputTokens != 3000 || res.OutputTokens != 30 {
		t.Errorf("res = %+v", res)
	}
}

func TestAntigravityRunner_ErrorMessageStepsNotTurns(t *testing.T) {
	var sb strings.Builder
	for i := 20; i < 25; i++ {
		sb.WriteString(fmt.Sprintf(`echo '{"event":"step_update","step_update":{"conversation_id":"c1","step_index":%d,"state":"DONE","step_type":"error_message"}}'`+"\n", i))
	}
	sb.WriteString(`echo '{"event":"step_update","step_update":{"step_index":30,"state":"DONE","step_type":"error_message","message":"You have exhausted your quota on this model."}}'` + "\n")
	sb.WriteString(`echo '{"type":"step_update","step_id":"a","step_type":"run_command","status":"DONE"}'` + "\n")
	sb.WriteString(`echo '{"type":"step_update","step_id":"b","step_type":"run_command","status":"DONE"}'` + "\n")
	sb.WriteString(`echo '{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"OUTCOME: success","finished_reason":"stop"}}'` + "\n")
	bin, _ := writeFakeAgy(t, sb.String())
	in := agyInput(t)
	in.AgentConfig.MaxTurns = 3
	res, logs, err := runAgyLogs(t, &AntigravityRunner{BinaryPath: bin}, in)
	if err != nil || res.Status != "completed" || res.Outcome != "success" || res.TurnsUsed != 2 {
		t.Fatalf("res = %+v err = %v", res, err)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "agy reported an error and continued (step ") {
		t.Errorf("logs = %q", logs)
	}
}
