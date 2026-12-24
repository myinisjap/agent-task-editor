package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// resumeSpec says how a chat CLI should (re)start. It is resolved per launch by
// resolveChatResume, because "continue the most recent session" is not
// chat-unique for every CLI (OpenCode scopes sessions per git project, and all
// worktrees of a repo are one project).
type resumeSpec struct {
	Resume       bool   // codex/qwen/antigravity: continue-most-recent-in-cwd form (cwd-scoped)
	SessionID    string // opencode: --session <id>; claude: --resume <id>
	NewSessionID string // claude: --session-id <id> for a fresh start
}

// opencodeLookupTimeout bounds the `opencode session list` lookup. A var so
// tests can shorten it.
var opencodeLookupTimeout = 8 * time.Second

// chatNamespace is a fixed UUID namespace for deriving per-chat Claude ids.
var chatNamespace = uuid.MustParse("5f0c1d2e-8a4b-4c6d-9e3f-a1b2c3d4e5f6")

// chatClaudeSessionID derives a stable Claude session UUID from the chat id.
func chatClaudeSessionID(chatID string) string {
	return uuid.NewSHA1(chatNamespace, []byte("ate-chat:"+chatID)).String()
}

// canonPath cleans p and resolves symlinks when possible.
func canonPath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// envLookup returns the last value of key in env.
func envLookup(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

// resolveChatResume turns the coarse "this chat launched before" flag into the
// concrete per-chat resume form. env is the environment the chat CLI will
// get (before agentuser adjusts HOME). Never uses --continue for OpenCode or
// Claude. Caller holds TerminalManager.mu; the OpenCode lookup (cold start of a
// chat with an existing worktree only) blocks other attaches for at most
// opencodeLookupTimeout.
func resolveChatResume(provider, chatID, workDir string, resume bool, env []string) resumeSpec {
	switch provider {
	case "opencode":
		if !resume {
			return resumeSpec{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), opencodeLookupTimeout)
		defer cancel()
		id, err := findOpencodeSession(ctx, env, workDir)
		if err != nil {
			slog.Warn("opencode session lookup failed; starting fresh", "chat_id", chatID, "err", err)
			return resumeSpec{}
		}
		return resumeSpec{SessionID: id}
	case "claude":
		id := chatClaudeSessionID(chatID)
		cfg := claudeConfigDir(agentuser.Env(env))
		matches, _ := filepath.Glob(filepath.Join(cfg, "projects", "*", id+".jsonl"))
		for _, m := range matches {
			if claudeHasConversation(m) {
				return resumeSpec{SessionID: id}
			}
			// Left behind by a launch that never got a message; --session-id
			// would be refused as "already in use", so clear it.
			_ = os.Remove(m)
		}
		if resume {
			// Chats created before per-chat ids: newest conversation in this
			// worktree's project dir.
			if legacy := newestClaudeConversation(filepath.Join(cfg, "projects", encodeClaudeProject(canonPath(workDir)))); legacy != "" {
				return resumeSpec{SessionID: legacy}
			}
		}
		return resumeSpec{NewSessionID: id}
	case "antigravity":
		// --continue falls back to a parent/child dir's conversation when this
		// worktree has none, so only resume once the chat got user input.
		return resumeSpec{Resume: resume && agyChatUsed(workDir, chatID)}
	case "codex_cli", "qwen_code":
		// codex `resume --last` filters by cwd by default; qwen's --continue is
		// scoped to the project dir, which qwen derives from the target cwd.
		return resumeSpec{Resume: resume}
	}
	return resumeSpec{}
}

// findOpencodeSession returns the id of the newest session whose directory is
// dir, or "" when none. It runs as the agent user with the chat's env so it
// reads the same store. The `mise x` wrapper / runtime PATH are not applied:
// they only add toolchain PATH entries, not affect opencode's data dir. No -n:
// the list is project-wide, so the newest entry may be another worktree's.
func findOpencodeSession(ctx context.Context, env []string, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "opencode", "session", "list", "--format", "json")
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	agentuser.Apply(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	s := bytes.TrimSpace(out)
	if len(s) == 0 || string(s) == "[]" {
		return "", nil
	}
	var list []struct {
		ID        string `json:"id"`
		Directory string `json:"directory"`
		Updated   int64  `json:"updated"`
	}
	if err := json.Unmarshal(s, &list); err != nil {
		return "", err
	}
	want := canonPath(dir)
	best, bestAt := "", int64(-1)
	for _, e := range list {
		if e.ID == "" || canonPath(e.Directory) != want {
			continue
		}
		if e.Updated > bestAt {
			best, bestAt = e.ID, e.Updated
		}
	}
	return best, nil
}

// claudeConfigDir is $CLAUDE_CONFIG_DIR, else <HOME>/.claude, read from env.
func claudeConfigDir(env []string) string {
	if d := envLookup(env, "CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home := envLookup(env, "HOME")
	if home == "" {
		if c := agentuser.Current(); c.Enabled {
			home = c.Home
		} else {
			home, _ = os.UserHomeDir()
		}
	}
	return filepath.Join(home, ".claude")
}

// encodeClaudeProject mirrors Claude's cwd->dir encoding.
func encodeClaudeProject(p string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, p)
}

// claudeHasConversation reports whether the transcript has a user message. A
// file that exists but cannot be fully read (e.g. 0600 owned by the agent user,
// or a scan error) counts as a conversation: it must never be treated as empty
// (and so deleted or overwritten) just because we could not look inside.
func claudeHasConversation(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return !os.IsNotExist(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		l := sc.Bytes()
		if bytes.Contains(l, []byte(`"type":"user"`)) || bytes.Contains(l, []byte(`"type": "user"`)) {
			return true
		}
	}
	return sc.Err() != nil
}

// newestClaudeConversation returns the session id (basename) of the newest
// transcript in dir that has a conversation, or "".
func newestClaudeConversation(dir string) string {
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	best, bestAt := "", time.Time{}
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil || !claudeHasConversation(f) {
			continue
		}
		if best == "" || fi.ModTime().After(bestAt) {
			best, bestAt = strings.TrimSuffix(filepath.Base(f), ".jsonl"), fi.ModTime()
		}
	}
	return best
}

