// Package server answers PlanService (proto/connect.proto).
package server

import "encoding/json"

// PlanState is example.connect.v1.PlanState.
type PlanState int32

const (
	StateUnspecified PlanState = 0
	StatePending     PlanState = 1
	StateRunning     PlanState = 2
	StateSucceeded   PlanState = 3
	StateFailed      PlanState = 4
)

// Plan is a plan as the scheduler holds it.
type Plan struct {
	ID        string
	RowsDone  int64
	Started   bool
	Finished  bool
	Cancelled bool
	Err       error
}

type planStatus struct {
	PlanID   string    `json:"plan_id"`
	State    PlanState `json:"state"`
	RowsDone int64     `json:"rows_done"`
}

func stateOf(p Plan) PlanState {
	switch {
	case p.Err != nil, p.Cancelled:
		return StateFailed
	case p.Finished:
		return StateSucceeded
	case p.Started:
		return StateRunning
	}
	return StatePending
}

// GetPlan is the PlanStatus of p on the wire.
func GetPlan(p Plan) ([]byte, error) {
	return json.Marshal(planStatus{PlanID: p.ID, State: stateOf(p), RowsDone: p.RowsDone})
}
