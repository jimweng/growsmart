package video

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Video is a queued video.
type Video struct {
	ID, YouTubeID, Channel, Title, Status string
	Attempts                              int
}

// Summarizer turns a video into the Markdown described in prompts/summarize.md.
type Summarizer interface {
	// Check reports a problem that would make every video fail.
	Check(ctx context.Context) error
	Summarize(ctx context.Context, v Video) (string, error)
	Model() string
}

// Classifier labels a summarized video.
type Classifier interface {
	Classify(ctx context.Context, v Video, summaryMD string) (Classification, error)
	Model() string
}

// Runner runs an external command.
type Runner func(ctx context.Context, stdin, name string, args ...string) (stdout, stderr string, err error)

// Exec is the real Runner. Commands run outside the repo, so that tools which
// look at their working directory do not see project files.
func Exec(ctx context.Context, stdin, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = os.TempDir()
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return out.String(), errOut.String(), err
}

func cliError(what, stderr string, err error) error {
	stderr = strings.TrimSpace(stderr)
	if r := []rune(stderr); len(r) > 300 {
		stderr = string(r[:300])
	}
	return fmt.Errorf("%s: %w: %s", what, err, stderr)
}

// ErrNotLoggedIn means no video can be summarized until someone logs in again.
var ErrNotLoggedIn = errors.New("NotebookLM 登入已失效，請執行 nlm login")

// NotebookLM summarizes videos with the nlm CLI.
type NotebookLM struct{ Run Runner }

func (NotebookLM) Model() string { return "notebooklm" }

func (n NotebookLM) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, errOut, err := n.Run(ctx, "", "nlm", "login", "--check")
	if err != nil || !strings.Contains(out+errOut, "Authentication valid") {
		return ErrNotLoggedIn
	}
	return nil
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)

func (n NotebookLM) Summarize(ctx context.Context, v Video) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	title := "[GrowSmart] " + strings.Join(strings.Fields(v.Title), " ")
	out, errOut, err := n.Run(ctx, "", "nlm", "notebook", "create", title)
	if err != nil {
		return "", cliError("create notebook", errOut, err)
	}
	id := uuidPattern.FindString(out)
	if id == "" {
		return "", errors.New("create notebook: no ID in output")
	}
	defer func() {
		// Use a new context: the notebook must go even if ctx has expired.
		dctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, e, err := n.Run(dctx, "", "nlm", "notebook", "delete", id, "--confirm"); err != nil {
			log.Printf("%v (notebook %s)", cliError("delete notebook", e, err), id)
		}
	}()

	if _, errOut, err := n.Run(ctx, "", "nlm", "source", "add", id, "--youtube", WatchURL(v.YouTubeID), "--wait", "--wait-timeout", "300"); err != nil {
		return "", cliError("add source", errOut, err)
	}
	out, errOut, err = n.Run(ctx, "", "nlm", "source", "list", id, "--json")
	if err != nil {
		return "", cliError("list sources", errOut, err)
	}
	var sources []struct{ Status int }
	if err := json.Unmarshal([]byte(out), &sources); err != nil {
		return "", fmt.Errorf("list sources: %w", err)
	}
	if len(sources) != 1 || sources[0].Status != 2 { // 2 = ready
		return "", errors.New("video source is not ready, it may have no transcript yet")
	}

	out, errOut, err = n.Run(ctx, "", "nlm", "query", "notebook", id, summarizePrompt, "--json", "--timeout", "600")
	if err != nil {
		return "", cliError("query notebook", errOut, err)
	}
	var reply any
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		return "", fmt.Errorf("query notebook: %w", err)
	}
	md := findAnswer(reply)
	if i := strings.Index(md, "## "); i > 0 {
		md = md[i:]
	}
	return strings.TrimSpace(md), CheckSummary(md)
}

// findAnswer returns the first "answer" string, which nlm nests at varying depths.
func findAnswer(v any) string {
	switch v := v.(type) {
	case map[string]any:
		if s, ok := v["answer"].(string); ok {
			return s
		}
		for _, child := range v {
			if s := findAnswer(child); s != "" {
				return s
			}
		}
	case []any:
		for _, child := range v {
			if s := findAnswer(child); s != "" {
				return s
			}
		}
	}
	return ""
}

const classifyModel = "claude-haiku-5-5"

// ClaudeCLI classifies videos with `claude -p`.
type ClaudeCLI struct{ Run Runner }

func (ClaudeCLI) Model() string { return classifyModel }

func (c ClaudeCLI) Classify(ctx context.Context, v Video, summaryMD string) (Classification, error) {
	prompt := fmt.Sprintf("<video>\n<title>%s</title>\n<channel>%s</channel>\n<summary>\n%s\n</summary>\n</video>\n\n請替這支影片分類。",
		html.EscapeString(v.Title), html.EscapeString(v.Channel), html.EscapeString(summaryMD))
	var last error
	for range 2 { // the model occasionally breaks a rule the schema cannot express
		got, err := c.once(ctx, prompt)
		if err == nil {
			return got, nil
		}
		last = err
	}
	return Classification{}, last
}

func (c ClaudeCLI) once(ctx context.Context, prompt string) (Classification, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	out, errOut, err := c.Run(ctx, prompt, "claude", "-p", "--model", classifyModel,
		"--safe-mode", "--tools", "", "--strict-mcp-config", "--no-session-persistence",
		"--system-prompt", classifySystem, "--json-schema", classifySchema, "--output-format", "json")
	if err != nil {
		return Classification{}, cliError("claude", errOut, err)
	}
	var reply struct {
		IsError bool            `json:"is_error"`
		Output  *Classification `json:"structured_output"`
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		return Classification{}, fmt.Errorf("claude output: %w", err)
	}
	if reply.IsError || reply.Output == nil {
		return Classification{}, errors.New("claude returned no structured output")
	}
	if err := reply.Output.Validate(); err != nil {
		return Classification{}, err
	}
	return *reply.Output, nil
}
