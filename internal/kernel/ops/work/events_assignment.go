package work

func (e *workEventEdit) assign(id, commitment string, fields map[string]any) error {
	workID := fields["work"].(string)
	work, _ := e.Record(workID)
	if prior, _ := work.Fields["assignment"].(string); prior != "" {
		if err := e.update(prior, "Assignment", map[string]any{"state": "superseded"}); err != nil {
			return err
		}
	}

	supports, err := e.assignmentSupports(workID)
	if err != nil {
		return err
	}
	fields["state"] = "current"
	if len(supports) != 0 {
		fields["work_supports"] = supports
	}
	if err := e.create(id, "Assignment", commitment, fields); err != nil {
		return err
	}

	update := map[string]any{
		"state": "assigned", "generation": fields["generation"], "assignment": id,
		"candidate": nil, "result": nil, "accepted_outcome": nil, "closed_outcome": nil,
	}
	if _, found := work.Fields["causes"]; found {
		update["causes"] = []any{}
	}
	return e.update(workID, "WorkItem", update)
}

// assignmentSupports captures outcomes of direct WorkItem dependencies at assignment time.
func (e *workEventEdit) assignmentSupports(workID string) (map[string]any, error) {
	supports := make(map[string]any)
	for _, edge := range e.Edges {
		if edge.Kind != "depends_on" || edge.FromID != workID {
			continue
		}
		target, found := e.Record(edge.ToID)
		if !found {
			return nil, invalidWorkEvent(e.revision, "missing dependency "+edge.ToID)
		}
		if target.Kind != "WorkItem" {
			continue
		}
		outcome := target.Fields["closed_outcome"]
		if target.Fields["state"] != "closed" || outcome == nil {
			return nil, invalidWorkEvent(e.revision, "dependency has no closed outcome: "+edge.ToID)
		}
		supports[edge.ToID] = outcome
	}
	return supports, nil
}
