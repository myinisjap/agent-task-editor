package providers

import (
	"errors"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

func bigArgvInput(t *testing.T) agent.RunInput {
	return agent.RunInput{Task: agent.Task{Title: "t", Description: strings.Repeat("x", 200*1024)}, RepoPath: t.TempDir()}
}

func assertSmallArgs(t *testing.T, args []string) {
	t.Helper()
	for _, a := range args {
		if len(a) >= 128*1024 {
			t.Fatalf("argv element of %d bytes", len(a))
		}
	}
}

func TestStdinProvidersKeepLargePromptOutOfArgv(t *testing.T) {
	in := bigArgvInput(t)
	for _, resume := range []string{"", "s1"} {
		in.ResumeSessionID = resume
		args := buildCodexArgs(in)
		assertSmallArgs(t, args)
		if args[len(args)-1] != "-" {
			t.Fatalf("codex last arg = %q", args[len(args)-1])
		}
		if resume == "" && !strings.Contains(codexPrompt(in), strings.Repeat("x", 1000)) { // resume sends only the resume prompt
			t.Fatal("codex prompt missing description")
		}
		assertSmallArgs(t, buildOpencodeArgs(in))
		assertSmallArgs(t, buildQwenArgs(in, nil))
	}
	in.ResumeSessionID = ""
	if !strings.Contains(opencodePrompt(in), strings.Repeat("x", 1000)) || !strings.Contains(buildQwenPrompt(in), strings.Repeat("x", 1000)) {
		t.Fatal("stdin prompt missing description")
	}
}

func TestCheckArgvLimits(t *testing.T) {
	if err := checkArgvLimits("claude", []string{"a", "b"}, agent.RunInput{}); err != nil {
		t.Fatal(err)
	}
	in := bigArgvInput(t)
	err := checkArgvLimits("claude", []string{buildPrompt(in)}, in)
	var pt *agent.ErrPromptTooLarge
	if !errors.As(err, &pt) {
		t.Fatalf("err = %v", err)
	}
	if pt.BiggestPart != "task description" || !strings.Contains(err.Error(), "120 KiB") || !strings.Contains(err.Error(), "task description") {
		t.Fatalf("err = %v, part %q", err, pt.BiggestPart)
	}
	var tr interface{ Transient() bool }
	if errors.As(err, &tr) {
		t.Fatal("prompt-too-large must not be transient")
	}
}
