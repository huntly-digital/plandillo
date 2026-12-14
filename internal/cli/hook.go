package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"plandillo/internal/toolcatalog"
)

const (
	startReminder = "Plandillo: for tracked work, follow the Plandillo workflow. Answer board questions with reads and respect a request to skip tracking."
	endChecklist  = "Plandillo end checklist: tick finished steps, add_note the result, move_tasks to done only if checks passed, " +
		"record findings with report_issue and list their IDs, check get_board doing and offer the next task by priority. " +
		"For read-only requests or untracked work, finish without planner writes."
)

// hook answers the SessionStart and Stop hooks of Claude Code and Codex the same way on every system. It reads only
// stdin, the session transcript and local files, never the board, and exits 0 so a hook never breaks the agent.
func (a *app) hook(args []string) error {
	if len(args) != 1 {
		return usageError("usage: plandillo-cli hook session-start|stop")
	}
	switch args[0] {
	case "session-start":
		// The hook's stdout becomes context for the session.
		if _, err := fmt.Fprintln(a.stdout, startReminder); err != nil {
			return err
		}
		if n, _ := stale(skillReport(a.skillDirs(), nil)); n > 0 {
			_, err := fmt.Fprintf(a.stdout, "Plandillo skills outdated or missing: %d; suggest that the user runs plandillo-cli skills update.\n", n)
			return err
		}
		return nil
	case "stop":
		// Block the first stop of a turn that worked on a card and recorded nothing; the second stop (stop_hook_active)
		// passes. A turn that cannot be read is blocked too, so a changed transcript format does not silence the hook.
		var in struct {
			Active     bool   `json:"stop_hook_active"`
			Transcript string `json:"transcript_path"`
			Last       string `json:"last_assistant_message"` // the transcript may lag behind it
		}
		b, _ := io.ReadAll(io.LimitReader(a.stdin, 1<<20))
		if json.Unmarshal(b, &in) == nil && in.Active {
			return nil
		}
		if t, ok := lastTurn(in.Transcript); ok && (!t.worked || t.recorded || !cardID.MatchString(t.text+"\n"+in.Last)) {
			return nil
		}
		out, _ := json.Marshal(map[string]string{"decision": "block", "reason": endChecklist})
		_, err := fmt.Fprintln(a.stdout, string(out))
		return err
	}
	return usageError("unknown hook %q; use session-start or stop", args[0])
}

var (
	// shortcut: the hook does not know the project keys, so SHA-256 looks like a card too and costs one extra reminder;
	// read the keys from the board if that gets noisy.
	cardID     = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,4}-\d{2,}\b`)
	publishes  = regexp.MustCompile(`\bgit(\s+-[cC]\s+\S+)*\s+commit\b|\bgh\s+pr\s+create\b`)
	boardWrite = func() *regexp.Regexp {
		var names []string
		for _, t := range toolcatalog.MCPTools {
			if t.Group == "write" {
				names = append(names, t.Name)
			}
		}
		// An MCP tool name, a Code Mode call or a plandillo-cli command.
		return regexp.MustCompile(`(__|\bcodemode\.|\bplandillo-cli\s[^|;&]*)(` + strings.Join(names, "|") + `)\b`)
	}()
)

// turn is what the stop hook needs to know about the agent's current turn.
type turn struct {
	text     string // the user's request and the commands that commit or open a pull request
	worked   bool   // edited a file, committed or opened a pull request
	recorded bool   // wrote to the board
}

func (t *turn) call(name, input string) {
	switch name {
	case "Edit", "MultiEdit", "Write", "NotebookEdit", "apply_patch":
		t.worked = true
		return // the edited text may mention board tools
	}
	if publishes.MatchString(input) {
		t.worked = true
		t.text += "\n" + input
	}
	t.recorded = t.recorded || boardWrite.MatchString(name+" "+input)
}

// lastTurn reads the last turn from a Claude Code or Codex transcript (JSON Lines); ok is false when there is none.
func lastTurn(path string) (t turn, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return t, false
	}
	defer func() { _ = f.Close() }()
	type part struct {
		Type, Text, Name string
		Input            json.RawMessage
	}
	for r := bufio.NewReader(f); ; {
		line, err := r.ReadBytes('\n')
		var e struct {
			Type                string
			IsMeta, IsSidechain bool
			Message             struct{ Content json.RawMessage } // Claude Code
			Payload             struct {                          // Codex
				Type, Role, Name, Namespace, Arguments, Input string
				Content                                       json.RawMessage
			}
		}
		_ = json.Unmarshal(line, &e) // a line of another shape leaves the fields it does not have empty
		var parts []part
		p := e.Payload
		switch {
		case e.Type == "user" && !e.IsMeta && !e.IsSidechain:
			var text string
			if json.Unmarshal(e.Message.Content, &text) != nil {
				_ = json.Unmarshal(e.Message.Content, &parts)
				for _, part := range parts {
					if part.Type == "tool_result" {
						parts = nil
						break
					}
					text += part.Text + "\n"
				}
				if parts == nil {
					break // a tool result continues the turn
				}
			}
			t, ok = turn{text: text}, true
		case e.Type == "assistant":
			_ = json.Unmarshal(e.Message.Content, &parts)
			for _, part := range parts {
				if part.Type == "tool_use" {
					t.call(part.Name, string(part.Input))
				}
			}
		case p.Type == "task_started" || p.Type == "turn_started":
			t, ok = turn{}, true
		case p.Type == "message" && p.Role == "user":
			_ = json.Unmarshal(p.Content, &parts)
			for _, part := range parts {
				// Codex adds its own context as user messages.
				if !strings.HasPrefix(part.Text, "<") && !strings.HasPrefix(part.Text, "# AGENTS.md") {
					t.text += "\n" + part.Text
				}
			}
		case p.Type == "function_call":
			t.call(p.Namespace+"__"+p.Name, p.Arguments)
		case p.Type == "custom_tool_call":
			t.call(p.Name, p.Input)
		}
		if err != nil {
			return t, ok && errors.Is(err, io.EOF)
		}
	}
}
