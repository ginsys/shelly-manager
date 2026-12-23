CREATE TABLE public.config_histories (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    config_id bigint NOT NULL,
    action text,
    old_config text,
    new_config text,
    changes text,
    changed_by text,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.config_histories_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.config_histories_id_seq OWNED BY public.config_histories.id;
CREATE TABLE public.config_templates (
    id bigint NOT NULL,
    name character varying(191) NOT NULL,
    description text,
    scope character varying(191) NOT NULL,
    device_type character varying(191),
    generation bigint,
    config text NOT NULL,
    variables text,
    is_default boolean,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.config_templates_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.config_templates_id_seq OWNED BY public.config_templates.id;
CREATE TABLE public.desired_config_history (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    action character varying(32) NOT NULL,
    old_desired text,
    new_desired text,
    previous_template_ids text,
    restored_from bigint,
    changed_by character varying(64) NOT NULL,
    created_at timestamp with time zone NOT NULL
);
CREATE SEQUENCE public.desired_config_history_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.desired_config_history_id_seq OWNED BY public.desired_config_history.id;
CREATE TABLE public.device_configs (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    template_id bigint,
    config text,
    last_synced timestamp with time zone,
    sync_status text,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.device_configs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.device_configs_id_seq OWNED BY public.device_configs.id;
CREATE TABLE public.device_tags (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    tag character varying(191) NOT NULL,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.device_tags_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.device_tags_id_seq OWNED BY public.device_tags.id;
CREATE TABLE public.devices (
    id bigint NOT NULL,
    ip character varying(191),
    mac character varying(191) NOT NULL,
    type text,
    name text,
    firmware text,
    status character varying(191),
    last_seen timestamp with time zone,
    settings text,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    template_ids text,
    overrides text,
    desired_config text,
    config_applied boolean DEFAULT false,
    pending_reboot boolean DEFAULT false
);
CREATE SEQUENCE public.devices_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.devices_id_seq OWNED BY public.devices.id;
CREATE TABLE public.discovered_devices (
    id bigint NOT NULL,
    mac character varying(191) NOT NULL,
    ss_id text,
    model text,
    generation bigint,
    ip text,
    signal bigint,
    agent_id character varying(191) NOT NULL,
    task_id text,
    discovered timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.discovered_devices_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.discovered_devices_id_seq OWNED BY public.discovered_devices.id;
CREATE TABLE public.drift_detection_runs (
    id bigint NOT NULL,
    schedule_id bigint NOT NULL,
    status text,
    started_at timestamp with time zone,
    completed_at timestamp with time zone,
    duration bigint,
    results text,
    error text,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.drift_detection_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.drift_detection_runs_id_seq OWNED BY public.drift_detection_runs.id;
CREATE TABLE public.drift_detection_schedules (
    id bigint NOT NULL,
    name text NOT NULL,
    description text,
    enabled boolean DEFAULT true,
    cron_spec text NOT NULL,
    device_filter text,
    last_run timestamp with time zone,
    next_run timestamp with time zone,
    run_count bigint DEFAULT 0,
    revision bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.drift_detection_schedules_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.drift_detection_schedules_id_seq OWNED BY public.drift_detection_schedules.id;
CREATE TABLE public.drift_reports (
    id bigint NOT NULL,
    report_type text,
    device_id bigint,
    schedule_id bigint,
    total_devices bigint,
    devices_in_sync bigint,
    devices_drifted bigint,
    devices_errored bigint,
    critical_issues bigint,
    warning_issues bigint,
    info_issues bigint,
    categories_affected text,
    most_common_drifts text,
    security_concerns bigint,
    network_changes bigint,
    devices text,
    recommendations text,
    generated_at timestamp with time zone,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.drift_reports_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.drift_reports_id_seq OWNED BY public.drift_reports.id;
CREATE TABLE public.drift_schedule_devices (
    schedule_id bigint NOT NULL,
    device_id bigint NOT NULL
);
CREATE TABLE public.drift_trends (
    id bigint NOT NULL,
    device_id bigint,
    path character varying(191),
    category text,
    severity text,
    first_seen timestamp with time zone,
    last_seen timestamp with time zone,
    occurrences bigint,
    resolved boolean,
    resolved_at timestamp with time zone,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.drift_trends_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.drift_trends_id_seq OWNED BY public.drift_trends.id;
CREATE TABLE public.export_histories (
    id bigint NOT NULL,
    export_id character varying(191),
    plugin_name character varying(191),
    format text,
    name text,
    description text,
    requested_by text,
    success boolean,
    record_count bigint,
    file_size bigint,
    file_path text,
    duration_ms bigint,
    error_message text,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.export_histories_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.export_histories_id_seq OWNED BY public.export_histories.id;
CREATE TABLE public.import_histories (
    id bigint NOT NULL,
    import_id character varying(191),
    plugin_name character varying(191),
    format text,
    requested_by text,
    success boolean,
    records_imported bigint,
    records_skipped bigint,
    duration_ms bigint,
    error_message text,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.import_histories_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.import_histories_id_seq OWNED BY public.import_histories.id;
CREATE TABLE public.notification_channels (
    id bigint NOT NULL,
    name character varying(191) NOT NULL,
    type text NOT NULL,
    enabled boolean DEFAULT true,
    config text,
    description text,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.notification_channels_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.notification_channels_id_seq OWNED BY public.notification_channels.id;
CREATE TABLE public.notification_histories (
    id bigint NOT NULL,
    rule_id bigint NOT NULL,
    channel_id bigint NOT NULL,
    trigger_type text,
    device_id bigint,
    schedule_id bigint,
    report_id bigint,
    subject text,
    message text,
    alert_level text,
    affected_devices text,
    status text,
    sent_at timestamp with time zone,
    error text,
    retry_count bigint DEFAULT 0,
    next_retry_at timestamp with time zone,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.notification_histories_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.notification_histories_id_seq OWNED BY public.notification_histories.id;
CREATE TABLE public.notification_rules (
    id bigint NOT NULL,
    name character varying(191) NOT NULL,
    description text,
    enabled boolean DEFAULT true,
    channel_id bigint NOT NULL,
    alert_level text,
    min_severity text,
    categories text,
    device_filter text,
    min_interval_minutes bigint,
    max_per_hour bigint,
    schedule_enabled boolean,
    schedule_start text,
    schedule_end text,
    schedule_days text,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.notification_rules_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.notification_rules_id_seq OWNED BY public.notification_rules.id;
CREATE TABLE public.notification_templates (
    id bigint NOT NULL,
    name character varying(191) NOT NULL,
    type text,
    subject text,
    body text,
    variables text,
    description text,
    is_default boolean,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.notification_templates_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.notification_templates_id_seq OWNED BY public.notification_templates.id;
CREATE TABLE public.provisioner_agents (
    id bigint NOT NULL,
    agent_id character varying(191) NOT NULL,
    token_hash character varying(64) NOT NULL,
    hostname text,
    ip text,
    version text,
    capabilities text,
    status character varying(191),
    metadata text,
    last_seen timestamp with time zone,
    registered_at timestamp with time zone,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    public_key character varying(64),
    fingerprint character varying(32),
    enrolment_state character varying(16),
    challenge character varying(64),
    challenge_expires_at timestamp with time zone,
    approved_at timestamp with time zone
);
CREATE SEQUENCE public.provisioner_agents_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.provisioner_agents_id_seq OWNED BY public.provisioner_agents.id;
CREATE TABLE public.provisioning_tasks (
    id bigint NOT NULL,
    task_id character varying(191) NOT NULL,
    type character varying(191) NOT NULL,
    device_mac text,
    target_ss_id text,
    config text,
    status character varying(191) NOT NULL,
    agent_id character varying(191) NOT NULL,
    priority bigint,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.provisioning_tasks_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.provisioning_tasks_id_seq OWNED BY public.provisioning_tasks.id;
CREATE TABLE public.resolution_histories (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text,
    request_id bigint,
    policy_id bigint,
    type text,
    category text,
    severity text,
    path text,
    old_value text,
    new_value text,
    change_type text,
    method text,
    success boolean,
    error text,
    duration bigint,
    triggered_by text,
    justification text,
    executed_at timestamp with time zone,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.resolution_histories_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.resolution_histories_id_seq OWNED BY public.resolution_histories.id;
CREATE TABLE public.resolution_metrics (
    id bigint NOT NULL,
    date timestamp with time zone,
    requests_created bigint,
    requests_resolved bigint,
    requests_pending bigint,
    auto_fix_attempts bigint,
    auto_fix_successes bigint,
    auto_fix_failures bigint,
    auto_fix_rate numeric,
    manual_reviews bigint,
    approval_rate numeric,
    avg_review_time bigint,
    security_issues bigint,
    network_issues bigint,
    device_issues bigint,
    system_issues bigint,
    metadata_issues bigint,
    created_at timestamp with time zone
);
CREATE SEQUENCE public.resolution_metrics_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.resolution_metrics_id_seq OWNED BY public.resolution_metrics.id;
CREATE TABLE public.resolution_policies (
    id bigint NOT NULL,
    name character varying(191) NOT NULL,
    description text,
    enabled boolean DEFAULT true,
    auto_fix_enabled boolean,
    safe_mode boolean DEFAULT true,
    approval_required boolean,
    categories text,
    severities text,
    device_filter text,
    auto_fix_categories text,
    excluded_paths text,
    max_age bigint,
    retry_interval bigint,
    max_retries bigint,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.resolution_policies_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.resolution_policies_id_seq OWNED BY public.resolution_policies.id;
CREATE TABLE public.resolution_requests (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text,
    trend_id bigint,
    report_id bigint,
    request_type text,
    priority text,
    category text,
    severity text,
    path text,
    current_value text,
    expected_value text,
    description text,
    impact text,
    strategy text,
    proposed_value text,
    justification text,
    status text,
    assigned_to text,
    reviewed_by text,
    reviewed_at timestamp with time zone,
    review_notes text,
    scheduled_at timestamp with time zone,
    completed_at timestamp with time zone,
    resolution_result text,
    error text,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.resolution_requests_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.resolution_requests_id_seq OWNED BY public.resolution_requests.id;
CREATE TABLE public.resolution_schedules (
    id bigint NOT NULL,
    name character varying(191) NOT NULL,
    description text,
    enabled boolean DEFAULT true,
    cron_spec text,
    time_zone text,
    maintenance_window boolean,
    auto_approve boolean,
    max_resolutions bigint,
    categories text,
    last_run timestamp with time zone,
    next_run timestamp with time zone,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);
CREATE SEQUENCE public.resolution_schedules_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.resolution_schedules_id_seq OWNED BY public.resolution_schedules.id;
ALTER TABLE ONLY public.config_histories ALTER COLUMN id SET DEFAULT nextval('public.config_histories_id_seq'::regclass);
ALTER TABLE ONLY public.config_templates ALTER COLUMN id SET DEFAULT nextval('public.config_templates_id_seq'::regclass);
ALTER TABLE ONLY public.desired_config_history ALTER COLUMN id SET DEFAULT nextval('public.desired_config_history_id_seq'::regclass);
ALTER TABLE ONLY public.device_configs ALTER COLUMN id SET DEFAULT nextval('public.device_configs_id_seq'::regclass);
ALTER TABLE ONLY public.device_tags ALTER COLUMN id SET DEFAULT nextval('public.device_tags_id_seq'::regclass);
ALTER TABLE ONLY public.devices ALTER COLUMN id SET DEFAULT nextval('public.devices_id_seq'::regclass);
ALTER TABLE ONLY public.discovered_devices ALTER COLUMN id SET DEFAULT nextval('public.discovered_devices_id_seq'::regclass);
ALTER TABLE ONLY public.drift_detection_runs ALTER COLUMN id SET DEFAULT nextval('public.drift_detection_runs_id_seq'::regclass);
ALTER TABLE ONLY public.drift_detection_schedules ALTER COLUMN id SET DEFAULT nextval('public.drift_detection_schedules_id_seq'::regclass);
ALTER TABLE ONLY public.drift_reports ALTER COLUMN id SET DEFAULT nextval('public.drift_reports_id_seq'::regclass);
ALTER TABLE ONLY public.drift_trends ALTER COLUMN id SET DEFAULT nextval('public.drift_trends_id_seq'::regclass);
ALTER TABLE ONLY public.export_histories ALTER COLUMN id SET DEFAULT nextval('public.export_histories_id_seq'::regclass);
ALTER TABLE ONLY public.import_histories ALTER COLUMN id SET DEFAULT nextval('public.import_histories_id_seq'::regclass);
ALTER TABLE ONLY public.notification_channels ALTER COLUMN id SET DEFAULT nextval('public.notification_channels_id_seq'::regclass);
ALTER TABLE ONLY public.notification_histories ALTER COLUMN id SET DEFAULT nextval('public.notification_histories_id_seq'::regclass);
ALTER TABLE ONLY public.notification_rules ALTER COLUMN id SET DEFAULT nextval('public.notification_rules_id_seq'::regclass);
ALTER TABLE ONLY public.notification_templates ALTER COLUMN id SET DEFAULT nextval('public.notification_templates_id_seq'::regclass);
ALTER TABLE ONLY public.provisioner_agents ALTER COLUMN id SET DEFAULT nextval('public.provisioner_agents_id_seq'::regclass);
ALTER TABLE ONLY public.provisioning_tasks ALTER COLUMN id SET DEFAULT nextval('public.provisioning_tasks_id_seq'::regclass);
ALTER TABLE ONLY public.resolution_histories ALTER COLUMN id SET DEFAULT nextval('public.resolution_histories_id_seq'::regclass);
ALTER TABLE ONLY public.resolution_metrics ALTER COLUMN id SET DEFAULT nextval('public.resolution_metrics_id_seq'::regclass);
ALTER TABLE ONLY public.resolution_policies ALTER COLUMN id SET DEFAULT nextval('public.resolution_policies_id_seq'::regclass);
ALTER TABLE ONLY public.resolution_requests ALTER COLUMN id SET DEFAULT nextval('public.resolution_requests_id_seq'::regclass);
ALTER TABLE ONLY public.resolution_schedules ALTER COLUMN id SET DEFAULT nextval('public.resolution_schedules_id_seq'::regclass);
ALTER TABLE ONLY public.config_histories
    ADD CONSTRAINT config_histories_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.config_templates
    ADD CONSTRAINT config_templates_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.desired_config_history
    ADD CONSTRAINT desired_config_history_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.device_configs
    ADD CONSTRAINT device_configs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.device_tags
    ADD CONSTRAINT device_tags_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.devices
    ADD CONSTRAINT devices_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.discovered_devices
    ADD CONSTRAINT discovered_devices_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.drift_detection_runs
    ADD CONSTRAINT drift_detection_runs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.drift_detection_schedules
    ADD CONSTRAINT drift_detection_schedules_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.drift_reports
    ADD CONSTRAINT drift_reports_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.drift_schedule_devices
    ADD CONSTRAINT drift_schedule_devices_pkey PRIMARY KEY (schedule_id, device_id);
ALTER TABLE ONLY public.drift_trends
    ADD CONSTRAINT drift_trends_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.export_histories
    ADD CONSTRAINT export_histories_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.import_histories
    ADD CONSTRAINT import_histories_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.notification_channels
    ADD CONSTRAINT notification_channels_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.notification_histories
    ADD CONSTRAINT notification_histories_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.notification_rules
    ADD CONSTRAINT notification_rules_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.notification_templates
    ADD CONSTRAINT notification_templates_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.provisioner_agents
    ADD CONSTRAINT provisioner_agents_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.provisioning_tasks
    ADD CONSTRAINT provisioning_tasks_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.resolution_histories
    ADD CONSTRAINT resolution_histories_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.resolution_metrics
    ADD CONSTRAINT resolution_metrics_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.resolution_policies
    ADD CONSTRAINT resolution_policies_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.resolution_requests
    ADD CONSTRAINT resolution_requests_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.resolution_schedules
    ADD CONSTRAINT resolution_schedules_pkey PRIMARY KEY (id);
CREATE INDEX idx_config_histories_config_id ON public.config_histories USING btree (config_id);
CREATE INDEX idx_config_histories_device_id ON public.config_histories USING btree (device_id);
CREATE INDEX idx_config_templates_device_type ON public.config_templates USING btree (device_type);
CREATE UNIQUE INDEX idx_config_templates_name ON public.config_templates USING btree (name);
CREATE INDEX idx_config_templates_scope ON public.config_templates USING btree (scope);
CREATE INDEX idx_desired_config_history_device_id ON public.desired_config_history USING btree (device_id);
CREATE INDEX idx_device_configs_device_id ON public.device_configs USING btree (device_id);
CREATE INDEX idx_device_configs_template_id ON public.device_configs USING btree (template_id);
CREATE INDEX idx_device_tags_device_id ON public.device_tags USING btree (device_id);
CREATE INDEX idx_device_tags_tag ON public.device_tags USING btree (tag);
CREATE UNIQUE INDEX idx_devices_ip ON public.devices USING btree (ip);
CREATE INDEX idx_devices_last_seen ON public.devices USING btree (last_seen);
CREATE UNIQUE INDEX idx_devices_mac ON public.devices USING btree (mac);
CREATE INDEX idx_devices_status ON public.devices USING btree (status);
CREATE INDEX idx_discovered_devices_agent_id ON public.discovered_devices USING btree (agent_id);
CREATE INDEX idx_discovered_devices_discovered ON public.discovered_devices USING btree (discovered);
CREATE INDEX idx_discovered_devices_expires_at ON public.discovered_devices USING btree (expires_at);
CREATE INDEX idx_discovered_devices_mac ON public.discovered_devices USING btree (mac);
CREATE INDEX idx_drift_detection_runs_schedule_id ON public.drift_detection_runs USING btree (schedule_id);
CREATE INDEX idx_drift_reports_device_id ON public.drift_reports USING btree (device_id);
CREATE INDEX idx_drift_reports_schedule_id ON public.drift_reports USING btree (schedule_id);
CREATE INDEX idx_drift_trends_device_id ON public.drift_trends USING btree (device_id);
CREATE INDEX idx_drift_trends_path ON public.drift_trends USING btree (path);
CREATE INDEX idx_export_histories_created_at ON public.export_histories USING btree (created_at);
CREATE UNIQUE INDEX idx_export_histories_export_id ON public.export_histories USING btree (export_id);
CREATE INDEX idx_export_histories_plugin_name ON public.export_histories USING btree (plugin_name);
CREATE INDEX idx_export_histories_success ON public.export_histories USING btree (success);
CREATE INDEX idx_import_histories_created_at ON public.import_histories USING btree (created_at);
CREATE UNIQUE INDEX idx_import_histories_import_id ON public.import_histories USING btree (import_id);
CREATE INDEX idx_import_histories_plugin_name ON public.import_histories USING btree (plugin_name);
CREATE INDEX idx_import_histories_success ON public.import_histories USING btree (success);
CREATE UNIQUE INDEX idx_notification_channels_name ON public.notification_channels USING btree (name);
CREATE INDEX idx_notification_histories_channel_id ON public.notification_histories USING btree (channel_id);
CREATE INDEX idx_notification_histories_device_id ON public.notification_histories USING btree (device_id);
CREATE INDEX idx_notification_histories_report_id ON public.notification_histories USING btree (report_id);
CREATE INDEX idx_notification_histories_rule_id ON public.notification_histories USING btree (rule_id);
CREATE INDEX idx_notification_histories_schedule_id ON public.notification_histories USING btree (schedule_id);
CREATE UNIQUE INDEX idx_notification_rules_name ON public.notification_rules USING btree (name);
CREATE UNIQUE INDEX idx_notification_templates_name ON public.notification_templates USING btree (name);
CREATE UNIQUE INDEX idx_provisioner_agents_agent_id ON public.provisioner_agents USING btree (agent_id);
CREATE UNIQUE INDEX idx_provisioner_agents_fingerprint ON public.provisioner_agents USING btree (fingerprint);
CREATE INDEX idx_provisioner_agents_last_seen ON public.provisioner_agents USING btree (last_seen);
CREATE UNIQUE INDEX idx_provisioner_agents_token_hash ON public.provisioner_agents USING btree (token_hash);
CREATE INDEX idx_provisioning_tasks_agent_id ON public.provisioning_tasks USING btree (agent_id);
CREATE INDEX idx_provisioning_tasks_created_at ON public.provisioning_tasks USING btree (created_at);
CREATE INDEX idx_provisioning_tasks_status ON public.provisioning_tasks USING btree (status);
CREATE UNIQUE INDEX idx_provisioning_tasks_task_id ON public.provisioning_tasks USING btree (task_id);
CREATE INDEX idx_resolution_histories_device_id ON public.resolution_histories USING btree (device_id);
CREATE INDEX idx_resolution_histories_policy_id ON public.resolution_histories USING btree (policy_id);
CREATE INDEX idx_resolution_histories_request_id ON public.resolution_histories USING btree (request_id);
CREATE INDEX idx_resolution_metrics_date ON public.resolution_metrics USING btree (date);
CREATE UNIQUE INDEX idx_resolution_policies_name ON public.resolution_policies USING btree (name);
CREATE INDEX idx_resolution_requests_device_id ON public.resolution_requests USING btree (device_id);
CREATE INDEX idx_resolution_requests_report_id ON public.resolution_requests USING btree (report_id);
CREATE INDEX idx_resolution_requests_trend_id ON public.resolution_requests USING btree (trend_id);
CREATE UNIQUE INDEX idx_resolution_schedules_name ON public.resolution_schedules USING btree (name);
ALTER TABLE ONLY public.notification_histories
    ADD CONSTRAINT fk_notification_histories_channel FOREIGN KEY (channel_id) REFERENCES public.notification_channels(id);
ALTER TABLE ONLY public.notification_histories
    ADD CONSTRAINT fk_notification_histories_rule FOREIGN KEY (rule_id) REFERENCES public.notification_rules(id);
ALTER TABLE ONLY public.notification_rules
    ADD CONSTRAINT fk_notification_rules_channel FOREIGN KEY (channel_id) REFERENCES public.notification_channels(id);
