package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// StartOptions configures `labctl playground start`.
type StartOptions struct {
	Playground string
	Title      string
}

// Client abstracts the subset of labctl commands labrig uses.
type Client interface {
	List(ctx context.Context, all bool) ([]Session, error)
	Start(ctx context.Context, opts StartOptions) (string, error)
	SSHRun(ctx context.Context, id, machine, user string, stdin io.Reader, stdout, stderr io.Writer, remoteArgs ...string) error
	SSHInteractive(ctx context.Context, id, machine, user string) error
	OpenBrowser(ctx context.Context, id string) (string, error)
	OpenIDE(ctx context.Context, ide, id, machine string) error
	Destroy(ctx context.Context, id string) error
	Catalog(ctx context.Context, filter string) ([]string, error)
}

// ExecClient invokes the real labctl CLI binary.
type ExecClient struct {
	Bin string
}

// NewExecClient returns an ExecClient bound to "labctl" on PATH unless overridden.
func NewExecClient(bin string) *ExecClient {
	if strings.TrimSpace(bin) == "" {
		bin = "labctl"
	}
	return &ExecClient{Bin: bin}
}

func (c *ExecClient) checkBin() error {
	if _, err := exec.LookPath(c.Bin); err != nil {
		return fmt.Errorf("labctl binary %q not found on PATH: install from https://labs.iximiuz.com/cli", c.Bin)
	}
	return nil
}

func (c *ExecClient) List(ctx context.Context, all bool) ([]Session, error) {
	if err := c.checkBin(); err != nil {
		return nil, err
	}
	args := []string{"playground", "list", "-o", "json"}
	if all {
		args = append(args, "-a")
	}
	out, stderr, err := c.runCapture(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("labctl playground list failed: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return ParseSessionsJSON(out)
}

func (c *ExecClient) Start(ctx context.Context, opts StartOptions) (string, error) {
	if err := c.checkBin(); err != nil {
		return "", err
	}
	args := []string{"playground", "start", "-q"}
	if strings.TrimSpace(opts.Title) != "" {
		args = append(args, "--title", opts.Title)
	}
	args = append(args, opts.Playground)
	out, stderr, err := c.runCapture(ctx, args...)
	if err != nil {
		return "", fmt.Errorf("labctl playground start %q failed: %w (%s)", opts.Playground, err, strings.TrimSpace(stderr))
	}
	id := strings.TrimSpace(out)
	// Handle occasional multi-line output by taking the final non-empty token.
	lines := strings.Split(id, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		cand := strings.TrimSpace(lines[i])
		if cand != "" {
			return cand, nil
		}
	}
	return "", errors.New("labctl playground start returned an empty playground ID")
}

func (c *ExecClient) SSHRun(
	ctx context.Context,
	id, machine, user string,
	stdin io.Reader,
	stdout, stderr io.Writer,
	remoteArgs ...string,
) error {
	if err := c.checkBin(); err != nil {
		return err
	}
	args := []string{"ssh"}
	if strings.TrimSpace(machine) != "" {
		args = append(args, "--machine", machine)
	}
	if strings.TrimSpace(user) != "" {
		args = append(args, "--user", user)
	}
	args = append(args, id, "--")
	args = append(args, remoteArgs...)

	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func (c *ExecClient) SSHInteractive(ctx context.Context, id, machine, user string) error {
	if err := c.checkBin(); err != nil {
		return err
	}
	args := []string{"ssh"}
	if strings.TrimSpace(machine) != "" {
		args = append(args, "--machine", machine)
	}
	if strings.TrimSpace(user) != "" {
		args = append(args, "--user", user)
	}
	args = append(args, id)

	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (c *ExecClient) OpenBrowser(ctx context.Context, id string) (string, error) {
	if err := c.checkBin(); err != nil {
		return "", err
	}
	out, stderr, err := c.runCapture(ctx, "playground", "open", id)
	if err != nil {
		return "", fmt.Errorf("labctl playground open failed: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return strings.TrimSpace(out), nil
}

func (c *ExecClient) OpenIDE(ctx context.Context, ide, id, machine string) error {
	if err := c.checkBin(); err != nil {
		return err
	}
	args := []string{"ide", ide, id}
	if strings.TrimSpace(machine) != "" {
		args = append(args, "--machine", machine)
	}
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (c *ExecClient) Destroy(ctx context.Context, id string) error {
	if err := c.checkBin(); err != nil {
		return err
	}
	_, stderr, err := c.runCapture(ctx, "playground", "destroy", "-q", id)
	if err != nil {
		return fmt.Errorf("labctl playground destroy %q failed: %w (%s)", id, err, strings.TrimSpace(stderr))
	}
	return nil
}

func (c *ExecClient) Catalog(ctx context.Context, filter string) ([]string, error) {
	if err := c.checkBin(); err != nil {
		return nil, err
	}
	args := []string{"playground", "catalog", "-q"}
	if strings.TrimSpace(filter) != "" {
		args = append(args, "-f", filter)
	}
	out, stderr, err := c.runCapture(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("labctl playground catalog failed: %w (%s)", err, strings.TrimSpace(stderr))
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(strings.ToLower(line), "available playgrounds") {
			continue
		}
		names = append(names, line)
	}
	return names, nil
}

func (c *ExecClient) runCapture(ctx context.Context, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// ParseSessionsJSON decodes `labctl playground list -o json` output, accepting
// JSON `[]` or `null` when no sessions exist while rejecting empty output,
// null array elements, or entries with missing/blank session IDs.
func ParseSessionsJSON(raw string) ([]Session, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty output from labctl playground list -o json")
	}
	if trimmed == "null" {
		return nil, nil
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &rawItems); err != nil {
		return nil, fmt.Errorf("parse labctl JSON: %w", err)
	}
	if len(rawItems) == 0 {
		return nil, nil
	}
	sessions := make([]Session, 0, len(rawItems))
	for i, item := range rawItems {
		itemTrimmed := strings.TrimSpace(string(item))
		if itemTrimmed == "" || itemTrimmed == "null" {
			return nil, fmt.Errorf("parse labctl JSON: session entry %d is null", i)
		}
		var s Session
		if err := json.Unmarshal(item, &s); err != nil {
			return nil, fmt.Errorf("parse labctl JSON: session entry %d: %w", i, err)
		}
		if strings.TrimSpace(s.ID) == "" {
			return nil, fmt.Errorf("parse labctl JSON: session entry %d is missing id", i)
		}
		sessions = append(sessions, s)
	}
	return sessions, nil
}
