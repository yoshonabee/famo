package agentcli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"famo/internal/agent"
)

// The operations below are shared by the command-line interface and the MCP
// server so both enforce the same validation and optimistic version checks.

type project struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Color           string `json:"color"`
	WorkspaceDir    string `json:"workspace_dir"`
	WorkspacePrompt string `json:"workspace_prompt"`
	Version         int    `json:"version"`
}

type todayResult struct {
	Date      string          `json:"date"`
	Workspace agent.Workspace `json:"workspace"`
	Tasks     []task          `json:"tasks"`
}

type contextResult struct {
	Task      task            `json:"task"`
	Workspace agent.Workspace `json:"workspace"`
}

func validateDate(date string) error {
	if _, err := time.Parse(time.DateOnly, date); err != nil || strings.HasPrefix(date, "0000-") {
		return errors.New("date must be a valid YYYY-MM-DD")
	}
	return nil
}

func listToday(ctx context.Context, c *client, date string) (todayResult, error) {
	if date == "" {
		date = time.Now().Format(time.DateOnly)
	}
	if err := validateDate(date); err != nil {
		return todayResult{}, err
	}
	workspace, err := readWorkspace(ctx, c)
	if err != nil {
		return todayResult{}, err
	}
	all, err := call[[]task](ctx, c, "/tasks", nil)
	if err != nil {
		return todayResult{}, err
	}
	today := make([]task, 0)
	for _, t := range all {
		if t.ScheduledDate == date && t.CompletedAt == nil {
			today = append(today, t)
		}
	}
	return todayResult{Date: date, Workspace: workspace, Tasks: today}, nil
}

func taskContext(ctx context.Context, c *client, id string) (contextResult, error) {
	if strings.TrimSpace(id) == "" {
		return contextResult{}, errors.New("task ID is required")
	}
	current, err := call[struct {
		task
		Workspace *agent.Workspace `json:"workspace"`
	}](ctx, c, taskPath(id)+"/context", nil)
	if err != nil {
		return contextResult{}, err
	}
	if current.Workspace == nil {
		// Older API versions return the task alone and only support a global workspace.
		workspace, err := readWorkspace(ctx, c)
		if err != nil {
			return contextResult{}, err
		}
		current.Workspace = &workspace
	}
	return contextResult{Task: current.task, Workspace: *current.Workspace}, nil
}

func listProjects(ctx context.Context, c *client) ([]project, error) {
	return call[[]project](ctx, c, "/projects", nil)
}

// resolveProject accepts a Project ID or a unique, case-insensitive name.
func resolveProject(ctx context.Context, c *client, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	projects, err := listProjects(ctx, c)
	if err != nil {
		return "", err
	}
	var matches []project
	for _, p := range projects {
		if p.ID == ref {
			return p.ID, nil
		}
		if strings.EqualFold(p.Name, ref) {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].ID, nil
	case 0:
		return "", fmt.Errorf("no Project matches %q; list projects to find its ID", ref)
	default:
		return "", fmt.Errorf("several Projects match %q; use the Project ID", ref)
	}
}

func addTask(ctx context.Context, c *client, title, date, projectRef string) (task, error) {
	if strings.TrimSpace(title) == "" {
		return task{}, errors.New("a task title is required")
	}
	if date != "" {
		if err := validateDate(date); err != nil {
			return task{}, err
		}
	}
	projectID, err := resolveProject(ctx, c, projectRef)
	if err != nil {
		return task{}, err
	}
	body := map[string]string{"title": title, "scheduled_date": date}
	if projectID != "" {
		body["project_id"] = projectID
	}
	return call[task](ctx, c, "/tasks", body)
}

func updateTask(ctx context.Context, c *client, id string, version int, description *string, links []string) (task, error) {
	a := action{Op: "update", Version: version, Description: description}
	for _, link := range links {
		a.Links = append(a.Links, map[string]string{"url": link})
	}
	if description == nil && len(a.Links) == 0 {
		return task{}, errors.New("update requires a description or at least one link")
	}
	return act(ctx, c, id, a)
}

func completeTask(ctx context.Context, c *client, id string, version int) (task, error) {
	return act(ctx, c, id, action{Op: "complete_task", Version: version})
}

func act(ctx context.Context, c *client, id string, a action) (task, error) {
	if strings.TrimSpace(id) == "" {
		return task{}, errors.New("task ID is required")
	}
	if a.Version < 1 {
		return task{}, errors.New("provide the current task version")
	}
	return call[task](ctx, c, taskPath(id)+"/actions", a)
}
