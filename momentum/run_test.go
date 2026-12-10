package momentum

import (
	"testing"
	"time"
)

func TestValidateClosePreviewTime(t *testing.T) {
	loc := time.FixedZone("CST", 8*60*60)
	tests := []struct {
		name    string
		hour    int
		minute  int
		wantErr bool
	}{
		{name: "before window", hour: 14, minute: 44, wantErr: true},
		{name: "recommended time", hour: 14, minute: 50},
		{name: "after window", hour: 14, minute: 57, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, 8, 18, tt.hour, tt.minute, 0, 0, loc)
			err := validateClosePreviewTime(now)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateClosePreviewTime() error=%v, wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

func TestStylePreviewDeadlineFollowsStartTime(t *testing.T) {
	loc := time.FixedZone("CST", 8*60*60)
	for _, hm := range []string{"10:00", "14:55", "14:58", "20:00"} {
		t.Run(hm, func(t *testing.T) {
			start, err := time.ParseInLocation("2006-01-02 15:04", "2026-12-10 "+hm, loc)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := pipelineContext(start, "style-preview")
			defer cancel()
			if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(start.Add(5*time.Minute)) {
				t.Fatalf("start %v, deadline %v", start, deadline)
			}
		})
	}
}
