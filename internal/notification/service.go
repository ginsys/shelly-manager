package notification

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// ErrChannelNotFound and ErrRuleNotFound report an id that nothing holds. The channel text is the one
// the older paths return, so a caller that compares the text keeps working.
var (
	ErrChannelNotFound = errors.New("notification channel not found")
	ErrRuleNotFound    = errors.New("notification rule not found")
)

// Service handles notification operations
type Service struct {
	db          *gorm.DB
	logger      *logging.Logger
	rateLimits  map[uint]*RateLimitState
	rateLimitMu sync.RWMutex
	httpClient  *http.Client

	// Configuration
	emailConfig EmailSMTPConfig
}

// EmailSMTPConfig represents SMTP configuration
type EmailSMTPConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	From     string `json:"from"`
}

// NewService creates a new notification service
func NewService(db *gorm.DB, logger *logging.Logger, emailConfig EmailSMTPConfig) *Service {
	if changed, err := RemoveLegacyDeliveryErrors(db); err != nil {
		logger.WithFields(map[string]any{"component": "notification", "error": err.Error()}).
			Warn("Could not rewrite old delivery error texts")
	} else if changed > 0 {
		logger.WithFields(map[string]any{"component": "notification", "rows": changed}).
			Info("Rewrote old delivery error texts that quoted a request URL")
	}
	return &Service{
		db:          db,
		logger:      logger,
		rateLimits:  make(map[uint]*RateLimitState),
		emailConfig: emailConfig,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// CreateChannel creates a new notification channel
func (s *Service) CreateChannel(channel *NotificationChannel) error {
	restored, err := restoreConfig(channel.Config, nil) // nothing is stored, so a placeholder is dropped
	if err != nil {
		return fmt.Errorf("invalid channel configuration: %w", err)
	}
	channel.Config = restored
	if err := s.validateChannelConfig(channel, false); err != nil {
		return fmt.Errorf("invalid channel configuration: %w", err)
	}

	wantEnabled := channel.Enabled
	if err := createKeepingEnabled(s.db, channel, wantEnabled); err != nil {
		return fmt.Errorf("failed to create notification channel: %w", err)
	}
	channel.Enabled = wantEnabled

	s.logger.WithFields(map[string]any{
		"channel_id":   channel.ID,
		"channel_name": channel.Name,
		"channel_type": channel.Type,
		"component":    "notification",
	}).Info("Created notification channel")

	return nil
}

// createKeepingEnabled creates a row whose enabled column has a database default of true. gorm replaces
// a false with that default on create, so the false is written back in the same transaction: a failure
// of the second write never leaves the row enabled.
func createKeepingEnabled[T any](db *gorm.DB, row *T, enabled bool) error {
	given := *row
	err := provider.RepeatTransaction(db, func(tx *gorm.DB) error {
		*row = given // the create sets the row's id, which a repeat must not reuse
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		if enabled {
			return nil
		}
		return tx.Model(row).Update("enabled", false).Error
	})
	if err != nil {
		*row = given // a row that was not stored has no id
	}
	return err
}

// GetChannels retrieves all notification channels
func (s *Service) GetChannels() ([]NotificationChannel, error) {
	var channels []NotificationChannel
	if err := s.db.Find(&channels).Error; err != nil {
		return nil, fmt.Errorf("failed to get notification channels: %w", err)
	}
	return channels, nil
}

// GetChannel retrieves one notification channel, with its stored config: the caller masks it.
func (s *Service) GetChannel(channelID uint) (NotificationChannel, error) {
	var channel NotificationChannel
	if err := s.db.First(&channel, channelID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NotificationChannel{}, ErrChannelNotFound
		}
		return NotificationChannel{}, fmt.Errorf("failed to get notification channel: %w", err)
	}
	return channel, nil
}

// UpdateChannel updates an existing notification channel
func (s *Service) UpdateChannel(channelID uint, updates *NotificationChannel) error {
	// A client that read the config sends the placeholder for each credential it did not change:
	// take the stored value back before validation, or the placeholder would pass it and be stored.
	// A missing channel is reported below, after validation, as before.
	var stored NotificationChannel
	if err := s.db.First(&stored, channelID).Error; err != nil && err != gorm.ErrRecordNotFound {
		return fmt.Errorf("failed to get channel: %w", err)
	}
	restored, err := restoreConfig(updates.Config, stored.Config)
	if err != nil {
		return fmt.Errorf("invalid channel configuration: %w", err)
	}
	updates.Config = restored

	if err := s.validateChannelConfig(updates, sameConfig(updates, &stored)); err != nil {
		return fmt.Errorf("invalid channel configuration: %w", err)
	}

	// The update replaces these five fields. Select keeps a false and an empty string: a struct update
	// without it skips zero values, so a disabled channel would stay enabled.
	result := s.db.Model(&NotificationChannel{}).Where("id = ?", channelID).
		Select("name", "type", "enabled", "config", "description").Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("failed to update notification channel: %w", result.Error)
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("notification channel not found")
	}

	s.logger.WithFields(map[string]any{
		"channel_id": channelID,
		"component":  "notification",
	}).Info("Updated notification channel")

	return nil
}

