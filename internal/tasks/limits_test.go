package tasks

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type protocolLimits struct {
	Limits struct {
		Title       int `json:"title_max_length"`
		Description int `json:"description_max_length"`
		Links       int `json:"links_max_count"`
		LinkURL     int `json:"link_url_max_length"`
		ProjectName int `json:"project_name_max_length"`
		BoardName   int `json:"board_name_max_length"`
	} `json:"limits"`
	Cases []struct {
		Field    string `json:"field"`
		Target   string `json:"target"`
		Length   int    `json:"length"`
		Accepted bool   `json:"accepted"`
	} `json:"limit_cases"`
}

func readProtocolLimits(t *testing.T) protocolLimits {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "sync", "protocol-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var protocol protocolLimits
	if err := json.Unmarshal(raw, &protocol); err != nil {
		t.Fatal(err)
	}
	return protocol
}

func TestLimitsMatchProtocol(t *testing.T) {
	limits := readProtocolLimits(t).Limits
	for name, pair := range map[string][2]int{
		"title":        {limits.Title, MaxTitleLength},
		"description":  {limits.Description, MaxDescriptionLength},
		"links":        {limits.Links, MaxLinks},
		"link_url":     {limits.LinkURL, MaxLinkURLLength},
		"project_name": {limits.ProjectName, MaxProjectNameLength},
		"board_name":   {limits.BoardName, MaxBoardNameLength},
	} {
		if pair[0] == 0 || pair[0] != pair[1] {
			t.Errorf("%s limit: protocol %d, Go %d", name, pair[0], pair[1])
		}
	}
}

// limitInput mirrors the Worker test: multi-byte text checks that lengths
// count code points rather than bytes.
func limitInput(field string, length int) CreateInput {
	in := CreateInput{Title: "Task"}
	switch field {
	case "title":
		in.Title = strings.Repeat("界", length)
	case "description":
		in.Description = strings.Repeat("界", length)
	case "links":
		for i := range length {
			in.Links = append(in.Links, Link{URL: "https://example.com/" + strconv.Itoa(i)})
		}
	case "link_url":
		prefix := "https://example.com/"
		in.Links = []Link{{URL: prefix + strings.Repeat("a", length-len(prefix))}}
	}
	return in
}

func TestSharedLimitCasesApplyToLocalWrites(t *testing.T) {
	store := openTest(t)
	ctx := t.Context()
	for i, c := range readProtocolLimits(t).Cases {
		var err error
		name := strings.Repeat("界", c.Length-1) + strconv.Itoa(i%10)
		switch c.Field {
		case "project_name":
			_, err = store.CreateProject(ctx, ProjectInput{Name: name})
		case "board_name":
			_, err = store.CreateBoard(ctx, BoardInput{Name: name})
		default:
			_, err = store.Create(ctx, limitInput(c.Field, c.Length))
		}
		if c.Accepted && err != nil {
			t.Errorf("%s at %d rejected: %v", c.Field, c.Length, err)
		}
		if !c.Accepted && !errors.Is(err, ErrInvalid) {
			t.Errorf("%s at %d accepted: %v", c.Field, c.Length, err)
		}
		if c.Target == "task" && !c.Accepted {
			var limit *LimitError
			if !errors.As(err, &limit) && !strings.Contains(err.Error(), "最多") {
				t.Errorf("%s error does not describe the limit: %v", c.Field, err)
			}
		}
	}
}

func TestEditsRejectGrowthPastLimits(t *testing.T) {
	store := openTest(t)
	ctx := t.Context()
	task := createTest(t, store)
	long := strings.Repeat("a", MaxTitleLength+1)
	if _, err := store.Act(ctx, task.ID, Action{Op: "rename", Title: &long, Version: task.Version}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("rename past the limit: %v", err)
	}
	links := make([]Link, MaxLinks+1)
	for i := range links {
		links[i] = Link{URL: "https://example.com/" + strconv.Itoa(i)}
	}
	if _, err := store.Act(ctx, task.ID, Action{Op: "add_link", Links: links, Version: task.Version}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("links past the limit: %v", err)
	}
}

func TestOversizedTasksFromEarlierVersionsStayEditable(t *testing.T) {
	long := Task{Title: strings.Repeat("a", MaxTitleLength+1), Description: strings.Repeat("b", MaxDescriptionLength+1)}
	edited := long
	edited.ScheduledDate = "2026-11-01"
	if err := checkTaskLimits(edited, &long); err != nil {
		t.Fatalf("unchanged oversized fields blocked an edit: %v", err)
	}
	edited.Title += "c"
	var limit *LimitError
	if err := checkTaskLimits(edited, &long); !errors.As(err, &limit) || limit.Field != "title" {
		t.Fatalf("changed oversized title: %v", err)
	}
	if err := CheckTaskLimits(long); !errors.As(err, &limit) || limit.Field != "title" || limit.Limit != MaxTitleLength {
		t.Fatalf("sync check: %v", err)
	}
}
