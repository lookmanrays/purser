package view

// AssignmentHeldBy matches the recorded executor in a commitment, including
// assignments that have since been retired.
func (v *View) AssignmentHeldBy(assignmentID, commitmentID, actorID string) bool {
	row := v.records[assignmentID]
	return row.Kind == "Assignment" && row.Commitment == commitmentID && row.Fields["executor"] == actorID
}
