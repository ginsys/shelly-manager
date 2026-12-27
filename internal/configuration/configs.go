package configuration

import "time"

// RelayConfig represents relay switch configuration
type RelayConfig struct {
	DefaultState  *string             `json:"default_state,omitempty"`
	ButtonType    *string             `json:"btn_type,omitempty"`
	AutoOn        *int                `json:"auto_on,omitempty"`
	AutoOff       *int                `json:"auto_off,omitempty"`
	HasTimer      *bool               `json:"has_timer,omitempty"`
	MaxPowerLimit *int                `json:"max_power_limit,omitempty"`
	Relays        []SingleRelayConfig `json:"relays,omitempty"`
}

// SingleRelayConfig represents configuration for a single relay
type SingleRelayConfig struct {
	ID           int     `json:"id"`
	Name         *string `json:"name,omitempty"`
	DefaultState *string `json:"default_state,omitempty"`
	AutoOn       *int    `json:"auto_on,omitempty"`
	AutoOff      *int    `json:"auto_off,omitempty"`
	Schedule     *bool   `json:"schedule,omitempty"`

	// ApplianceType is the free-text appliance label of a Gen1 channel (appliance_type).
	ApplianceType *string `json:"appliance_type,omitempty"`
	// ScheduleRules are the Gen1 schedule rules of the channel, each like "0000-0123456-on". It is a
	// pointer so that nil (leave the rules alone) and an empty list (clear them) stay different
	// through a save and a reload.
	ScheduleRules *[]string `json:"schedule_rules,omitempty"`
	// MaxPower is the per-channel overpower threshold in watts: max_power on Gen1, power_limit on Gen2.
	MaxPower *int `json:"max_power,omitempty"`

	// Gen2 switch protection settings (Switch.SetConfig). Volts and watts are whole numbers, amperes
	// may have a fraction. PowerRestoreDelay is seconds, 0 for off, like AutoOn.
	VoltageLimit             *int     `json:"voltage_limit,omitempty"`
	UndervoltageLimit        *int     `json:"undervoltage_limit,omitempty"`
	CurrentLimit             *float64 `json:"current_limit,omitempty"`
	InLocked                 *bool    `json:"in_locked,omitempty"`
	AutorecoverVoltageErrors *bool    `json:"autorecover_voltage_errors,omitempty"`
	PowerRestoreDelay        *int     `json:"power_restore_delay,omitempty"`

	// Reverse flips the measured direction of power and energy on a Gen2 switch that measures returned
	// energy, and needs a restart. InputID is the input (0 or 1) that a Gen2 switch of a model with a
	// selectable input runs on. A device that does not report the key refuses it.
	Reverse *bool `json:"reverse,omitempty"`
	InputID *int  `json:"input_id,omitempty"`
}

// LightConfig is the channel list of a Gen1 model whose channels are lights (the Shelly Dimmer),
// written with POST /settings/light/<n> and read from GET /settings/light/<n>. Its fields carry the
// names the reference page gives, so a later light model adds to it and renames nothing. The
// Dimmer's device-level settings are DimmingConfig, a separate group.
type LightConfig struct {
	Lights []SingleLightConfig `json:"lights,omitempty"`
}

// SingleLightConfig is one light channel. A list element's id names its channel.
type SingleLightConfig struct {
	ID int `json:"id"`

	// The RGBW2's own keys; the Dimmer's page has none of them.
	Name          *string `json:"name,omitempty"`
	Effect        *int    `json:"effect,omitempty"`
	Transition    *int    `json:"transition,omitempty"`
	ButtonReverse *bool   `json:"btn_reverse,omitempty"`

	// DefaultState is on, off, last or switch.
	DefaultState *string `json:"default_state,omitempty"`
	AutoOn       *int    `json:"auto_on,omitempty"`
	AutoOff      *int    `json:"auto_off,omitempty"`
	Schedule     *bool   `json:"schedule,omitempty"`
	// ScheduleRules is a pointer so that nil (leave the rules alone) and an empty list (clear them)
	// stay different through a save and a reload.
	ScheduleRules *[]string `json:"schedule_rules,omitempty"`
	// ButtonType is one_button, dual_button, toggle, edge, detached or action.
	ButtonType *string `json:"btn_type,omitempty"`
	// ButtonDebounce is the input debounce in milliseconds, 60 to 200.
	ButtonDebounce *int  `json:"btn_debounce,omitempty"`
	SwapInputs     *bool `json:"swap_inputs,omitempty"`

	// The Gen2 light's own keys. TransitionDuration is seconds, where the RGBW2's Transition is ms.
	TransitionDuration    *float64 `json:"transition_duration,omitempty"`
	MinBrightnessOnToggle *int     `json:"min_brightness_on_toggle,omitempty"`
	ButtonFadeRate        *int     `json:"button_fade_rate,omitempty"`
	NightMode             *bool    `json:"night_mode,omitempty"`
	NightModeBrightness   *int     `json:"night_mode_brightness,omitempty"`
	NightModeStart        *string  `json:"night_mode_start,omitempty"`
	NightModeEnd          *string  `json:"night_mode_end,omitempty"`
	WarmupEnabled         *bool    `json:"warmup_enabled,omitempty"`
	WarmupBrightness      *int     `json:"warmup_brightness,omitempty"`
	WarmupTime            *int     `json:"warmup_time,omitempty"`

	// MaxPower (watts, key power_limit) and the limits keep the relay's names. InMode is a Gen2 input word.
	MaxPower          *int     `json:"max_power,omitempty"`
	VoltageLimit      *int     `json:"voltage_limit,omitempty"`
	UndervoltageLimit *int     `json:"undervoltage_limit,omitempty"`
	CurrentLimit      *float64 `json:"current_limit,omitempty"`
	InMode            *string  `json:"in_mode,omitempty"`
}

