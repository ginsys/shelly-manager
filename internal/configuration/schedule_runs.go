package configuration

import (
	"encoding/json"
	"fmt"
)

// storedResult reads the result of a run as text, through a serializer that opens a sealed one.
type storedResult struct {
	Results string `gorm:"serializer:text"`
}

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
		// Read as text: the model's decoder would fail the whole query on a damaged result. A run
		// with no result has no row here.
		var stored []storedResult
		err := s.db.Model(&DriftDetectionRun{}).Select("results").
			Where("id = ? AND results IS NOT NULL", runs[i].ID).Find(&stored).Error
		if err != nil {
			return nil, fmt.Errorf("read the result of the drift run: %w", err)
		}
		if len(stored) == 0 || stored[0].Results == "" {
			continue
		}
		// A result that cannot be read leaves its run without numbers, and the list readable.
		if _, counts, err := readRunResult(json.RawMessage(stored[0].Results)); err == nil {
			summaries[i].Counts = counts
		} else {
			s.logger.WithFields(map[string]any{"run_id": runs[i].ID, "error": err.Error(), "component": "configuration"}).
				Warn("Could not read the result of a drift run")
		}
	}
	return summaries, nil
}