// DeleteChannel deletes a notification channel
func (s *Service) DeleteChannel(channelID uint) error {
	// Check if channel is used by any rules
	var ruleCount int64
	if err := s.db.Model(&NotificationRule{}).Where("channel_id = ?", channelID).Count(&ruleCount).Error; err != nil {
		return fmt.Errorf("failed to check channel usage: %w", err)
	}

	if ruleCount > 0 {
		return fmt.Errorf("cannot delete channel: used by %d notification rule(s)", ruleCount)
	}

	result := s.db.Delete(&NotificationChannel{}, channelID)
	if result.Error != nil {
		return fmt.Errorf("failed to delete notification channel: %w", result.Error)
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("notification channel not found")
	}

	s.logger.WithFields(map[string]any{
		"channel_id": channelID,
		"component":  "notification",
	}).Info("Deleted notification channel")

	return nil
}

// CreateRule creates a new notification rule
func (s *Service) CreateRule(rule *NotificationRule) error {
	// Validate channel exists
	var channel NotificationChannel
	if err := s.db.First(&channel, rule.ChannelID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return fmt.Errorf("notification channel not found")
		}
		return fmt.Errorf("failed to validate channel: %w", err)
	}

	// Serialize JSON fields
	if categoriesJSON, err := json.Marshal(rule.Categories); err == nil {
		rule.CategoriesJSON = categoriesJSON
	}
	if daysJSON, err := json.Marshal(rule.ScheduleDays); err == nil {
		rule.ScheduleDaysJSON = daysJSON
	}

	wantEnabled := rule.Enabled
	if err := createKeepingEnabled(s.db, rule, wantEnabled); err != nil {
		return fmt.Errorf("failed to create notification rule: %w", err)
	}
	rule.Enabled = wantEnabled

	s.logger.WithFields(map[string]any{
		"rule_id":    rule.ID,
		"rule_name":  rule.Name,
		"channel_id": rule.ChannelID,
		"component":  "notification",
	}).Info("Created notification rule")

	return nil
}

