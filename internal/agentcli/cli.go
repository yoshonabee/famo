package agentcli

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"famo/internal/agent"
)

//go:embed famo/SKILL.md
var skill string

type task struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	ScheduledDate string     `json:"scheduled_date"`
	ProjectID     string     `json:"project_id,omitempty"`
	CompletedAt   *time.Time `json:"completed_at"`
	Version       int        `json:"version"`
	Links         []struct {
		URL string `json:"url"`
	} `json:"links"`
}

type action struct {
	Op          string              `json:"op"`
	Version     int                 `json:"version"`
	Description *string             `json:"description,omitempty"`
	Links       []map[string]string `json:"links,omitempty"`
}

const usage = `Usage: famo-agent [--api-info PATH | --url URL] [--client-name NAME] COMMAND
  today [--date YYYY-MM-DD]              List unfinished tasks and workspace
  context ID                             Read a task and its workspace
  projects                               List Projects
  add --title TEXT [--date YYYY-MM-DD] [--project ID|NAME]
                                         Create a task (undated by default)
  update ID --version N [--description TEXT] [--link URL]...
                                         Update notes or append links
  complete ID --version N                Mark a task complete
  mcp                                    Run a stdio MCP server with the same tools
  pair [--scopes read,write,complete] [--token-stdin]
                                         Request access, or store a token from famo token create
  unpair                                 Forget this client's stored token
  cli install | uninstall                 Manage the command in ~/.local/bin
  skill install [--dir DIR]               Install the Famo skill
`

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return RunIO(ctx, args, os.Stdin, stdout, stderr)
}

// RunIO is Run with an explicit standard input, which the MCP server reads.
func RunIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	result, err := run(ctx, args, stdin, stdout, stderr)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if err == nil {
		if result == nil {
			return 0
		}
		if err = json.NewEncoder(stdout).Encode(result); err == nil {
			return 0
		}
	}
	var response *responseError
	if errors.As(err, &response) {
		_ = json.NewEncoder(stderr).Encode(response)
		if response.Status == 409 {
			return 3
		}
	} else {
		_ = json.NewEncoder(stderr).Encode(map[string]string{"error": err.Error()})
	}
	return 1
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (any, error) {
	flags := commandFlags(agent.CLIName)
	directURL := flags.String("url", "", "explicit loopback API URL")
	infoPath := flags.String("api-info", "", "desktop API discovery file")
	clientName := flags.String("client-name", "", "connection name shown in Famo (default famo-agent)")
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	sess := session{
		directURL: *directURL, infoPath: *infoPath, clientName: *clientName,
		store: newTokenStore(), pair: true,
		notify: func(message string) { _ = json.NewEncoder(stderr).Encode(map[string]string{"notice": message}) },
	}
	if sess.clientName == "" {
		sess.clientName = defaultClientName
	}
	args = flags.Args()
	if len(args) == 0 {
		return nil, flag.ErrHelp
	}
	command, args := args[0], args[1:]
	switch command {
	case "help":
		return nil, flag.ErrHelp
	case "cli":
		return installCLI(args)
	case "skill":
		return installSkill(args)
	case "mcp":
		flags := commandFlags("mcp")
		if err := parseFlags(flags, args); err != nil {
			return nil, err
		}
		sess.notify = func(message string) { fmt.Fprintln(stderr, message) }
		server := newMCPServer(func(ctx context.Context, name string, fn func(*client) (any, error)) (any, error) {
			s := sess
			if *clientName == "" {
				s.clientName = name
			}
			return s.withClient(ctx, fn)
		})
		return nil, server.serve(ctx, stdin, stdout)
	case "pair":
		return runPair(ctx, sess, args, stdin)
	case "unpair":
		if err := parseFlags(commandFlags("unpair"), args); err != nil {
			return nil, err
		}
		c, err := connect(ctx, sess.directURL, sess.infoPath)
		if err != nil {
			return nil, err
		}
		defer c.http.CloseIdleConnections()
		if err := sess.store.remove(sess.account(c)); err != nil {
			return nil, err
		}
		return map[string]any{"client_name": sess.clientName, "removed": true,
			"note": "Revoke the connection in Famo under Settings → Agents to invalidate the token everywhere"}, nil
	case "today", "context", "projects", "add", "update", "complete":
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			return nil, flag.ErrHelp
		}
		return sess.withClient(ctx, func(c *client) (any, error) { return runTaskCommand(ctx, c, command, args) })
	default:
		return nil, fmt.Errorf("unknown command %q. Run famo-agent --help", command)
	}
}