// PowerMeteringConfig represents power metering configuration
type PowerMeteringConfig struct {
	MaxPower          *int       `json:"max_power,omitempty"`
	MaxVoltage        *int       `json:"max_voltage,omitempty"`
	MaxCurrent        *float64   `json:"max_current,omitempty"`
	ProtectionAction  *string    `json:"protection_action,omitempty"`
	PowerCorrection   *float64   `json:"power_correction,omitempty"`
	VoltageCorrection *float64   `json:"voltage_correction,omitempty"`
	CurrentCorrection *float64   `json:"current_correction,omitempty"`
	EnergyReset       *time.Time `json:"energy_reset,omitempty"`
	ReportingPeriod   *int       `json:"reporting_period,omitempty"`
	CostPerKWh        *float64   `json:"cost_per_kwh,omitempty"`
	Currency          *string    `json:"currency,omitempty"`
}

// DimmingConfig represents dimmer configuration. A Gen1 Dimmer's settings page names min_brightness
// (0 to 50), fade_rate (1 to 5), transition (0 to 5000 ms), zcross_debounce (50 to 150 microseconds)
// and leading_edge (pulse_mode); night mode and warm-up have their own endpoints.
type DimmingConfig struct {
	MinBrightness       *int    `json:"min_brightness,omitempty"`
	MaxBrightness       *int    `json:"max_brightness,omitempty"`
	DefaultBrightness   *int    `json:"default_brightness,omitempty"`
	DefaultState        *bool   `json:"default_state,omitempty"`
	FadeRate            *int    `json:"fade_rate,omitempty"`
	TransitionTime      *int    `json:"transition,omitempty"`
	ZcrossDebounce      *int    `json:"zcross_debounce,omitempty"`
	LeadingEdge         *bool   `json:"leading_edge,omitempty"`
	WarmupEnabled       *bool   `json:"warmup_enabled,omitempty"`
	WarmupBrightness    *int    `json:"warmup_brightness,omitempty"`
	WarmupTime          *int    `json:"warmup_time,omitempty"`
	MinDimLevel         *int    `json:"min_dim_level,omitempty"`
	NightModeEnabled    *bool   `json:"night_mode,omitempty"`
	NightModeBrightness *int    `json:"night_mode_brightness,omitempty"`
	NightModeStart      *string `json:"night_mode_start,omitempty"`
	NightModeEnd        *string `json:"night_mode_end,omitempty"`
}

