package diagnostics

// Event is a usage-statistics event name. Only the names below are ever
// counted or sent; Track ignores anything else.
type Event string

const (
	AppLaunched    Event = "app_launched"
	TaskCreated    Event = "task_created"
	ProjectCreated Event = "project_created"
	BoardCreated   Event = "board_created"
	AgentWrite     Event = "agent_write"
)

// Events is the fixed allowlist of usage events.
var Events = []Event{AppLaunched, TaskCreated, ProjectCreated, BoardCreated, AgentWrite}

func allowed(e Event) bool {
	for _, known := range Events {
		if e == known {
			return true
		}
	}
	return false
}

// Bucket reduces an exact count to a coarse range so reports cannot be used to
// reconstruct precise activity.
func Bucket(n int) string {
	switch {
	case n <= 0:
		return "0"
	case n == 1:
		return "1"
	case n <= 5:
		return "2-5"
	case n <= 20:
		return "6-20"
	case n <= 100:
		return "21-100"
	default:
		return ">100"
	}
}