func runPair(ctx context.Context, sess session, args []string, stdin io.Reader) (any, error) {
	flags := commandFlags("pair")
	scopes := flags.String("scopes", "", "comma-separated scopes (default read,write,complete)")
	fromStdin := flags.Bool("token-stdin", false, "store a token created with famo token create, read from standard input")
	if err := parseFlags(flags, args); err != nil {
		return nil, err
	}
	c, err := connect(ctx, sess.directURL, sess.infoPath)
	if err != nil {
		return nil, err
	}
	defer c.http.CloseIdleConnections()
	if !c.authRequired {
		return nil, errors.New("this Famo API does not use access tokens; update Famo")
	}
	output := map[string]any{"client_name": sess.clientName, "paired": true, "stored_in": sess.store.describe()}
	var token string
	if *fromStdin {
		data, err := io.ReadAll(io.LimitReader(stdin, 4096))
		if err != nil {
			return nil, err
		}
		token = strings.TrimSpace(string(data))
		c.token = token
		// Any authenticated response proves the token; 403 means it lacks the read scope.
		if _, err := readWorkspace(ctx, c); err != nil {
			var response *responseError
			if !errors.As(err, &response) || response.Status != 403 {
				return nil, fmt.Errorf("Famo did not accept the token: %w", err)
			}
		}
	} else {
		var requested []string
		if *scopes != "" {
			for _, scope := range strings.Split(*scopes, ",") {
				requested = append(requested, strings.TrimSpace(scope))
			}
		}
		result, err := requestPairing(ctx, c, sess.clientName, requested, sess.notify)
		if err != nil {
			return nil, err
		}
		token = result.Token
		output["connection_id"], output["scopes"] = result.Connection.ID, result.Connection.Scopes
	}
	if err := sess.store.save(sess.account(c), token); err != nil {
		return nil, err
	}
	return output, nil
}

func runTaskCommand(ctx context.Context, c *client, command string, args []string) (any, error) {
	flags := commandFlags(command)
	switch command {
	case "today":
		date := flags.String("date", time.Now().Format(time.DateOnly), "date in local time")
		if err := parseFlags(flags, args); err != nil {
			return nil, err
		}
		return listToday(ctx, c, *date)
	case "context":
		if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
			return nil, errors.New("usage: famo-agent context ID")
		}
		return taskContext(ctx, c, args[0])
	case "projects":
		if err := parseFlags(flags, args); err != nil {
			return nil, err
		}
		return listProjects(ctx, c)
	case "add":
		title := flags.String("title", "", "task title")
		date := flags.String("date", "", "scheduled date")
		projectRef := flags.String("project", "", "Project ID or name")
		if err := parseFlags(flags, args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(*title) == "" {
			return nil, errors.New("add requires --title")
		}
		return addTask(ctx, c, *title, *date, *projectRef)
	case "update", "complete":
		if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
			return nil, fmt.Errorf("%s requires a task ID before its flags", command)
		}
		var version int
		var description *string
		var links []string
		flags.IntVar(&version, "version", 0, "current task version")
		if command == "update" {
			flags.Func("description", "replace task notes (empty clears notes)", func(value string) error {
				description = &value
				return nil
			})
			flags.Func("link", "append URL (repeatable)", func(value string) error {
				links = append(links, value)
				return nil
			})
		}
		if err := parseFlags(flags, args[1:]); err != nil {
			return nil, err
		}
		if version < 1 {
			return nil, errors.New("provide the current task version with --version")
		}
		if command == "complete" {
			return completeTask(ctx, c, args[0], version)
		}
		if description == nil && len(links) == 0 {
			return nil, errors.New("update requires --description or --link")
		}
		return updateTask(ctx, c, args[0], version, description, links)
	}
	return nil, fmt.Errorf("unknown task command %q", command)
}

func taskPath(id string) string { return "/tasks/" + url.PathEscape(id) }

func readWorkspace(ctx context.Context, c *client) (agent.Workspace, error) {
	return call[agent.Workspace](ctx, c, "/agent/workspace", nil)
}

func commandFlags(name string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return flags
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return nil
}

func installCLI(args []string) (any, error) {
	if len(args) != 1 || (args[0] != "install" && args[0] != "uninstall") {
		return nil, errors.New("usage: famo-agent cli install | uninstall")
	}
	paths, err := agent.UserCLIPaths()
	if err != nil {
		return nil, err
	}
	install := args[0] == "install"
	if install {
		executable, err := os.Executable()
		if err != nil {
			return nil, err
		}
		if err := paths.Install(executable); err != nil {
			return nil, err
		}
	} else if err := paths.Remove(); err != nil {
		return nil, err
	}
	return struct {
		Path      string `json:"path"`
		Installed bool   `json:"installed"`
	}{paths.Command, install}, nil
}

func installSkill(args []string) (any, error) {
	if len(args) == 0 || args[0] != "install" {
		return nil, errors.New("usage: famo-agent skill install [--dir DIR]")
	}
	flags := commandFlags("skill install")
	dir := flags.String("dir", "", "skills directory of the local agent")
	if err := parseFlags(flags, args[1:]); err != nil {
		return nil, err
	}
	if *dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		*dir = filepath.Join(home, ".agents", "skills")
	}
	path, err := filepath.Abs(filepath.Join(*dir, "famo", "SKILL.md"))
	if err != nil {
		return nil, err
	}
	if err := agent.InstallFile(path, 0644, strings.NewReader(skill)); err != nil {
		return nil, err
	}
	return map[string]string{"path": path}, nil
}