// RollerConfig represents roller shutter/blind configuration
type RollerConfig struct {
	MotorDirection     *string `json:"motor_direction,omitempty"`
	MotorSpeed         *int    `json:"motor_speed,omitempty"`
	CalibrationState   *string `json:"calibration_state,omitempty"`
	MaxOpenTime        *int    `json:"max_open_time,omitempty"`
	MaxCloseTime       *int    `json:"max_close_time,omitempty"`
	DefaultPosition    *int    `json:"default_position,omitempty"`
	CurrentPosition    *int    `json:"current_position,omitempty"`
	PositioningEnabled *bool   `json:"positioning_enabled,omitempty"`
	ObstacleDetection  *bool   `json:"obstacle_detection,omitempty"`
	ObstaclePower      *int    `json:"obstacle_power,omitempty"`
	SafetySwitch       *bool   `json:"safety_switch,omitempty"`
	SwapInputs         *bool   `json:"swap_inputs,omitempty"`
	InputMode          *string `json:"input_mode,omitempty"`
	ButtonHoldTime     *int    `json:"button_hold_time,omitempty"`
	TiltEnabled        *bool   `json:"tilt_enabled,omitempty"`
	TiltPosition       *int    `json:"tilt_position,omitempty"`
	MaxTiltTime        *int    `json:"max_tilt_time,omitempty"`

	// Gen1 roller settings beyond the travel times (Shelly 2.5, POST /settings/roller/0). The names
	// are the device's own, except ButtonType and ButtonReverse, which the device calls btn_type and
	// btn_reverse. ScheduleRules is a pointer so that nil leaves the rules alone and an empty list
	// clears them. EndsDelay is in milliseconds.
	DefaultState           *string   `json:"default_state,omitempty"`
	ButtonType             *string   `json:"button_type,omitempty"`
	ButtonReverse          *bool     `json:"button_reverse,omitempty"`
	Schedule               *bool     `json:"schedule,omitempty"`
	ScheduleRules          *[]string `json:"schedule_rules,omitempty"`
	ObstacleMode           *string   `json:"obstacle_mode,omitempty"`
	ObstacleAction         *string   `json:"obstacle_action,omitempty"`
	ObstacleDelay          *int      `json:"obstacle_delay,omitempty"`
	SafetyMode             *string   `json:"safety_mode,omitempty"`
	SafetyAction           *string   `json:"safety_action,omitempty"`
	SafetyAllowedOnTrigger *string   `json:"safety_allowed_on_trigger,omitempty"`
	OffPower               *int      `json:"off_power,omitempty"`
	EndsDelay              *int      `json:"ends_delay,omitempty"`
}

// InputConfig represents input/button configuration
type InputConfig struct {
	Type             *string             `json:"type,omitempty"`
	Mode             *string             `json:"mode,omitempty"`
	Inverted         *bool               `json:"inverted,omitempty"`
	DebounceTime     *int                `json:"debounce_time,omitempty"`
	LongPushTime     *int                `json:"long_push_time,omitempty"`
	MultiPushTime    *int                `json:"multi_push_time,omitempty"`
	SinglePushAction *string             `json:"single_push_action,omitempty"`
	DoublePushAction *string             `json:"double_push_action,omitempty"`
	TriplePushAction *string             `json:"triple_push_action,omitempty"`
	LongPushAction   *string             `json:"long_push_action,omitempty"`
	Inputs           []SingleInputConfig `json:"inputs,omitempty"`
}

// SingleInputConfig represents a single input configuration
type SingleInputConfig struct {
	ID               int     `json:"id"`
	Name             *string `json:"name,omitempty"`
	Type             *string `json:"type,omitempty"`
	Mode             *string `json:"mode,omitempty"`
	Inverted         *bool   `json:"inverted,omitempty"`
	SinglePushAction *string `json:"single_push_action,omitempty"`
	LongPushAction   *string `json:"long_push_action,omitempty"`

	// Gen2 Input.SetConfig settings: the global enable flag, and the factory reset that a device
	// takes only in the first 60 seconds after boot.
	Enable       *bool `json:"enable,omitempty"`
	FactoryReset *bool `json:"factory_reset,omitempty"`
}

// LEDConfig represents LED indicator configuration
type LEDConfig struct {
	Enabled             *bool   `json:"enabled,omitempty"`
	Mode                *string `json:"mode,omitempty"`
	Brightness          *int    `json:"brightness,omitempty"`
	NightModeEnabled    *bool   `json:"night_mode,omitempty"`
	NightModeBrightness *int    `json:"night_mode_brightness,omitempty"`
	NightModeStart      *string `json:"night_mode_start,omitempty"`
	NightModeEnd        *string `json:"night_mode_end,omitempty"`
	PowerIndication     *bool   `json:"power_indication,omitempty"`
	NetworkIndication   *bool   `json:"network_indication,omitempty"`
}

// ColorConfig represents RGB/W color control configuration
type ColorConfig struct {
	// Color mode
	Mode         string `json:"mode"` // "color", "white", "color_white"
	DefaultColor *Color `json:"default_color,omitempty"`
	DefaultWhite *int   `json:"default_white,omitempty"` // color temperature

	// Effects
	EffectsEnabled bool     `json:"effects_enabled"`
	ActiveEffect   *int     `json:"active_effect,omitempty"`
	EffectSpeed    int      `json:"effect_speed"` // 0-100
	CustomEffects  []Effect `json:"custom_effects,omitempty"`

	// Calibration
	RedCalibration   float64 `json:"red_calibration"`
	GreenCalibration float64 `json:"green_calibration"`
	BlueCalibration  float64 `json:"blue_calibration"`
	WhiteCalibration float64 `json:"white_calibration"`
}

// Color represents an RGB color
type Color struct {
	Red   int `json:"r"` // 0-255
	Green int `json:"g"` // 0-255
	Blue  int `json:"b"` // 0-255
}

