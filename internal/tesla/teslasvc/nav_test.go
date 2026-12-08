package teslasvc

import (
	"errors"
	"testing"

	"github.com/compdani/jackery-monitor/internal/tesla"
)

func TestNavOverrides(t *testing.T) {
	cfg := tesla.Config{NavTransport: tesla.TransportSigned, NavStopDelaySeconds: 5}
	got, err := NavOverrides(cfg, map[string]any{"transport": tesla.TransportREST, "max_distance_m": 50.0, "stop_delay_seconds": 0.0})
	if err != nil || got.NavTransport != tesla.TransportREST || got.PlaceMaxDistanceM != 50 || got.NavStopDelaySeconds != -1 {
		t.Fatalf("overrides %+v %v", got, err)
	}
	for _, bad := range []map[string]any{{"transport": "carrier-pigeon"}, {"max_distance_m": 1.0}, {"stop_delay_seconds": 1.5}} {
		if _, err := NavOverrides(cfg, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestValidRequestID(t *testing.T) {
	for id, want := range map[string]bool{"req-0001-abc": true, "short": false, "has space 123": false} {
		if ValidRequestID(id) != want {
			t.Fatalf("ValidRequestID(%q) != %v", id, want)
		}
	}
}

func TestFinishJobSummarizesStopFailures(t *testing.T) {
	job := &Job{}
	finishJob(job, []tesla.StopResult{{Index: 0, OK: true}, {Index: 1, Error: "bad place"}, {Index: 2, Error: "not sent: earlier stop failed"}, {Index: 3, Error: "timeout"}}, nil)
	if job.Status != "failed" || job.Error != "stop 2: bad place (and 1 more stops)" {
		t.Fatalf("job %+v", job)
	}
	job = &Job{}
	finishJob(job, nil, errors.New("asleep"))
	if job.Status != "failed" || job.Error != "asleep" {
		t.Fatalf("job %+v", job)
	}
}
