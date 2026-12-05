package desktop

import (
	"slices"
	"testing"

	"famo/internal/tasks"
)

func TestRejectionCodesCombineTasksAndCollections(t *testing.T) {
	status := tasks.SyncStatus{
		Rejections: []tasks.SyncRejection{
			{TaskID: "a", Status: 422, Code: "limit_exceeded"},
			{TaskID: "b", Status: 413},
			{TaskID: "c", Status: 422, Code: "limit_exceeded"},
		},
		Collections: &tasks.CollectionSyncStatus{Rejection: 422, RejectionCode: "quota_exceeded"},
	}
	if got := rejectionCodes(status); !slices.Equal(got, []string{"", "limit_exceeded", "quota_exceeded"}) {
		t.Fatalf("rejection codes: %q", got)
	}
	if got := rejectionCodes(tasks.SyncStatus{}); got == nil || len(got) != 0 {
		t.Fatalf("empty rejection codes: %#v", got)
	}
}