// DeleteRule deletes a rule together with its delivery history, in one transaction. History rows point at
// the rule (rule_id), and the databases enforce that, so they go first; the channel stays.
func (s *Service) DeleteRule(ruleID uint) error {
	err := provider.RepeatTransaction(s.db, func(tx *gorm.DB) error {
		var rule NotificationRule
		if err := tx.First(&rule, ruleID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRuleNotFound
			}
			return fmt.Errorf("failed to get notification rule: %w", err)
		}
		if err := tx.Where("rule_id = ?", ruleID).Delete(&NotificationHistory{}).Error; err != nil {
			return fmt.Errorf("failed to delete notification history of the rule: %w", err)
		}
		if err := tx.Delete(&NotificationRule{}, ruleID).Error; err != nil {
			return fmt.Errorf("failed to delete notification rule: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// A delivery already in flight can write the entry again when it finishes. That leaves one small
	// struct for a rule that no longer exists: ids are not reused, so no other rule reads it.
	s.rateLimitMu.Lock()
	delete(s.rateLimits, ruleID)
	s.rateLimitMu.Unlock()

	s.logger.WithFields(map[string]any{
		"rule_id":   ruleID,
		"component": "notification",
	}).Info("Deleted notification rule")

	return nil
}

// GetRules retrieves all notification rules
func (s *Service) GetRules() ([]NotificationRule, error) {
	var rules []NotificationRule
	if err := s.db.Preload("Channel").Find(&rules).Error; err != nil {
		return nil, fmt.Errorf("failed to get notification rules: %w", err)
	}

	// Deserialize JSON fields
	for i := range rules {
		if len(rules[i].CategoriesJSON) > 0 {
			if err := json.Unmarshal(rules[i].CategoriesJSON, &rules[i].Categories); err != nil {
				s.logger.WithFields(map[string]any{
					"component": "notification",
					"rule_id":   rules[i].ID,
					"error":     err,
				}).Error("Failed to unmarshal rule categories")
			}
		}
		if len(rules[i].ScheduleDaysJSON) > 0 {
			if err := json.Unmarshal(rules[i].ScheduleDaysJSON, &rules[i].ScheduleDays); err != nil {
				s.logger.WithFields(map[string]any{
					"component": "notification",
					"rule_id":   rules[i].ID,
					"error":     err,
				}).Error("Failed to unmarshal rule schedule days")
			}
		}
	}

	return rules, nil
}

// SendNotification processes a notification event and sends to matching rules
func (s *Service) SendNotification(ctx context.Context, event *NotificationEvent) error {
	s.logger.WithFields(map[string]any{
		"event_type":  event.Type,
		"alert_level": event.AlertLevel,
		"device_id":   event.DeviceID,
		"device_name": event.DeviceName,
		"component":   "notification",
	}).Info("Processing notification event")

	// Get all enabled rules
	rules, err := s.getMatchingRules(event)
	if err != nil {
		return fmt.Errorf("failed to get matching rules: %w", err)
	}

	if len(rules) == 0 {
		s.logger.WithFields(map[string]any{
			"event_type": event.Type,
			"component":  "notification",
		}).Debug("No matching notification rules found")
		return nil
	}

	// Send notification for each matching rule
	for _, rule := range rules {
		if err := s.sendNotificationForRule(ctx, event, &rule); err != nil {
			s.logger.WithFields(map[string]any{
				"rule_id":   rule.ID,
				"rule_name": rule.Name,
				"error":     err.Error(),
				"component": "notification",
			}).Error("Failed to send notification")
			continue
		}
	}

	return nil
}

// TestChannel sends a test notification to verify channel configuration
func (s *Service) TestChannel(ctx context.Context, channelID uint) error {
	var channel NotificationChannel
	if err := s.db.First(&channel, channelID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return fmt.Errorf("notification channel not found")
		}
		return fmt.Errorf("failed to get channel: %w", err)
	}

	// Create test event
	testEvent := &NotificationEvent{
		Type:       "test",
		AlertLevel: AlertLevelInfo,
		Title:      "Test Notification",
		Message:    fmt.Sprintf("This is a test notification from channel '%s'", channel.Name),
		Timestamp:  time.Now(),
	}

	// Create temporary history record
	history := &NotificationHistory{
		ChannelID:   channel.ID,
		TriggerType: "test",
		Subject:     testEvent.Title,
		Message:     testEvent.Message,
		AlertLevel:  string(testEvent.AlertLevel),
		Status:      "pending",
		CreatedAt:   time.Now(),
	}

	return s.deliverNotification(ctx, &channel, history)
}

// webhookMethods are the methods a webhook channel can use, the three the form offers
// (WEBHOOK_METHODS in ui/src/utils/channelConfig.ts). An empty method is POST. The match is exact:
// a method is case-sensitive, so "post" would be sent as "post".
var webhookMethods = []string{"POST", "PUT", "PATCH"}

// checkHTTPURL refuses a URL that is not absolute http or https with a host. The text never carries the
// URL: a webhook URL is a credential, and the handler returns and logs this text.
func checkHTTPURL(raw, what string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%s must be an absolute http or https URL with a host", what)
	}
	return nil
}

// sameConfig reports whether an update leaves a stored webhook or Slack config as it is: the same type and
// the same decoded config, so key order and spacing do not count. Such an update is not judged again by the
// method and URL rules, so a channel stored before them can still be switched off or renamed.
func sameConfig(updates, stored *NotificationChannel) bool {
	var a, b any
	switch {
	case stored.ID == 0 || updates.Type != stored.Type:
		return false
	case updates.Type == "webhook":
		a, b = &WebhookConfig{}, &WebhookConfig{}
	case updates.Type == "slack":
		a, b = &SlackConfig{}, &SlackConfig{}
	default:
		return false
	}
	if json.Unmarshal(updates.Config, a) != nil || json.Unmarshal(stored.Config, b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

// validateChannelConfig validates channel configuration. unchanged skips the method and URL rules for an
// update that leaves the stored config as it is (sameConfig).
func (s *Service) validateChannelConfig(channel *NotificationChannel, unchanged bool) error {
	switch channel.Type {
	case "email":
		var config EmailConfig
		if err := json.Unmarshal(channel.Config, &config); err != nil {
			return fmt.Errorf("invalid email config: %w", err)
		}
		if len(config.Recipients) == 0 {
			return fmt.Errorf("email config must have at least one recipient")
		}

	case "webhook":
		var config WebhookConfig
		if err := json.Unmarshal(channel.Config, &config); err != nil {
			return fmt.Errorf("invalid webhook config: %w", err)
		}
		if config.URL == "" {
			return fmt.Errorf("webhook config must have a URL")
		}
		if !unchanged {
			if err := checkHTTPURL(config.URL, "webhook URL"); err != nil {
				return err
			}
			if config.Method != "" && !slices.Contains(webhookMethods, config.Method) {
				return fmt.Errorf("webhook method must be one of %s (empty means POST)", strings.Join(webhookMethods, ", "))
			}
		}

	case "slack":
		var config SlackConfig
		if err := json.Unmarshal(channel.Config, &config); err != nil {
			return fmt.Errorf("invalid slack config: %w", err)
		}
		if config.WebhookURL == "" {
			return fmt.Errorf("slack config must have a webhook URL")
		}
		if !unchanged {
			if err := checkHTTPURL(config.WebhookURL, "slack webhook URL"); err != nil {
				return err
			}
		}

	default:
		return fmt.Errorf("unsupported channel type: %s", channel.Type)
	}

	return nil
}

// getMatchingRules finds rules that match the notification event
func (s *Service) getMatchingRules(event *NotificationEvent) ([]NotificationRule, error) {
	var rules []NotificationRule

	query := s.db.Preload("Channel").Where("enabled = ?", true)

	// Filter by alert level
	if event.AlertLevel != "" {
		query = query.Where("alert_level IN (?, ?)", event.AlertLevel, "all")
	}

	if err := query.Find(&rules).Error; err != nil {
		return nil, err
	}

	// Additional filtering
	var matchingRules []NotificationRule
	for _, rule := range rules {
		if s.ruleMatches(&rule, event) {
			matchingRules = append(matchingRules, rule)
		}
	}

	return matchingRules, nil
}

// ruleMatches checks if a rule matches the event
func (s *Service) ruleMatches(rule *NotificationRule, event *NotificationEvent) bool {
	// Check rate limiting (enforce per-rule settings)
	if s.isRateLimitedFor(rule) {
		return false
	}

	// Check schedule
	if rule.ScheduleEnabled && !s.isInSchedule(rule) {
		return false
	}

	// Check categories
	if len(rule.CategoriesJSON) > 0 {
		var ruleCategories []string
		if err := json.Unmarshal(rule.CategoriesJSON, &ruleCategories); err == nil {
			if !s.categoriesMatch(ruleCategories, event.Categories) {
				return false
			}
		}
	}

	// Check device filter
	if len(rule.DeviceFilter) > 0 && event.DeviceID != nil {
		var filter DeviceFilter
		if err := json.Unmarshal(rule.DeviceFilter, &filter); err == nil {
			if !s.deviceMatches(&filter, *event.DeviceID) {
				return false
			}
		}
	}

	// Check minimum severity if set
	if rule.MinSeverity != "" && !s.meetsMinSeverity(rule.MinSeverity, string(event.AlertLevel)) {
		return false
	}

	return true
}

// isRateLimited checks if a rule is rate limited
// isRateLimited (legacy default) removed; use isRateLimitedFor(rule) which reads rule settings.

// isRateLimitedFor enforces per-rule min interval and max per hour if provided
func (s *Service) isRateLimitedFor(rule *NotificationRule) bool {
	s.rateLimitMu.RLock()
	state, exists := s.rateLimits[rule.ID]
	s.rateLimitMu.RUnlock()

	// If no state yet, not limited
	if !exists {
		return false
	}

	now := time.Now()

	// Enforce min interval (in minutes) if set
	if rule.MinIntervalMinutes > 0 && !state.LastSentAt.IsZero() {
		nextAllowed := state.LastSentAt.Add(time.Duration(rule.MinIntervalMinutes) * time.Minute)
		if now.Before(nextAllowed) {
			return true
		}
	}

	// Enforce max per hour if set; otherwise fall back to default behavior handled elsewhere
	if rule.MaxPerHour > 0 {
		// Reset hourly if needed
		s.rateLimitMu.Lock()
		if now.After(state.HourlyResetAt) {
			state.HourlyCount = 0
			state.HourlyResetAt = now.Add(time.Hour)
		}
		overLimit := state.HourlyCount >= rule.MaxPerHour
		s.rateLimitMu.Unlock()
		if overLimit {
			return true
		}
	}

	return false
}

// meetsMinSeverity compares event severity to rule minimum
func (s *Service) meetsMinSeverity(minSeverity, eventSeverity string) bool {
	rank := func(level string) int {
		switch strings.ToLower(level) {
		case "info":
			return 1
		case "warning":
			return 2
		case "critical":
			return 3
		default:
			return 0
		}
	}
	return rank(eventSeverity) >= rank(minSeverity)
}

// GetHistory retrieves notification history with optional filters and pagination
func (s *Service) GetHistory(channelID *uint, status string, limit, offset int) ([]NotificationHistory, int64, error) {
	var (
		records []NotificationHistory
		total   int64
	)

	q := s.db.Model(&NotificationHistory{})
	// Count total with filters
	if channelID != nil {
		q = q.Where("channel_id = ?", *channelID)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count history: %w", err)
	}

	// Fetch page of records, newest first, preload basic associations
	q2 := s.db.Preload("Channel").Preload("Rule").Order("created_at DESC")
	if channelID != nil {
		q2 = q2.Where("channel_id = ?", *channelID)
	}
	if status != "" {
		q2 = q2.Where("status = ?", status)
	}
	if limit > 0 {
		q2 = q2.Limit(limit)
	}
	if offset > 0 {
		q2 = q2.Offset(offset)
	}

	if err := q2.Find(&records).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to load history: %w", err)
	}

	// Deserialize arrays if present
	for i := range records {
		if len(records[i].AffectedDevicesJSON) > 0 {
			_ = json.Unmarshal(records[i].AffectedDevicesJSON, &records[i].AffectedDevices)
		}
	}

	return records, total, nil
}

// isInSchedule checks if current time is within rule schedule
func (s *Service) isInSchedule(rule *NotificationRule) bool {
	now := time.Now()

	// Check day of week
	if len(rule.ScheduleDaysJSON) > 0 {
		var scheduleDays []string
		if err := json.Unmarshal(rule.ScheduleDaysJSON, &scheduleDays); err == nil {
			dayName := strings.ToLower(now.Weekday().String())
			dayMatched := false
			for _, day := range scheduleDays {
				if strings.ToLower(day) == dayName {
					dayMatched = true
					break
				}
			}
			if !dayMatched {
				return false
			}
		}
	}

	// Check time window
	if rule.ScheduleStart != "" && rule.ScheduleEnd != "" {
		currentTime := now.Format("15:04")
		if currentTime < rule.ScheduleStart || currentTime > rule.ScheduleEnd {
			return false
		}
	}

	return true
}

// categoriesMatch checks if rule categories match event categories
func (s *Service) categoriesMatch(ruleCategories, eventCategories []string) bool {
	if len(ruleCategories) == 0 {
		return true // No filter means match all
	}

	for _, eventCat := range eventCategories {
		for _, ruleCat := range ruleCategories {
			if eventCat == ruleCat {
				return true
			}
		}
	}

	return false
}

// deviceMatches checks if device matches filter
func (s *Service) deviceMatches(filter *DeviceFilter, deviceID uint) bool {
	// Simple implementation - check if device ID is in allowed list
	if len(filter.DeviceIDs) > 0 {
		found := false
		for _, id := range filter.DeviceIDs {
			if id == deviceID {
				found = true
				break
			}
		}
		return found != filter.Exclude
	}

	return !filter.Exclude // If no specific filter, match unless excluding
}

// sendNotificationForRule sends notification for a specific rule
func (s *Service) sendNotificationForRule(ctx context.Context, event *NotificationEvent, rule *NotificationRule) error {
	// Create history record
	history := &NotificationHistory{
		RuleID:      rule.ID,
		ChannelID:   rule.ChannelID,
		TriggerType: event.Type,
		DeviceID:    event.DeviceID,
		Subject:     event.Title,
		Message:     event.Message,
		AlertLevel:  string(event.AlertLevel),
		Status:      "pending",
		CreatedAt:   time.Now(),
	}

	if affectedJSON, err := json.Marshal(event.AffectedDevices); err == nil {
		history.AffectedDevicesJSON = affectedJSON
	}

	// Save to database
	if err := s.db.Create(history).Error; err != nil {
		return fmt.Errorf("failed to create notification history: %w", err)
	}

	// Deliver notification
	if err := s.deliverNotification(ctx, &rule.Channel, history); err != nil {
		// Update status to failed
		s.db.Model(history).Updates(map[string]interface{}{
			"status": "failed",
			"error":  err.Error(),
		})
		return err
	}

	// Update rate limiting
	s.updateRateLimit(rule.ID)

	// Update status to sent
	now := time.Now()
	s.db.Model(history).Updates(map[string]interface{}{
		"status":  "sent",
		"sent_at": &now,
	})

	return nil
}

// deliverNotification handles the actual delivery
func (s *Service) deliverNotification(ctx context.Context, channel *NotificationChannel, history *NotificationHistory) error {
	// A lost or still encrypted address, recipient or secret reaches nobody: nothing is sent.
	if err := seal.CheckJSON("channel settings", channel.Config); err != nil {
		return err
	}
	switch channel.Type {
	case "email":
		return s.sendEmail(ctx, channel, history)
	case "webhook":
		return s.sendWebhook(ctx, channel, history)
	case "slack":
		return s.sendSlack(ctx, channel, history)
	default:
		return fmt.Errorf("unsupported channel type: %s", channel.Type)
	}
}

// sendEmail sends email notification
func (s *Service) sendEmail(ctx context.Context, channel *NotificationChannel, history *NotificationHistory) error {
	var config EmailConfig
	if err := json.Unmarshal(channel.Config, &config); err != nil {
		return fmt.Errorf("invalid email config: %w", err)
	}

	// Use default SMTP config if not provided in channel
	smtpConfig := s.emailConfig
	if smtpConfig.Host == "" {
		return fmt.Errorf("SMTP configuration not available")
	}

	// Prepare message
	subject := config.Subject
	if subject == "" {
		subject = history.Subject
	}

	body := history.Message
	if config.Template != "" {
		// Apply template (simplified)
		body = strings.ReplaceAll(config.Template, "{{.Message}}", history.Message)
		body = strings.ReplaceAll(body, "{{.Subject}}", subject)
		body = strings.ReplaceAll(body, "{{.AlertLevel}}", history.AlertLevel)
	}

	// An IPv6 literal may be written in brackets. The login and the address both take it bare.
	host := strings.Trim(smtpConfig.Host, "[]")

	// Send to each recipient
	for _, recipient := range config.Recipients {
		msg := fmt.Sprintf("To: %s\r\nSubject: %s\r\n\r\n%s", recipient, subject, body)

		// Log in only with a user name: a server without AUTH takes mail from nobody who tries to.
		var auth smtp.Auth
		if smtpConfig.Username != "" {
			auth = smtp.PlainAuth("", smtpConfig.Username, smtpConfig.Password, host)
		}

		// Send email
		addr := net.JoinHostPort(host, strconv.Itoa(smtpConfig.Port))
		if err := smtp.SendMail(addr, auth, smtpConfig.From, []string{recipient}, []byte(msg)); err != nil {
			return fmt.Errorf("failed to send email to %s: %w", recipient, err)
		}
	}

	s.logger.WithFields(map[string]any{
		"channel_id": channel.ID,
		"recipients": len(config.Recipients),
		"component":  "notification",
	}).Info("Sent email notification")

	return nil
}

// sendWebhook sends webhook notification
func (s *Service) sendWebhook(ctx context.Context, channel *NotificationChannel, history *NotificationHistory) error {
	var config WebhookConfig
	if err := json.Unmarshal(channel.Config, &config); err != nil {
		return fmt.Errorf("invalid webhook config: %w", err)
	}

	// Prepare payload
	payload := map[string]interface{}{
		"type":        history.TriggerType,
		"alert_level": history.AlertLevel,
		"subject":     history.Subject,
		"message":     history.Message,
		"timestamp":   history.CreatedAt.Unix(),
	}

	if history.DeviceID != nil {
		payload["device_id"] = *history.DeviceID
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}

	// Create request
	method := config.Method
	if method == "" {
		method = "POST"
	}

	req, err := http.NewRequestWithContext(ctx, method, config.URL, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return requestError("webhook request not built", err)
	}

	// Set headers
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "shelly-manager/1.0")

	for key, value := range config.Headers {
		req.Header.Set(key, value)
	}

	// Add signature if secret is provided
	if config.Secret != "" {
		signature := s.generateSignature(payloadBytes, config.Secret)
		req.Header.Set("X-Signature", signature)
	}

	// Send request
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return requestError("webhook request failed", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log error if possible but continue
			_ = err
		}
	}()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}

	s.logger.WithFields(map[string]any{
		"channel_id": channel.ID,
		"status":     resp.StatusCode,
		"component":  "notification",
	}).Info("Sent webhook notification")

	return nil
}