// Effect represents a lighting effect
type Effect struct {
	ID         int     `json:"id"`
	Name       string  `json:"name"`
	Type       string  `json:"type"` // "static", "fade", "pulse", "rainbow"
	Colors     []Color `json:"colors,omitempty"`
	Speed      int     `json:"speed"`
	Brightness int     `json:"brightness"`
}

// TempProtectionConfig represents temperature protection configuration
type TempProtectionConfig struct {
	// Temperature thresholds
	MaxTemp     float64 `json:"max_temp"`     // Celsius
	MinTemp     float64 `json:"min_temp"`     // Celsius
	WarningTemp float64 `json:"warning_temp"` // Celsius

	// Actions
	OverheatAction string `json:"overheat_action"` // "off", "alert", "reduce_power"
	FreezeAction   string `json:"freeze_action"`   // "off", "alert", "heat"

	// Hysteresis
	Hysteresis    float64 `json:"hysteresis"`     // degrees
	CheckInterval int     `json:"check_interval"` // seconds
}

// ScheduleConfig represents scheduling configuration
type ScheduleConfig struct {
	Enabled   bool       `json:"enabled"`
	Schedules []Schedule `json:"schedules"`

	// Sunrise/sunset support
	UseSunriseSunset bool    `json:"use_sunrise_sunset"`
	Latitude         float64 `json:"latitude,omitempty"`
	Longitude        float64 `json:"longitude,omitempty"`

	// Timezone
	Timezone string `json:"timezone"`
}

// Schedule represents a single schedule entry
type Schedule struct {
	ID      int      `json:"id"`
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Time    string   `json:"time"`   // "HH:MM" or "sunrise+30" or "sunset-15"
	Days    []string `json:"days"`   // ["mon", "tue", "wed", ...]
	Action  string   `json:"action"` // "on", "off", "toggle", "dim:50"
	Target  string   `json:"target"` // component ID or "all"
}

// CoIoTConfig is the CoIoT section of the typed configuration. It has the names of
// CoIoTConfiguration, and still reads the four names a configuration saved before them holds.
type CoIoTConfig struct {
	CoIoTConfiguration
	Enabled *bool   `json:"enabled,omitempty"`
	Server  *string `json:"server,omitempty"`
	Port    *int    `json:"port,omitempty"`
	Period  *int    `json:"period,omitempty"`
}

// EnergyMeterConfig represents energy consumption tracking
type EnergyMeterConfig struct {
	// Measurement settings
	ReportingInterval int `json:"reporting_interval"` // seconds
	RetentionDays     int `json:"retention_days"`     // days to keep history

	// Tariffs
	Tariffs []EnergyTariff `json:"tariffs,omitempty"`

	// Alerts
	DailyLimitKWh   *float64 `json:"daily_limit_kwh,omitempty"`
	MonthlyLimitKWh *float64 `json:"monthly_limit_kwh,omitempty"`
	AlertEmail      string   `json:"alert_email,omitempty"`
}

// EnergyTariff represents time-based energy pricing
type EnergyTariff struct {
	Name        string   `json:"name"`
	StartTime   string   `json:"start_time"` // "HH:MM"
	EndTime     string   `json:"end_time"`   // "HH:MM"
	Days        []string `json:"days"`       // ["mon", "tue", ...]
	PricePerKWh float64  `json:"price_per_kwh"`
}

// MotionConfig represents motion sensor configuration
type MotionConfig struct {
	Enabled          bool `json:"enabled"`
	Sensitivity      int  `json:"sensitivity"`       // 1-100
	BlindTime        int  `json:"blind_time"`        // seconds after trigger
	DetectionTimeout int  `json:"detection_timeout"` // seconds to clear

	// Actions
	OnMotionAction string `json:"on_motion_action"`
	OnClearAction  string `json:"on_clear_action"`

	// LED indication
	LEDIndication bool `json:"led_indication"`
}

// SensorConfig represents environmental sensor configuration
type SensorConfig struct {
	// Temperature sensor
	TempUnit      string  `json:"temp_unit"` // "C" or "F"
	TempOffset    float64 `json:"temp_offset"`
	TempReporting int     `json:"temp_reporting"` // seconds

	// Humidity sensor
	HumidityOffset    float64 `json:"humidity_offset"`
	HumidityReporting int     `json:"humidity_reporting"` // seconds

	// Lux sensor
	LuxOffset    float64 `json:"lux_offset"`
	LuxReporting int     `json:"lux_reporting"` // seconds

	// Thresholds for alerts
	TempMin     *float64 `json:"temp_min,omitempty"`
	TempMax     *float64 `json:"temp_max,omitempty"`
	HumidityMin *float64 `json:"humidity_min,omitempty"`
	HumidityMax *float64 `json:"humidity_max,omitempty"`
	LuxMin      *float64 `json:"lux_min,omitempty"`
	LuxMax      *float64 `json:"lux_max,omitempty"`
}
