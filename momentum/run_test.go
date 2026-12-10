package momentum

import (
	"testing"
	"time"
)

func TestPreviewDeadlineFollowsStartTime(t *testing.T) {
	loc := time.FixedZone("CST", 8*60*60)
	for _, hm := range []string{"10:00", "14:55", "14:58", "20:00"} {
		t.Run(hm, func(t *testing.T) {
			start, err := time.ParseInLocation("2006-01-02 15:04", "2026-12-10 "+hm, loc)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := pipelineContext(start)
			defer cancel()
			if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(start.Add(5*time.Minute)) {
				t.Fatalf("start %v, deadline %v", start, deadline)
			}
		})
	}
}
