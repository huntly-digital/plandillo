package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
)

// codexThread runs one launch through the Codex App Server (learn.chatgpt.com/docs/app-server): `codex app-server`
// speaks JSON-RPC 2.0 without the "jsonrpc" field, one JSON object per line on stdio. It sends initialize and
// initialized, starts a thread in dir (thread/start), hands its ID to started, sends prompt as the first message
// (turn/start) and waits for turn/completed. The thread is stored by Codex like any other local chat.
func codexThread(ctx context.Context, codex, dir, approval, sandbox, prompt string, started func(threadID string) error) error {
	cmd := exec.CommandContext(ctx, codex, "app-server")
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("start %s app-server: %w", codex, err)
	}
	c := &rpcConn{enc: json.NewEncoder(stdin), in: bufio.NewScanner(stdout)}
	c.in.Buffer(make([]byte, 64<<10), 16<<20) // item events carry whole command outputs
	err = c.thread(dir, approval, sandbox, prompt, started)
	_ = stdin.Close() // app-server exits at the end of its input
	if werr := cmd.Wait(); err == nil && werr != nil && ctx.Err() == nil {
		err = fmt.Errorf("codex app-server: %w", werr)
	}
	if ctx.Err() != nil {
		return errors.New("the runner stopped before Codex finished")
	}
	return err
}

type rpcConn struct {
	enc  *json.Encoder
	in   *bufio.Scanner
	next int64
}

type rpcMessage struct {
	ID     *json.RawMessage `json:"id,omitempty"`
	Method string           `json:"method,omitempty"`
	Params json.RawMessage  `json:"params,omitempty"`
	Result json.RawMessage  `json:"result,omitempty"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type turnCompleted struct {
	Turn struct {
		Status string `json:"status"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"turn"`
}

func (c *rpcConn) thread(dir, approval, sandbox, prompt string, started func(string) error) error {
	var done *turnCompleted
	onNote := func(m rpcMessage) error {
		if m.Method == "turn/completed" {
			done = &turnCompleted{}
			return json.Unmarshal(m.Params, done)
		}
		return nil
	}
	if err := c.call("initialize", map[string]any{"clientInfo": map[string]string{"name": "plandillo_runner", "title": "Plandillo runner", "version": Version}}, nil, onNote); err != nil {
		return err
	}
	if err := c.enc.Encode(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return err
	}
	var th struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := c.call("thread/start", map[string]any{"cwd": dir, "approvalPolicy": approval, "sandbox": sandbox}, &th, onNote); err != nil {
		return err
	}
	if th.Thread.ID == "" {
		return errors.New("thread/start returned no thread id")
	}
	if err := started(th.Thread.ID); err != nil {
		return err
	}
	input := []map[string]string{{"type": "text", "text": prompt}}
	if err := c.call("turn/start", map[string]any{"threadId": th.Thread.ID, "input": input}, nil, onNote); err != nil {
		return err
	}
	for done == nil {
		m, err := c.read()
		if err != nil {
			return err
		}
		if err = onNote(m); err != nil {
			return err
		}
	}
	if done.Turn.Status == "completed" {
		return nil
	}
	if done.Turn.Error != nil && done.Turn.Error.Message != "" {
		return fmt.Errorf("codex turn %s: %s", done.Turn.Status, done.Turn.Error.Message)
	}
	return fmt.Errorf("codex turn %s", done.Turn.Status)
}

// call sends a request and reads until its response, passing notifications to onNote on the way.
func (c *rpcConn) call(method string, params, out any, onNote func(rpcMessage) error) error {
	id := c.next
	c.next++
	if err := c.enc.Encode(map[string]any{"method": method, "id": id, "params": params}); err != nil {
		return fmt.Errorf("codex app-server %s: %w", method, err)
	}
	want, _ := json.Marshal(id)
	for {
		m, err := c.read()
		if err != nil {
			return fmt.Errorf("codex app-server %s: %w", method, err)
		}
		if m.ID == nil || m.Method != "" {
			if err = onNote(m); err != nil {
				return err
			}
			continue
		}
		if string(*m.ID) != string(want) {
			continue
		}
		if m.Error != nil {
			return fmt.Errorf("codex app-server %s: %s", method, m.Error.Message)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(m.Result, out)
	}
}

// read returns the next notification or response. Requests from the server (approvals, questions) get an error
// answer: the runner starts threads with approvalPolicy "never" and has nobody to ask.
func (c *rpcConn) read() (rpcMessage, error) {
	for c.in.Scan() {
		var m rpcMessage
		if err := json.Unmarshal(c.in.Bytes(), &m); err != nil {
			continue // not a protocol line
		}
		if m.ID != nil && m.Method != "" {
			reply := map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "plandillo runner cannot answer " + m.Method}}
			if err := c.enc.Encode(reply); err != nil {
				return m, err
			}
			continue
		}
		return m, nil
	}
	if err := c.in.Err(); err != nil {
		return rpcMessage{}, err
	}
	return rpcMessage{}, io.ErrUnexpectedEOF
}