// chatGitAdminDir returns the git admin dir of the worktree at workDir, or ""
// when it cannot be determined. It never shells out to git.
func chatGitAdminDir(workDir string) string {
	dot := filepath.Join(workDir, ".git")
	fi, err := os.Stat(dot)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return dot
	}
	b, err := os.ReadFile(dot)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:"); ok {
			d := strings.TrimSpace(rest)
			if d == "" {
				return ""
			}
			if !filepath.IsAbs(d) {
				d = filepath.Join(workDir, d)
			}
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				return d
			}
			return ""
		}
	}
	return ""
}

// agyChatMarkerPath is the per-chat "agy received input" marker, kept in the
// worktree's git admin dir (invisible to git status, removed with the worktree).
func agyChatMarkerPath(workDir, chatID string) string {
	d := chatGitAdminDir(workDir)
	if d == "" || chatID == "" || len(chatID) > 128 {
		return ""
	}
	for _, r := range chatID {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
		if !ok {
			return ""
		}
	}
	name := "ate-chat-agy-used-" + chatID
	if !filepath.IsLocal(name) || strings.Contains(name, "..") {
		return ""
	}
	return filepath.Join(d, name)
}

// agyChatUsed reports whether the chat's agy has received input. Unknown is false.
func agyChatUsed(workDir, chatID string) bool {
	p := agyChatMarkerPath(workDir, chatID)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// markAgyChatUsed records that the chat received input. Best effort.
func markAgyChatUsed(workDir, chatID string) {
	p := agyChatMarkerPath(workDir, chatID)
	if p == "" {
		return
	}
	if err := os.WriteFile(p, []byte(time.Now().UTC().Format(time.RFC3339)), 0o644); err != nil {
		slog.Warn("could not write antigravity chat marker", "chat_id", chatID, "err", err)
	}
}