// sendSlack sends Slack notification
func (s *Service) sendSlack(ctx context.Context, channel *NotificationChannel, history *NotificationHistory) error {
	var config SlackConfig
	if err := json.Unmarshal(channel.Config, &config); err != nil {
		return fmt.Errorf("invalid slack config: %w", err)
	}

	// Prepare Slack payload
	payload := map[string]interface{}{
		"text": history.Subject,
		"attachments": []map[string]interface{}{
			{
				"color":     s.getSlackColor(history.AlertLevel),
				"title":     history.Subject,
				"text":      history.Message,
				"timestamp": history.CreatedAt.Unix(),
				"footer":    "Shelly Manager",
			},
		},
	}

	if config.Channel != "" {
		payload["channel"] = config.Channel
	}
	if config.Username != "" {
		payload["username"] = config.Username
	}
	if config.IconEmoji != "" {
		payload["icon_emoji"] = config.IconEmoji
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal slack payload: %w", err)
	}

	// Send to Slack
	req, err := http.NewRequestWithContext(ctx, "POST", config.WebhookURL, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return requestError("slack request not built", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return requestError("slack request failed", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log error if possible but continue
			_ = err
		}
	}()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("slack webhook returned status %d", resp.StatusCode)
	}

	s.logger.WithFields(map[string]any{
		"channel_id": channel.ID,
		"component":  "notification",
	}).Info("Sent Slack notification")

	return nil
}

// generateSignature generates HMAC signature for webhook
func (s *Service) generateSignature(payload []byte, secret string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(payload)
	return "sha256=" + hex.EncodeToString(h.Sum(nil))
}

// getSlackColor returns appropriate color for alert level
func (s *Service) getSlackColor(alertLevel string) string {
	switch alertLevel {
	case "critical":
		return "danger"
	case "warning":
		return "warning"
	case "info":
		return "good"
	default:
		return "#808080"
	}
}

// updateRateLimit updates rate limiting state
func (s *Service) updateRateLimit(ruleID uint) {
	s.rateLimitMu.Lock()
	defer s.rateLimitMu.Unlock()

	now := time.Now()

	state, exists := s.rateLimits[ruleID]
	if !exists {
		state = &RateLimitState{
			RuleID:        ruleID,
			HourlyResetAt: now.Add(time.Hour),
		}
		s.rateLimits[ruleID] = state
	}

	state.LastSentAt = now
	state.HourlyCount++

	// Reset hourly count if needed
	if now.After(state.HourlyResetAt) {
		state.HourlyCount = 1
		state.HourlyResetAt = now.Add(time.Hour)
	}
}
