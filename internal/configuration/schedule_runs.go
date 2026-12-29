package configuration

import "fmt"

// ListDriftScheduleRuns returns the newest runs of a schedule first, at most limit of them, without
// their results (a result document holds a whole fleet) and with what each found in numbers. A
// schedule that does not exist is gorm.ErrRecordNotFound; one with no run yet gives an empty list.
func (s *Service) ListDriftScheduleRuns(scheduleID uint, limit int) ([]DriftRunSummary, error) {
	if err := s.db.Select("id").First(&DriftDetectionSchedule{}, scheduleID).Error; err != nil {
		return nil, err
	}
	runs := []DriftDetectionRun{}
	err := s.db.Omit("results").Where("schedule_id = ?", scheduleID).
		Order("started_at DESC, id DESC").Limit(limit).Find(&runs).Error
	if err != nil {
		return nil, fmt.Errorf("read the runs of the drift schedule: %w", err)
	}
	// One result at a time, so that the list never holds them all.
	summaries := make([]DriftRunSummary, len(runs))
	for i := range runs {
		summaries[i].DriftDetectionRun = runs[i]
		var one DriftDetectionRun
		if err := s.db.Select("id", "results").Where("id = ?", runs[i].ID).Find(&one).Error; err != nil {
			return nil, fmt.Errorf("read the result of the drift run: %w", err)
		}
		if len(one.Results) == 0 {
			continue
		}
		// A result that cannot be read leaves its run without numbers, and the list readable.
		if _, counts, err := readRunResult(one.Results); err == nil {
			summaries[i].Counts = counts
		} else {
			s.logger.WithFields(map[string]any{"run_id": runs[i].ID, "error": err.Error(), "component": "configuration"}).
				Warn("Could not read the result of a drift run")
		}
	}
	return summaries, nil
}
