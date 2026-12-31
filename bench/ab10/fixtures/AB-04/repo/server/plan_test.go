package server

import (
	"errors"
	"testing"
)

func TestGetPlan(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan Plan
		want string
	}{
		{"pending", Plan{ID: "p"}, `{"plan_id":"p","state":1,"rows_done":0}`},
		{"running", Plan{ID: "p", Started: true, RowsDone: 7}, `{"plan_id":"p","state":2,"rows_done":7}`},
		{"succeeded", Plan{ID: "p", Started: true, Finished: true}, `{"plan_id":"p","state":3,"rows_done":0}`},
		{"failed", Plan{ID: "p", Started: true, Err: errors.New("disk")}, `{"plan_id":"p","state":4,"rows_done":0}`},
		{"cancelled is not a failure", Plan{ID: "p", Started: true, Cancelled: true}, `{"plan_id":"p","state":5,"rows_done":0}`},
	} {
		got, err := GetPlan(tc.plan)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: GetPlan = %s, %v; want %s", tc.name, got, err, tc.want)
		}
	}
}
